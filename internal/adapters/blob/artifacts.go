package blob

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/runner"
)

// Artifacts keeps runs' artifacts in the object store, one archive each at
// run-artifacts/<repository>/<run>/<name>.tar: code.ArtifactStore for the REST and GraphQL servers and
// runner.ArtifactArchive for the controller
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-artifacts.md).
type Artifacts struct {
	Bucket *blob.Bucket
}

var (
	_ code.ArtifactStore     = Artifacts{}
	_ runner.ArtifactArchive = Artifacts{}
)

// artifactsPrefix starts every archive's key.
const artifactsPrefix = "run-artifacts/"

// signedURLExpiry is how long a signed URL starts a transfer: the request may run on past it.
const signedURLExpiry = 15 * time.Minute

// artifactKey is the key of a run's artifact's archive.
func artifactKey(repoID, runID uuid.UUID, name string) string {
	return artifactsPrefix + repoID.String() + "/" + runID.String() + "/" + name + ".tar"
}

// SignedURL signs a URL that puts or gets an archive, or "" in a store that signs none (code.ArtifactStore).
func (a Artifacts) SignedURL(ctx context.Context, repoID, runID uuid.UUID, name, method string) (string, error) {
	url, err := a.Bucket.SignedURL(ctx, artifactKey(repoID, runID, name), &blob.SignedURLOptions{Expiry: signedURLExpiry, Method: method})
	if gcerrors.Code(err) == gcerrors.Unimplemented {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("signing a URL for %s: %w", name, err)
	}
	return url, nil
}

// Write writes an archive of size bytes from body; a body of another size is code.ErrArtifactSize, and nothing is
// written (code.ArtifactStore).
func (a Artifacts) Write(ctx context.Context, repoID, runID uuid.UUID, name string, body io.Reader, size int64) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := artifactKey(repoID, runID, name)
	w, err := a.Bucket.NewWriter(ctx, key, &blob.WriterOptions{ContentType: "application/x-tar"})
	if err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	n, err := io.Copy(w, io.LimitReader(body, size+1))
	if err != nil || n != size {
		cancel() // a writer closed after its context ended writes nothing
		_ = w.Close()
		if err != nil {
			return fmt.Errorf("writing %s: %w", key, err)
		}
		return code.ErrArtifactSize
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// Open reads an archive (code.ArtifactStore).
func (a Artifacts) Open(ctx context.Context, repoID, runID uuid.UUID, name string) (io.ReadCloser, error) {
	key := artifactKey(repoID, runID, name)
	r, err := a.Bucket.NewReader(ctx, key, nil)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	return r, nil
}

// Size is an archive's size in bytes, or -1 when it isn't there (runner.ArtifactArchive).
func (a Artifacts) Size(ctx context.Context, repoID, runID uuid.UUID, name string) (int64, error) {
	key := artifactKey(repoID, runID, name)
	attrs, err := a.Bucket.Attributes(ctx, key)
	if gcerrors.Code(err) == gcerrors.NotFound {
		return -1, nil
	}
	if err != nil {
		return 0, fmt.Errorf("reading %s's size: %w", key, err)
	}
	return attrs.Size, nil
}

// Delete deletes an archive, if it is there (runner.ArtifactArchive).
func (a Artifacts) Delete(ctx context.Context, repoID, runID uuid.UUID, name string) error {
	key := artifactKey(repoID, runID, name)
	if err := a.Bucket.Delete(ctx, key); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
		return fmt.Errorf("deleting %s: %w", key, err)
	}
	return nil
}

// Expire deletes the archives written before before, and counts them: maintenance keeps them for the chart's
// jobs.artifacts.retention.
func (a Artifacts) Expire(ctx context.Context, before time.Time) (int, error) {
	return expire(ctx, a.Bucket, artifactsPrefix, before)
}

// DropGone deletes the archives of the repositories that are gone, as Logs.DropGone does logs.
func (a Artifacts) DropGone(ctx context.Context, live func(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)) (int, error) {
	return dropGone(ctx, a.Bucket, artifactsPrefix, live)
}
