package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"gocloud.dev/blob"

	"cobranch.dev/internal/services/artifacts"
)

// Files keeps the bytes of artifacts that are files in the object store, one object each at a key
// artifacts.FileKey makes: artifacts.FileStore for the servers
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx).
type Files struct {
	Bucket *blob.Bucket
}

var _ artifacts.FileStore = Files{}

// sweepBatch is how many objects a sweep looks for rows of at a time.
const sweepBatch = 500

// Write writes a file's size bytes from body, or nothing (artifacts.FileStore). Its object's type is the same whatever
// the file holds: who serves it says what it is.
func (f Files) Write(ctx context.Context, key string, body io.Reader, size int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, err := f.Bucket.NewWriter(ctx, key, &blob.WriterOptions{ContentType: "application/octet-stream"})
	if err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	n, err := io.Copy(w, body)
	if err == nil && n != size {
		err = fmt.Errorf("it is %d bytes, not %d: %w", n, size, io.ErrUnexpectedEOF)
	}
	if err != nil {
		cancel() // a writer closed after its context ended writes nothing
		_ = w.Close()
		return fmt.Errorf("writing %s: %w", key, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// Open reads a file (artifacts.FileStore).
func (f Files) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := f.Bucket.NewReader(ctx, key, nil)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	return r, nil
}

// Sweep deletes the files written before before that no artifact names, past the failures to delete some, and counts
// those it deleted: listed answers which of a batch of keys an artifact names. An upload writes its file before its
// row, so before leaves room for the longest one.
func (f Files) Sweep(ctx context.Context, before time.Time, listed func(ctx context.Context, keys []string) ([]string, error)) (int, error) {
	deletedCount := 0
	var errs []error
	sweep := func(keys []string) {
		count, err := f.deleteUnlisted(ctx, keys, listed)
		deletedCount, errs = deletedCount+count, append(errs, err)
	}
	var keys []string
	it := f.Bucket.List(&blob.ListOptions{Prefix: artifacts.FilesPrefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			sweep(keys)
			return deletedCount, errors.Join(errs...)
		}
		if err != nil {
			return deletedCount, errors.Join(append(errs, fmt.Errorf("listing %s: %w", artifacts.FilesPrefix, err))...)
		}
		if _, _, _, ok := parseKey(obj.Key, artifacts.FilesPrefix); !ok || !obj.ModTime.Before(before) {
			continue
		}
		if keys = append(keys, obj.Key); len(keys) == sweepBatch {
			sweep(keys)
			keys = nil
		}
	}
}

// deleteUnlisted deletes the files of keys that listed doesn't answer, past the failures to delete some, and counts
// those it deleted.
func (f Files) deleteUnlisted(ctx context.Context, keys []string, listed func(ctx context.Context, keys []string) ([]string, error)) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	listedKeys, err := listed(ctx, keys)
	if err != nil {
		return 0, fmt.Errorf("finding the artifacts of files: %w", err)
	}
	deletedCount := 0
	var errs []error
	for _, key := range keys {
		if slices.Contains(listedKeys, key) {
			continue
		}
		if err := f.Bucket.Delete(ctx, key); err != nil && !isNotFound(err) {
			errs = append(errs, fmt.Errorf("deleting %s: %w", key, err))
			continue
		}
		deletedCount++
	}
	return deletedCount, errors.Join(errs...)
}
