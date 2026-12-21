package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gocloud.dev/blob"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/runner"
)

// Logs keeps ended runs' logs in the object store, one object per container under logs/<repository>/<run>/:
// runner.Archive, code.ArchivedLogs for the REST and GraphQL servers
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.md, "Pods and scripts"), and
// publication.Logs for the mirror worker's publication checks.
type Logs struct {
	Bucket *blob.Bucket
}

var (
	_ runner.Archive    = Logs{}
	_ code.ArchivedLogs = Logs{}
	_ publication.Logs  = Logs{}
)

// logsPrefix starts every log's key.
const logsPrefix = "logs/"

// LogKey is the key of a run's container's log.
func LogKey(repoID, runID uuid.UUID, container string) string {
	return runPrefix(repoID, runID) + container
}

// runPrefix starts the keys of a run's logs.
func runPrefix(repoID, runID uuid.UUID) string {
	return logsPrefix + repoID.String() + "/" + runID.String() + "/"
}

// Put writes a run's container's log, replacing one written before (runner.Archive).
func (l Logs) Put(ctx context.Context, repoID, runID uuid.UUID, container string, log []byte) error {
	key := LogKey(repoID, runID, container)
	if err := l.Bucket.WriteAll(ctx, key, log, &blob.WriterOptions{ContentType: "text/plain; charset=utf-8"}); err != nil {
		return fmt.Errorf("writing %s: %w", key, err)
	}
	return nil
}

// Read reads a run's containers' logs, by container; none when it kept none (code.ArchivedLogs).
func (l Logs) Read(ctx context.Context, repoID, runID uuid.UUID) (map[string][]byte, error) {
	prefix := runPrefix(repoID, runID)
	out := map[string][]byte{}
	it := l.Bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", prefix, err)
		}
		log, err := l.Bucket.ReadAll(ctx, obj.Key)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", obj.Key, err)
		}
		out[strings.TrimPrefix(obj.Key, prefix)] = log
	}
}

// Walk calls visit with each log kept of the repository's runs, in the order of their keys, reading none larger than
// maxSize; a key of another shape is left alone (publication.Logs).
func (l Logs) Walk(ctx context.Context, repoID uuid.UUID, maxSize int64, visit func(publication.Log) error) error {
	prefix := logsPrefix + repoID.String() + "/"
	it := l.Bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("listing %s: %w", prefix, err)
		}
		run, container, found := strings.Cut(strings.TrimPrefix(obj.Key, prefix), "/")
		runID, err := uuid.Parse(run)
		if obj.IsDir || !found || err != nil || container == "" || strings.Contains(container, "/") {
			continue
		}
		log := publication.Log{RunID: runID, Container: container, Size: obj.Size}
		if obj.Size <= maxSize {
			if log.Content, err = l.Bucket.ReadAll(ctx, obj.Key); err != nil {
				return fmt.Errorf("reading %s: %w", obj.Key, err)
			}
		}
		if err := visit(log); err != nil {
			return err
		}
	}
}

// Expire deletes the logs written before before, past the failures to delete some, and counts those it deleted:
// maintenance keeps them for the chart's jobs.logs.retention.
func (l Logs) Expire(ctx context.Context, before time.Time) (int, error) {
	return expire(ctx, l.Bucket, logsPrefix, before)
}

// expire deletes the objects under prefix written before before, past the failures to delete some, and counts those it
// deleted.
func expire(ctx context.Context, bucket *blob.Bucket, prefix string, before time.Time) (int, error) {
	deletedCount := 0
	var errs []error
	it := bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return deletedCount, errors.Join(errs...)
		}
		if err != nil {
			return deletedCount, errors.Join(append(errs, fmt.Errorf("listing %s: %w", prefix, err))...)
		}
		if obj.IsDir || !obj.ModTime.Before(before) {
			continue
		}
		if err := bucket.Delete(ctx, obj.Key); err != nil {
			errs = append(errs, fmt.Errorf("deleting %s: %w", obj.Key, err))
			continue
		}
		deletedCount++
	}
}

// DropGone deletes the logs of the repositories that are gone, past the failures to delete some, and counts those it
// deleted: live answers which of the repositories the store keeps logs of are there still. Maintenance runs it, so the
// logs of a deleted repository, or of a deleted organization's, go with it rather than past their retention. A
// repository's logs never come before its row, so one made after the listing is never taken for gone.
func (l Logs) DropGone(ctx context.Context, live func(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)) (int, error) {
	return dropGone(ctx, l.Bucket, logsPrefix, live)
}

// dropGone deletes the objects under prefix of the repositories that are gone, as Logs.DropGone says.
func dropGone(ctx context.Context, bucket *blob.Bucket, prefix string, live func(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)) (int, error) {
	repos, err := repositories(ctx, bucket, prefix)
	if err != nil || len(repos) == 0 {
		return 0, err
	}
	alive, err := live(ctx, repos)
	if err != nil {
		return 0, fmt.Errorf("finding the repositories under %s: %w", prefix, err)
	}
	deletedCount := 0
	var errs []error
	for _, repoID := range repos {
		if slices.Contains(alive, repoID) {
			continue
		}
		n, err := deleteUnder(ctx, bucket, prefix+repoID.String()+"/")
		deletedCount += n
		errs = append(errs, err)
	}
	return deletedCount, errors.Join(errs...)
}

// repositories lists the repositories the store keeps objects of under prefix; a key of another shape is left alone.
func repositories(ctx context.Context, bucket *blob.Bucket, prefix string) ([]uuid.UUID, error) {
	var repos []uuid.UUID
	it := bucket.List(&blob.ListOptions{Prefix: prefix, Delimiter: "/"})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return repos, nil
		}
		if err != nil {
			return nil, fmt.Errorf("listing %s: %w", prefix, err)
		}
		if id, err := uuid.Parse(strings.TrimSuffix(strings.TrimPrefix(obj.Key, prefix), "/")); err == nil && obj.IsDir {
			repos = append(repos, id)
		}
	}
}

// deleteUnder deletes every object under prefix, past the failures to delete some, and counts those it deleted.
func deleteUnder(ctx context.Context, bucket *blob.Bucket, prefix string) (int, error) {
	deletedCount := 0
	var errs []error
	it := bucket.List(&blob.ListOptions{Prefix: prefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return deletedCount, errors.Join(errs...)
		}
		if err != nil {
			return deletedCount, errors.Join(append(errs, fmt.Errorf("listing %s: %w", prefix, err))...)
		}
		if err := bucket.Delete(ctx, obj.Key); err != nil {
			errs = append(errs, fmt.Errorf("deleting %s: %w", obj.Key, err))
			continue
		}
		deletedCount++
	}
}
