package buckets_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"

	"cobranch.dev/internal/adapters/buckets"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// rules write bundles first, never over what is there, then setup.sh, never cached.
var rules = []code.ObjectRule{
	{Paths: []string{"bundles/**"}, CacheControl: "public, max-age=31536000, immutable"},
	{Paths: []string{"setup.sh"}, CacheControl: "no-cache", ContentType: "text/x-shellscript", Overwrite: true},
}

// world is a bucket root's pod's world: the directory its artifact is unpacked in, the directory that stands for
// its bucket, and what it reported.
type world struct {
	files, bucket string
	reports       []code.BucketRootReport
	log           bytes.Buffer
}

func newWorld(t *testing.T, files map[string]string) *world {
	t.Helper()
	w := &world{files: t.TempDir(), bucket: t.TempDir()}
	for path, content := range files {
		full := filepath.Join(w.files, filepath.FromSlash(path))
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// open opens the world's bucket, as an Opener does.
func (w *world) open(context.Context, string, delivery.BucketLogin) (*blob.Bucket, error) {
	return fileblob.OpenBucket(w.bucket, nil) //nolint:wrapcheck // a test's opener
}

// put writes an object to the world's bucket, as something else than the pod did.
func (w *world) put(t *testing.T, key, content, cacheControl string) {
	t.Helper()
	bucket, err := w.open(context.Background(), "", delivery.BucketLogin{})
	if err != nil {
		t.Fatal(err)
	}
	err = bucket.WriteAll(context.Background(), key, []byte(content), &blob.WriterOptions{CacheControl: cacheControl})
	if err := errors.Join(err, bucket.Close()); err != nil {
		t.Fatal(err)
	}
}

// held is what the world's bucket holds: each object's content, Cache-Control and Content-Type, by key.
func (w *world) held(t *testing.T) map[string][3]string {
	t.Helper()
	ctx := context.Background()
	bucket, err := w.open(ctx, "", delivery.BucketLogin{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bucket.Close() }()
	out := map[string][3]string{}
	for objects := bucket.List(nil); ; {
		o, err := objects.Next(ctx)
		if err != nil {
			break
		}
		content, err := bucket.ReadAll(ctx, o.Key)
		if err != nil {
			t.Fatal(err)
		}
		attributes, err := bucket.Attributes(ctx, o.Key)
		if err != nil {
			t.Fatal(err)
		}
		out[o.Key] = [3]string{string(content), attributes.CacheControl, attributes.ContentType}
	}
	return out
}

// do runs the pod's publisher on the world's files, with action, and answers its failure.
func (w *world) do(action delivery.BucketAction, restoreErr error) error {
	w.log.Reset()
	publisher := buckets.Publisher{Open: w.open, Stdout: &w.log, Restore: func(context.Context) error { return restoreErr },
		Report: func(_ context.Context, r code.BucketRootReport) error { w.reports = append(w.reports, r); return nil }}
	if err := publisher.Do(context.Background(), delivery.BucketRun{Action: action, Name: "site", Source: "artifact dist of run #4",
		Artifact: jobs.TakenArtifact{Name: "dist", Target: w.files}, URL: "gs://example-bucket", Prefix: "site/", Objects: rules}); err != nil {
		return fmt.Errorf("publishing: %w", err)
	}
	return nil
}

// check checks the world's last report, what its bucket holds and, when wantLog names it, the pod's log.
func (w *world) check(t *testing.T, wantState code.BucketRootState, wantObjects []code.BucketObject, wantHeld map[string][3]string, wantLog []string) {
	t.Helper()
	last := w.last()
	if last.State != wantState || !reflect.DeepEqual(last.Objects, wantObjects) || last.Destination != "gs://example-bucket/site/" ||
		last.Source != "artifact dist of run #4" {
		t.Errorf("reported %+v, want %s with objects %+v", last, wantState, wantObjects)
	}
	if got := w.held(t); !reflect.DeepEqual(got, wantHeld) {
		t.Errorf("the bucket holds %q, want %q", got, wantHeld)
	}
	if wantLog != nil && w.log.String() != strings.Join(wantLog, "\n")+"\n" {
		t.Errorf("log = %q, want %q", w.log.String(), wantLog)
	}
}

// last is the world's last report.
func (w *world) last() code.BucketRootReport { return w.reports[len(w.reports)-1] }

var artifact = map[string]string{"setup.sh": "#!/bin/sh\n", "bundles/b": "bundle b", "bundles/a": "bundle a", "index.html": "<p>hi</p>"}

const immutable = "public, max-age=31536000, immutable"

// TestPublish writes a root's files rule by rule and by path within each, each with its rule's headers, and
// reports each object: written where the bucket held none or another, unchanged where it held the file as it is,
// and kept where its rule doesn't overwrite what is there.
func TestPublish(t *testing.T) {
	type put struct{ key, content, cacheControl string }
	published := map[string][3]string{
		"site/bundles/a": {"bundle a", immutable, "text/plain; charset=utf-8"}, "site/bundles/b": {"bundle b", immutable, "text/plain; charset=utf-8"},
		"site/setup.sh": {"#!/bin/sh\n", "no-cache", "text/x-shellscript"}, "site/index.html": {"<p>hi</p>", "", "text/html; charset=utf-8"}}
	with := func(key string, object [3]string) map[string][3]string {
		out := map[string][3]string{}
		for k, v := range published {
			out[k] = v
		}
		out[key] = object
		return out
	}
	object := func(key string, state code.ObjectState) code.BucketObject {
		return code.BucketObject{Key: key, State: state}
	}
	tests := []struct {
		name        string
		held        []put
		twice       bool
		wantState   code.BucketRootState
		wantObjects []code.BucketObject
		wantHeld    map[string][3]string
		wantLog     []string
	}{
		{name: "an empty bucket takes every file, in the rules' order", wantState: code.BucketPublished, wantHeld: published,
			wantObjects: []code.BucketObject{object("site/bundles/a", code.ObjectWritten), object("site/bundles/b", code.ObjectWritten),
				object("site/setup.sh", code.ObjectWritten), object("site/index.html", code.ObjectWritten)},
			wantLog: []string{"artifact dist of run #4 holds 4 files.", "Wrote site/bundles/a (8 bytes).", "Wrote site/bundles/b (8 bytes).",
				"Wrote site/setup.sh (10 bytes).", "Wrote site/index.html (9 bytes)."}},
		{name: "a second delivery writes nothing", twice: true, wantState: code.BucketUnchanged, wantHeld: published,
			wantObjects: []code.BucketObject{object("site/bundles/a", code.ObjectKept), object("site/bundles/b", code.ObjectKept),
				object("site/setup.sh", code.ObjectUnchanged), object("site/index.html", code.ObjectUnchanged)}},
		{name: "an object its rule doesn't overwrite is kept, whatever it holds", held: []put{{"site/bundles/a", "another", "no-store"}},
			wantState: code.BucketPublished, wantHeld: with("site/bundles/a", [3]string{"another", "no-store", "text/plain; charset=utf-8"}),
			wantObjects: []code.BucketObject{object("site/bundles/b", code.ObjectWritten), object("site/setup.sh", code.ObjectWritten),
				object("site/index.html", code.ObjectWritten), object("site/bundles/a", code.ObjectKept)}},
		{name: "another content is written over", held: []put{{"site/setup.sh", "#!/bin/bash\n", "no-cache"}}, wantState: code.BucketPublished, wantHeld: published,
			wantObjects: []code.BucketObject{object("site/bundles/a", code.ObjectWritten), object("site/bundles/b", code.ObjectWritten),
				object("site/setup.sh", code.ObjectWritten), object("site/index.html", code.ObjectWritten)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, artifact)
			for _, p := range tt.held {
				w.put(t, p.key, p.content, p.cacheControl)
			}
			if tt.twice {
				if err := w.do(delivery.BucketPublish, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.do(delivery.BucketPublish, nil); err != nil {
				t.Fatal(err)
			}
			w.check(t, tt.wantState, tt.wantObjects, tt.wantHeld, tt.wantLog)
		})
	}
}

// TestPublishHeaders writes a file again when only its Cache-Control or its named Content-Type differs from its
// object's, and counts every object by what it did there.
func TestPublishHeaders(t *testing.T) {
	w := newWorld(t, artifact)
	if err := w.do(delivery.BucketPublish, nil); err != nil {
		t.Fatal(err)
	}
	w.put(t, "site/setup.sh", "#!/bin/sh\n", "max-age=60")
	if err := w.do(delivery.BucketPublish, nil); err != nil {
		t.Fatal(err)
	}
	want := map[code.ObjectState]int{code.ObjectWritten: 1, code.ObjectUnchanged: 1, code.ObjectKept: 2}
	if last := w.last(); last.State != code.BucketPublished || !reflect.DeepEqual(last.Counts, want) || last.Objects[0].Key != "site/setup.sh" {
		t.Errorf("reported %+v, want setup.sh written again, first, and counts %v", last, want)
	}
	if got := w.held(t)["site/setup.sh"]; got != [3]string{"#!/bin/sh\n", "no-cache", "text/x-shellscript"} {
		t.Errorf("setup.sh holds %q, want its rule's headers again", got)
	}
}

// TestLook has a dry delivery's pod say which objects a delivery would write, and write none.
func TestLook(t *testing.T) {
	w := newWorld(t, artifact)
	w.put(t, "site/setup.sh", "#!/bin/bash\n", "no-cache")
	w.put(t, "site/bundles/a", "another", "")
	before := w.held(t)
	if err := w.do(delivery.BucketLook, nil); err != nil {
		t.Fatal(err)
	}
	want := code.BucketRootReport{Name: "site", State: code.BucketPending, Source: "artifact dist of run #4", Destination: "gs://example-bucket/site/",
		Counts: map[code.ObjectState]int{code.ObjectKept: 1, code.ObjectMissing: 2, code.ObjectDiffers: 1},
		Objects: []code.BucketObject{{Key: "site/bundles/b", State: code.ObjectMissing}, {Key: "site/setup.sh", State: code.ObjectDiffers},
			{Key: "site/index.html", State: code.ObjectMissing}, {Key: "site/bundles/a", State: code.ObjectKept}}}
	if len(w.reports) != 1 || !reflect.DeepEqual(w.last(), want) {
		t.Errorf("reported %+v, want once, %+v", w.reports, want)
	}
	if got := w.held(t); !reflect.DeepEqual(got, before) {
		t.Errorf("the bucket holds %q after a look, want it as it was, %q", got, before)
	}
}

// TestPublishFails reports a root failed, with what it had written, when its artifact can't be taken or one of its
// files can't be read, and leaves what it wrote.
func TestPublishFails(t *testing.T) {
	t.Run("its artifact can't be taken", func(t *testing.T) {
		w := newWorld(t, artifact)
		err := w.do(delivery.BucketPublish, errors.New("run #4 kept none"))
		if err == nil || !strings.Contains(err.Error(), "taking the root's artifact: run #4 kept none") || w.last().State != code.BucketFailed || len(w.held(t)) != 0 {
			t.Errorf("Do() = %v, reported %+v, want it failed, with nothing written", err, w.last())
		}
	})
	t.Run("a file it can't read stops it", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads a file whatever its mode")
		}
		w := newWorld(t, artifact)
		if err := os.Chmod(filepath.Join(w.files, "setup.sh"), 0); err != nil {
			t.Fatal(err)
		}
		err := w.do(delivery.BucketPublish, nil)
		last := w.last()
		if err == nil || !strings.Contains(err.Error(), "opening setup.sh") || last.State != code.BucketFailed || last.Counts[code.ObjectWritten] != 2 ||
			len(w.held(t)) != 2 {
			t.Errorf("Do() = %v, reported %+v, want it failed after writing the two bundles, which stay", err, last)
		}
	})
}

// TestPublishSkips leaves out what is no regular file, and the volume's own lost+found.
func TestPublishSkips(t *testing.T) {
	w := newWorld(t, map[string]string{"setup.sh": "#!/bin/sh\n", "lost+found/x": "x"})
	if err := os.Symlink("/etc/passwd", filepath.Join(w.files, "passwd")); err != nil {
		t.Fatal(err)
	}
	if err := w.do(delivery.BucketPublish, nil); err != nil {
		t.Fatal(err)
	}
	if got := w.held(t); len(got) != 1 || got["site/setup.sh"][0] != "#!/bin/sh\n" || !strings.Contains(w.log.String(), "Skipping passwd: it is no regular file.") {
		t.Errorf("the bucket holds %q, log %q, want setup.sh alone, and the link skipped", got, w.log.String())
	}
}
