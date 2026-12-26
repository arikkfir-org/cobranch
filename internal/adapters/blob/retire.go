package blob

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // compares objects by the MD5 the stores keep, as the move does; no signature
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocloud.dev/blob"

	"cobranch.dev/internal/services/artifacts"
)

// Deletes names what Retire deletes from the retired store.
type Deletes string

const (
	// DeletesNone deletes nothing: a dry run, which counts what the others would delete.
	DeletesNone Deletes = "none"
	// DeletesIdentical deletes each object the current store holds with the same size and MD5.
	DeletesIdentical Deletes = "identical"
	// DeletesUnreferenced deletes those, and each object the current store lacks that nothing needs any more.
	DeletesUnreferenced Deletes = "unreferenced"
)

// Need says whether Cobranch still needs an object, by what its key names.
type Need int

const (
	// NeedUnknown is an object of a key Cobranch doesn't write.
	NeedUnknown Need = iota
	// Needed is an object a row still names.
	Needed
	// Unneeded is an object no row names any more.
	Unneeded
)

// Needs answers whether Cobranch still needs the object at key, written at writtenAt.
type Needs func(ctx context.Context, key string, writtenAt time.Time) (Need, error)

// RetireCounts counts the retired store's objects by what Retire found of each, and how many it deleted.
type RetireCounts struct {
	IdenticalCount    int // the current store holds it with the same size and MD5
	UnreferencedCount int // the current store lacks it, and nothing needs it
	DifferentCount    int // the current store holds it with another size or MD5
	NeededCount       int // the current store lacks it, and a row still needs it
	UnknownCount      int // its key is of no shape Cobranch writes
	FailedCount       int // reading or deleting it failed
	DeletedCount      int // the identical and unreferenced ones Deletes asked for
	// Listed is whether Retire listed the whole store: without it, the counts leave out what it never saw.
	Listed bool
}

// LeftCount is how many objects the retired store still holds, of those Retire saw.
func (c RetireCounts) LeftCount() int {
	return c.IdenticalCount + c.UnreferencedCount + c.DifferentCount + c.NeededCount + c.UnknownCount + c.FailedCount -
		c.DeletedCount
}

// finding is what Retire found of an object of the retired store.
type finding int

const (
	identical finding = iota
	unreferenced
	different
	needed
	unknown
)

// add counts an object of finding f.
func (c *RetireCounts) add(f finding) {
	switch f {
	case identical:
		c.IdenticalCount++
	case unreferenced:
		c.UnreferencedCount++
	case different:
		c.DifferentCount++
	case needed:
		c.NeededCount++
	case unknown:
		c.UnknownCount++
	}
}

// OpenRetired opens the store rawURL names, as Open does: one objects moved from into current. A store can't be
// retired into itself, however its two URLs write it.
func OpenRetired(ctx context.Context, current *blob.Bucket, rawURL string, pool *pgxpool.Pool) (*blob.Bucket, error) {
	retired, err := Open(ctx, rawURL, pool)
	if err != nil {
		return nil, err
	}
	same, err := sameStore(ctx, current, retired)
	if err == nil && same {
		err = fmt.Errorf("%s holds the objects: it is no store they moved from", Name(rawURL))
	}
	if err != nil {
		return nil, errors.Join(err, retired.Close())
	}
	return retired, nil
}

// Retire deletes from retired, a store objects moved from into current, what deletes names, and counts every object
// by what it found, past the failures. It never deletes an object current lacks that needs says a row still needs,
// nor one of a key Cobranch doesn't write, and it logs each object it keeps for differing or being needed.
func Retire(ctx context.Context, current, retired *blob.Bucket, needs Needs, deletes Deletes) (RetireCounts, error) {
	var counts RetireCounts
	var errs []error
	it := retired.List(nil)
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			counts.Listed = true
			return counts, errors.Join(errs...)
		}
		if err != nil {
			return counts, errors.Join(append(errs, fmt.Errorf("listing the retired store: %w", err))...)
		}
		f, err := find(ctx, current, retired, needs, obj)
		if err == nil && ((f == identical && deletes != DeletesNone) || (f == unreferenced && deletes == DeletesUnreferenced)) {
			if err = retired.Delete(ctx, obj.Key); err == nil || isNotFound(err) {
				err = nil
				counts.DeletedCount++
			}
		}
		if err != nil {
			counts.FailedCount++
			errs = append(errs, fmt.Errorf("retiring %s: %w", obj.Key, err))
			continue
		}
		switch f {
		case different:
			slog.WarnContext(ctx, "The stores hold an object with different bytes: the retired store keeps it", "key", obj.Key)
		case needed:
			slog.WarnContext(ctx, "The current store lacks an object a row needs: the retired store keeps it", "key", obj.Key)
		}
		counts.add(f)
	}
}

// find finds what current and the rows say of obj, one of retired's objects: whether current holds it identically, by
// size and MD5, or else whether a row still needs it.
func find(ctx context.Context, current, retired *blob.Bucket, needs Needs, obj *blob.ListObject) (finding, error) {
	a, err := current.Attributes(ctx, obj.Key)
	switch {
	case isNotFound(err):
		n, err := needs(ctx, obj.Key, obj.ModTime)
		switch {
		case err != nil:
			return unknown, err
		case n == Needed:
			return needed, nil
		case n == Unneeded:
			return unreferenced, nil
		}
		return unknown, nil
	case err != nil:
		return unknown, err //nolint:wrapcheck // the store's own error, which Retire wraps with the key
	case a.Size != obj.Size:
		return different, nil
	}
	retiredSum, err := md5Of(ctx, retired, obj.Key, obj.MD5)
	if err != nil {
		return unknown, err
	}
	currentSum, err := md5Of(ctx, current, obj.Key, a.MD5)
	if err != nil {
		return unknown, err
	}
	if !bytes.Equal(retiredSum, currentSum) {
		return different, nil
	}
	return identical, nil
}

// md5Of returns an object's MD5: the one its store keeps, or else its bytes'.
func md5Of(ctx context.Context, store *blob.Bucket, key string, kept []byte) ([]byte, error) {
	if len(kept) > 0 {
		return kept, nil
	}
	r, err := store.NewReader(ctx, key, nil)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store's own error, which Retire wraps with the key
	}
	defer func() { _ = r.Close() }() // only read
	sum := md5.New()                 //nolint:gosec // see the import
	if _, err := io.Copy(sum, r); err != nil {
		return nil, fmt.Errorf("reading it to sum its bytes: %w", err)
	}
	return sum.Sum(nil), nil
}

// Rows answers whether rows still name what the store's objects belong to.
type Rows interface {
	// PackUploadListed reports whether a pack's row names a repository's upload.
	PackUploadListed(ctx context.Context, repoID, uploadID uuid.UUID) (bool, error)
	// RunListed reports whether a repository's run is there still.
	RunListed(ctx context.Context, runID, repoID uuid.UUID) (bool, error)
	// RunArtifactListed reports whether a run's artifact has its row.
	RunArtifactListed(ctx context.Context, runID uuid.UUID, name string) (bool, error)
	// ListedFiles lists which of keys hold the bytes of an artifact that is a file.
	ListedFiles(ctx context.Context, keys []string) ([]string, error)
}

// References tells whether Cobranch still needs an object by its key, as maintenance's own deletions do: a pack's
// upload while a pack's row names it, a run's log while its run is there and it is within LogsRetention, a run's
// artifact while its row is there, a file while its artifact is there, and never a probe of sameStore's.
type References struct {
	Rows Rows
	// LogsRetention is how long the store keeps runs' logs; 0 keeps them.
	LogsRetention time.Duration
	// Now is when LogsRetention counts back from.
	Now time.Time
}

// Need answers whether Cobranch still needs the object at key, written at writtenAt (Needs).
func (r References) Need(ctx context.Context, key string, writtenAt time.Time) (Need, error) {
	var listed bool
	var err error
	if repoID, upload, ok := ParsePackKey(key); ok {
		listed, err = r.Rows.PackUploadListed(ctx, repoID, upload)
	} else if repoID, runID, _, ok := parseKey(key, logsPrefix); ok {
		listed, err = r.Rows.RunListed(ctx, runID, repoID)
		listed = listed && (r.LogsRetention == 0 || !writtenAt.Before(r.Now.Add(-r.LogsRetention)))
	} else if _, runID, file, ok := parseKey(key, artifactsPrefix); ok && strings.HasSuffix(file, ".tar") {
		listed, err = r.Rows.RunArtifactListed(ctx, runID, strings.TrimSuffix(file, ".tar"))
	} else if _, _, _, ok := parseKey(key, artifacts.FilesPrefix); ok {
		var listedKeys []string
		listedKeys, err = r.Rows.ListedFiles(ctx, []string{key})
		listed = len(listedKeys) > 0
	} else if !strings.HasPrefix(key, probePrefix) {
		return NeedUnknown, nil
	}
	switch {
	case err != nil:
		return NeedUnknown, fmt.Errorf("finding what names %s: %w", key, err)
	case listed:
		return Needed, nil
	}
	return Unneeded, nil
}
