// Package buckets syncs the files a job kept as a run artifact to a bucket for a delivery's bucket roots:
// `cobranch bucket` runs it in the root's pod, where it unpacks the artifact, writes each file whose object is
// missing or differs, deletes the objects under the root's prefix that the artifact lacks, where the root says so,
// and reports where the root stands. It reaches the bucket through Go Cloud, signed in as the root's credentials
// alone
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.mdx).
package buckets

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"gocloud.dev/blob"
	"gocloud.dev/gcerrors"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/buckets")

// Opener opens the bucket rawURL names, signed in with login.
type Opener func(ctx context.Context, rawURL string, login delivery.BucketLogin) (*blob.Bucket, error)

// Publisher does what a delivery's pod does with one bucket root.
type Publisher struct {
	// Open opens the root's bucket: GCS.Open for Google Cloud Storage.
	Open Opener
	// Restore downloads the root's artifact and unpacks it at its Target.
	Restore func(ctx context.Context) error
	// Report tells Cobranch where the root stands.
	Report func(ctx context.Context, report code.BucketRootReport) error
	// Stdout takes what the root's log says.
	Stdout io.Writer
}

// Do does run: it unpacks the artifact, plans its files, then for each, by path, finds what the bucket holds and,
// unless run only looks, writes the file when the object is missing or differs. Once every file is written, it
// deletes the objects under the root's prefix that the artifact lacks, where the root says so. It reports the root
// as it starts and as it ends, failed with what it had done when it fails: a failure stops it, and what it wrote
// stays.
func (p Publisher) Do(ctx context.Context, run delivery.BucketRun) (err error) {
	ctx, span := tracer.Start(ctx, "buckets.Publisher.Do")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.bucket.root", run.Name), attribute.String("cobranch.bucket.action", string(run.Action)),
		attribute.String("cobranch.bucket.url", run.URL))
	report := code.BucketRootReport{Name: run.Name, State: code.BucketPublishing, Source: run.Source, Bucket: run.Bucket, Destination: run.URL + "/" + run.Prefix}
	var objects []code.BucketObject
	defer func() {
		if err == nil {
			return
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		report.State = code.BucketFailed
		// The pod's failure says why; a report that fails too adds only that the delivery's page lacks it.
		err = errors.Join(err, wrapIf(p.Report(context.WithoutCancel(ctx), summed(report, objects)), "reporting that root "+run.Name+" failed"))
	}()
	if run.Action == delivery.BucketPublish {
		if err := p.Report(ctx, report); err != nil {
			return fmt.Errorf("reporting root %s: %w", run.Name, err)
		}
	}
	files, planned, err := p.files(ctx, run)
	if err != nil {
		return err
	}
	defer func() { _ = files.Close() }() // read alone; a failed close loses nothing
	bucket, err := p.Open(ctx, run.URL, run.Credentials)
	if err != nil {
		return fmt.Errorf("opening %s: %w", run.URL, err)
	}
	defer func() { err = errors.Join(err, wrapIf(bucket.Close(), "closing "+run.URL)) }()
	if objects, err = p.sync(ctx, run, bucket, files, planned); err != nil {
		return err
	}
	report = summed(report, objects)
	report.State = stateOf(report.Counts)
	return wrapIf(p.Report(ctx, report), "reporting root "+run.Name)
}

// sync brings run's bucket to hold planned, the files of its artifact, and answers what it did at each object, with
// what it had done when it fails: the writes, by path, then the deletions.
func (p Publisher) sync(ctx context.Context, run delivery.BucketRun, bucket *blob.Bucket, files *os.Root, planned []delivery.PlannedObject) ([]code.BucketObject, error) {
	objects := make([]code.BucketObject, 0, len(planned))
	keys := make(map[string]bool, len(planned))
	for _, o := range planned {
		state, err := p.publish(ctx, run, bucket, files, o)
		if err != nil {
			return objects, err
		}
		objects, keys[o.Key] = append(objects, code.BucketObject{Key: o.Key, State: state}), true
	}
	if !run.DeleteAbsent {
		return objects, nil
	}
	// After the writes, so that nothing a reader still follows goes before what replaces it is there.
	for listed := bucket.List(&blob.ListOptions{Prefix: run.Prefix}); ; {
		o, err := listed.Next(ctx)
		switch {
		case errors.Is(err, io.EOF):
			return objects, nil
		case err != nil:
			return objects, fmt.Errorf("listing the objects under %q: %w", run.Prefix, err)
		case keys[o.Key]:
			continue
		}
		state, err := p.remove(ctx, run, bucket, o.Key)
		if err != nil {
			return objects, err
		}
		objects = append(objects, code.BucketObject{Key: o.Key, State: state})
	}
}

// remove deletes the object at key of run's bucket, which its artifact holds no file for, and answers what it did:
// nothing but a look when run only looks. One that went meanwhile is as deleted.
func (p Publisher) remove(ctx context.Context, run delivery.BucketRun, bucket *blob.Bucket, key string) (code.ObjectState, error) {
	if run.Action != delivery.BucketPublish {
		return code.ObjectExtra, p.say("%s has no file: a delivery would delete it.\n", key)
	}
	if err := bucket.Delete(ctx, key); err != nil && gcerrors.Code(err) != gcerrors.NotFound {
		return "", fmt.Errorf("deleting %s: %w", key, err)
	}
	return code.ObjectDeleted, p.say("Deleted %s.\n", key)
}

// files unpacks run's artifact and plans the files it holds: the directory they are read from, and the plan.
func (p Publisher) files(ctx context.Context, run delivery.BucketRun) (*os.Root, []delivery.PlannedObject, error) {
	if err := p.Restore(ctx); err != nil {
		return nil, nil, fmt.Errorf("taking the root's artifact: %w", err)
	}
	// A root, so that nothing the artifact holds reads a file outside it.
	root, err := os.OpenRoot(run.Artifact.Target)
	if err != nil {
		return nil, nil, fmt.Errorf("opening the artifact's files: %w", err)
	}
	var paths []string
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case path == "lost+found":
			// The volume's file system's own.
			return fs.SkipDir
		case entry.Type().IsRegular():
			paths = append(paths, path)
		case !entry.IsDir():
			return p.say("Skipping %s: it is no regular file.\n", path)
		}
		return nil
	})
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("listing the artifact's files: %w", err), root.Close())
	}
	planned, err := delivery.PlanObjects(paths, run.Prefix, run.Headers)
	if err == nil && len(planned) == 0 {
		// A job keeps no empty directory: an artifact without files is no reason to empty a prefix.
		err = fmt.Errorf("%s holds no files", run.Source)
	}
	if err != nil {
		return nil, nil, errors.Join(err, root.Close())
	}
	return root, planned, p.say("%s holds %d files.\n", run.Source, len(planned))
}

// publish brings one object of run to hold its file, and answers what it did there: nothing where the object is as
// the file is, and nothing but a look when run only looks.
func (p Publisher) publish(ctx context.Context, run delivery.BucketRun, bucket *blob.Bucket, files *os.Root, o delivery.PlannedObject) (code.ObjectState, error) {
	held, err := bucket.Attributes(ctx, o.Key)
	missing := gcerrors.Code(err) == gcerrors.NotFound
	if err != nil && !missing {
		return "", fmt.Errorf("reading %s: %w", o.Key, err)
	}
	sum, size, err := sumOf(files, o.Path)
	if err != nil {
		return "", err
	}
	state := code.ObjectMissing
	if !missing {
		if held.Size == size && bytes.Equal(held.MD5, sum) && carries(held, o.Headers) {
			return code.ObjectUnchanged, p.say("%s is unchanged.\n", o.Key)
		}
		state = code.ObjectDiffers
	}
	if run.Action != delivery.BucketPublish {
		return state, p.say("%s %s: a delivery would write it.\n", o.Key, map[code.ObjectState]string{code.ObjectMissing: "is missing", code.ObjectDiffers: "differs"}[state])
	}
	if err := write(ctx, bucket, files, o, sum); err != nil {
		return "", fmt.Errorf("writing %s: %w", o.Key, err)
	}
	return code.ObjectWritten, p.say("Wrote %s (%d bytes).\n", o.Key, size)
}

// carries reports whether the object with attributes held carries headers: each of them, and the Content-Type only
// where one is named, since the store reads it from the content otherwise.
func carries(held *blob.Attributes, headers code.ObjectHeaders) bool {
	return held.CacheControl == headers.CacheControl && held.ContentDisposition == headers.ContentDisposition &&
		held.ContentEncoding == headers.ContentEncoding && held.ContentLanguage == headers.ContentLanguage &&
		(headers.ContentType == "" || held.ContentType == headers.ContentType)
}

// sumOf is the MD5 and the size of the file at path of files.
func sumOf(files *os.Root, path string) ([]byte, int64, error) {
	file, err := files.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = file.Close() }() // read alone; a failed close loses nothing
	// The stores report an object's MD5: it tells a changed file, and guards nothing.
	hash := md5.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return nil, 0, fmt.Errorf("reading %s: %w", path, err)
	}
	return hash.Sum(nil), size, nil
}

// write writes o's file to its key of bucket with o's headers, checked against sum.
func write(ctx context.Context, bucket *blob.Bucket, files *os.Root, o delivery.PlannedObject, sum []byte) (err error) {
	file, err := files.Open(o.Path)
	if err != nil {
		return fmt.Errorf("opening %s: %w", o.Path, err)
	}
	defer func() { _ = file.Close() }() // read alone; a failed close loses nothing
	w, err := bucket.NewWriter(ctx, o.Key, &blob.WriterOptions{CacheControl: o.Headers.CacheControl, ContentType: o.Headers.ContentType,
		ContentDisposition: o.Headers.ContentDisposition, ContentEncoding: o.Headers.ContentEncoding, ContentLanguage: o.Headers.ContentLanguage,
		ContentMD5: sum})
	if err != nil {
		return err //nolint:wrapcheck // the caller names the key
	}
	if _, err := io.Copy(w, file); err != nil {
		return errors.Join(err, w.Close())
	}
	return w.Close() //nolint:wrapcheck // the caller names the key
}

// summed is report with the counts of objects by state, and the first code.MaxReportedObjects of them, those the
// pod wrote, deleted, or would, first.
func summed(report code.BucketRootReport, objects []code.BucketObject) code.BucketRootReport {
	report.Counts = map[code.ObjectState]int{}
	for _, o := range objects {
		report.Counts[o.State]++
	}
	settled := func(o code.BucketObject) bool { return o.State == code.ObjectUnchanged }
	report.Objects = slices.Clone(objects)
	slices.SortStableFunc(report.Objects, func(a, b code.BucketObject) int {
		switch {
		case settled(a) == settled(b):
			return 0
		case settled(b):
			return -1
		}
		return 1
	})
	report.Objects = report.Objects[:min(len(report.Objects), code.MaxReportedObjects)]
	return report
}

// stateOf is where a root whose objects count as counts ends: pending when a look found one to write or to delete,
// published when the pod wrote or deleted one, and unchanged otherwise.
func stateOf(counts map[code.ObjectState]int) code.BucketRootState {
	switch {
	case counts[code.ObjectMissing]+counts[code.ObjectDiffers]+counts[code.ObjectExtra] > 0:
		return code.BucketPending
	case counts[code.ObjectWritten]+counts[code.ObjectDeleted] > 0:
		return code.BucketPublished
	}
	return code.BucketUnchanged
}

// say writes a line of the root's log.
func (p Publisher) say(format string, args ...any) error {
	if _, err := fmt.Fprintf(p.Stdout, format, args...); err != nil {
		return fmt.Errorf("writing the root's log: %w", err)
	}
	return nil
}

// wrapIf wraps err with what was being done; nil for none.
func wrapIf(err error, doing string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", doing, err)
	}
	return nil
}
