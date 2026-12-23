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

const immutable = "public, max-age=31536000, immutable"

// headers cache bundles for good and setup.sh never, as a shell script.
var headers = []code.HeaderRule{
	{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: immutable}},
	{Pattern: "setup.sh", Headers: code.ObjectHeaders{CacheControl: "no-cache", ContentType: "text/x-shellscript", ContentLanguage: "en"}},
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

// do runs the pod's publisher on the world's files, with action, deleting what the artifact lacks under site/ when
// deleteAbsent, and answers its failure.
func (w *world) do(action delivery.BucketAction, deleteAbsent bool, restoreErr error) error {
	w.log.Reset()
	publisher := buckets.Publisher{Open: w.open, Stdout: &w.log, Restore: func(context.Context) error { return restoreErr },
		Report: func(_ context.Context, r code.BucketRootReport) error { w.reports = append(w.reports, r); return nil }}
	if err := publisher.Do(context.Background(), delivery.BucketRun{Action: action, Name: "site", Source: "artifact dist of run #4",
		Artifact: jobs.TakenArtifact{Name: "dist", Target: w.files}, Bucket: "web", URL: "gs://example-bucket", Prefix: "site/", DeleteAbsent: deleteAbsent,
		Headers: headers}); err != nil {
		return fmt.Errorf("publishing: %w", err)
	}
	return nil
}

// last is the world's last report.
func (w *world) last() code.BucketRootReport { return w.reports[len(w.reports)-1] }

var artifact = map[string]string{"setup.sh": "#!/bin/sh\n", "bundles/b": "bundle b", "bundles/a": "bundle a", "index.html": "<p>hi</p>"}

// published is what the bucket holds once artifact is synced under site/.
var published = map[string][3]string{
	"site/bundles/a": {"bundle a", immutable, "text/plain; charset=utf-8"}, "site/bundles/b": {"bundle b", immutable, "text/plain; charset=utf-8"},
	"site/setup.sh": {"#!/bin/sh\n", "no-cache", "text/x-shellscript"}, "site/index.html": {"<p>hi</p>", "", "text/html; charset=utf-8"}}

// with is published and more.
func with(more map[string][3]string) map[string][3]string {
	out := map[string][3]string{}
	for _, objects := range []map[string][3]string{published, more} {
		for key, object := range objects {
			out[key] = object
		}
	}
	return out
}

func object(key string, state code.ObjectState) code.BucketObject {
	return code.BucketObject{Key: key, State: state}
}

// TestSync writes a root's files by path, each with its patterns' headers, skips the objects that are as their
// files are, and then deletes the objects under its prefix that the artifact lacks, unless the root keeps them: it
// reports each object, those it changed first, and touches nothing outside its prefix.
func TestSync(t *testing.T) {
	type put struct{ key, content, cacheControl string }
	stray := [3]string{"old", "", "text/plain; charset=utf-8"}
	wrote := []code.BucketObject{object("site/bundles/a", code.ObjectWritten), object("site/bundles/b", code.ObjectWritten),
		object("site/index.html", code.ObjectWritten), object("site/setup.sh", code.ObjectWritten)}
	tests := []struct {
		name         string
		held         []put
		twice        bool
		deleteAbsent bool
		wantState    code.BucketRootState
		wantObjects  []code.BucketObject
		wantHeld     map[string][3]string
		wantLog      []string
	}{
		{name: "an empty bucket takes every file, by path", deleteAbsent: true, wantState: code.BucketPublished, wantHeld: published, wantObjects: wrote,
			wantLog: []string{"artifact dist of run #4 holds 4 files.", "Wrote site/bundles/a (8 bytes).", "Wrote site/bundles/b (8 bytes).",
				"Wrote site/index.html (9 bytes).", "Wrote site/setup.sh (10 bytes)."}},
		{name: "a second sync changes nothing", twice: true, deleteAbsent: true, wantState: code.BucketUnchanged, wantHeld: published,
			wantObjects: []code.BucketObject{object("site/bundles/a", code.ObjectUnchanged), object("site/bundles/b", code.ObjectUnchanged),
				object("site/index.html", code.ObjectUnchanged), object("site/setup.sh", code.ObjectUnchanged)}},
		{name: "another content, or another header, is written over", held: []put{{"site/setup.sh", "#!/bin/bash\n", "no-cache"}, {"site/bundles/a", "bundle a", "no-store"}},
			deleteAbsent: true, wantState: code.BucketPublished, wantHeld: published, wantObjects: wrote},
		{name: "what the artifact lacks is deleted, after the writes, under the prefix alone",
			held: []put{{"site/old.html", "old", ""}, {"site/bundles/z", "old", ""}, {"other/keep", "old", ""}, {"site.txt", "old", ""}}, deleteAbsent: true,
			wantState: code.BucketPublished, wantHeld: with(map[string][3]string{"other/keep": stray, "site.txt": stray}),
			wantObjects: append(append([]code.BucketObject{}, wrote...), object("site/bundles/z", code.ObjectDeleted), object("site/old.html", code.ObjectDeleted)),
			wantLog: []string{"artifact dist of run #4 holds 4 files.", "Wrote site/bundles/a (8 bytes).", "Wrote site/bundles/b (8 bytes).",
				"Wrote site/index.html (9 bytes).", "Wrote site/setup.sh (10 bytes).", "Deleted site/bundles/z.", "Deleted site/old.html."}},
		{name: "a root that deletes nothing leaves what the artifact lacks", held: []put{{"site/old.html", "old", ""}},
			wantState: code.BucketPublished, wantHeld: with(map[string][3]string{"site/old.html": stray}), wantObjects: wrote},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, artifact)
			for _, p := range tt.held {
				w.put(t, p.key, p.content, p.cacheControl)
			}
			if tt.twice {
				if err := w.do(delivery.BucketPublish, tt.deleteAbsent, nil); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.do(delivery.BucketPublish, tt.deleteAbsent, nil); err != nil {
				t.Fatal(err)
			}
			w.check(t, tt.wantState, tt.wantObjects, tt.wantHeld, tt.wantLog)
		})
	}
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

// TestSyncReport counts every object by what the pod did there, and lists those it changed first.
func TestSyncReport(t *testing.T) {
	w := newWorld(t, artifact)
	if err := w.do(delivery.BucketPublish, true, nil); err != nil {
		t.Fatal(err)
	}
	w.put(t, "site/setup.sh", "#!/bin/sh\n", "max-age=60")
	w.put(t, "site/zz", "old", "")
	if err := w.do(delivery.BucketPublish, true, nil); err != nil {
		t.Fatal(err)
	}
	want := code.BucketRootReport{Name: "site", State: code.BucketPublished, Source: "artifact dist of run #4", Bucket: "web", Destination: "gs://example-bucket/site/",
		Counts: map[code.ObjectState]int{code.ObjectWritten: 1, code.ObjectUnchanged: 3, code.ObjectDeleted: 1},
		Objects: []code.BucketObject{object("site/setup.sh", code.ObjectWritten), object("site/zz", code.ObjectDeleted), object("site/bundles/a", code.ObjectUnchanged),
			object("site/bundles/b", code.ObjectUnchanged), object("site/index.html", code.ObjectUnchanged)}}
	if last := w.last(); !reflect.DeepEqual(last, want) {
		t.Errorf("reported %+v, want %+v", last, want)
	}
}

// TestLook has a dry delivery's pod say which objects a delivery would write and which it would delete, and change
// none; a root that deletes nothing says nothing of the objects the artifact lacks.
func TestLook(t *testing.T) {
	for _, tt := range []struct {
		name         string
		deleteAbsent bool
		want         code.BucketRootReport
	}{
		{name: "a root that deletes", deleteAbsent: true, want: code.BucketRootReport{State: code.BucketPending,
			Counts: map[code.ObjectState]int{code.ObjectUnchanged: 1, code.ObjectMissing: 2, code.ObjectDiffers: 1, code.ObjectExtra: 1},
			Objects: []code.BucketObject{object("site/bundles/b", code.ObjectMissing), object("site/index.html", code.ObjectMissing),
				object("site/setup.sh", code.ObjectDiffers), object("site/old.html", code.ObjectExtra), object("site/bundles/a", code.ObjectUnchanged)}}},
		{name: "a root that deletes nothing", want: code.BucketRootReport{State: code.BucketPending,
			Counts: map[code.ObjectState]int{code.ObjectUnchanged: 1, code.ObjectMissing: 2, code.ObjectDiffers: 1},
			Objects: []code.BucketObject{object("site/bundles/b", code.ObjectMissing), object("site/index.html", code.ObjectMissing),
				object("site/setup.sh", code.ObjectDiffers), object("site/bundles/a", code.ObjectUnchanged)}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t, artifact)
			w.put(t, "site/setup.sh", "#!/bin/bash\n", "no-cache")
			w.put(t, "site/bundles/a", "bundle a", immutable)
			w.put(t, "site/old.html", "old", "")
			before := w.held(t)
			if err := w.do(delivery.BucketLook, tt.deleteAbsent, nil); err != nil {
				t.Fatal(err)
			}
			tt.want.Name, tt.want.Source, tt.want.Bucket, tt.want.Destination = "site", "artifact dist of run #4", "web", "gs://example-bucket/site/"
			if len(w.reports) != 1 || !reflect.DeepEqual(w.last(), tt.want) {
				t.Errorf("reported %+v, want once, %+v", w.reports, tt.want)
			}
			if got := w.held(t); !reflect.DeepEqual(got, before) {
				t.Errorf("the bucket holds %q after a look, want it as it was, %q", got, before)
			}
		})
	}
}

// TestSyncFails reports a root failed, with what it had written, when its artifact can't be taken, holds no file,
// or one of its files can't be read: it leaves what it wrote, and deletes nothing.
func TestSyncFails(t *testing.T) {
	t.Run("its artifact can't be taken", func(t *testing.T) {
		w := newWorld(t, artifact)
		err := w.do(delivery.BucketPublish, true, errors.New("run #4 kept none"))
		if err == nil || !strings.Contains(err.Error(), "taking the root's artifact: run #4 kept none") || w.last().State != code.BucketFailed || len(w.held(t)) != 0 {
			t.Errorf("Do() = %v, reported %+v, want it failed, with nothing written", err, w.last())
		}
	})
	t.Run("an artifact without files empties no prefix", func(t *testing.T) {
		w := newWorld(t, nil)
		w.put(t, "site/old.html", "old", "")
		err := w.do(delivery.BucketPublish, true, nil)
		if err == nil || !strings.Contains(err.Error(), "artifact dist of run #4 holds no files") || w.last().State != code.BucketFailed || len(w.held(t)) != 1 {
			t.Errorf("Do() = %v, reported %+v, want it failed, with what was there left", err, w.last())
		}
	})
	t.Run("a file it can't read stops it before it deletes", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads a file whatever its mode")
		}
		w := newWorld(t, artifact)
		w.put(t, "site/old.html", "old", "")
		if err := os.Chmod(filepath.Join(w.files, "index.html"), 0); err != nil {
			t.Fatal(err)
		}
		err := w.do(delivery.BucketPublish, true, nil)
		last, held := w.last(), w.held(t)
		if err == nil || !strings.Contains(err.Error(), "opening index.html") || last.State != code.BucketFailed || last.Counts[code.ObjectWritten] != 2 ||
			len(held) != 3 || held["site/old.html"][0] != "old" {
			t.Errorf("Do() = %v, reported %+v, bucket %q, want it failed after writing the two bundles, which stay, with nothing deleted", err, last, held)
		}
	})
}

// TestSyncSkips leaves out what is no regular file, and the volume's own lost+found.
func TestSyncSkips(t *testing.T) {
	w := newWorld(t, map[string]string{"setup.sh": "#!/bin/sh\n", "lost+found/x": "x"})
	if err := os.Symlink("/etc/passwd", filepath.Join(w.files, "passwd")); err != nil {
		t.Fatal(err)
	}
	if err := w.do(delivery.BucketPublish, true, nil); err != nil {
		t.Fatal(err)
	}
	if got := w.held(t); len(got) != 1 || got["site/setup.sh"][0] != "#!/bin/sh\n" || !strings.Contains(w.log.String(), "Skipping passwd: it is no regular file.") {
		t.Errorf("the bucket holds %q, log %q, want setup.sh alone, and the link skipped", got, w.log.String())
	}
}

// TestSyncStoresAsIs stores a compressed archive byte for byte, as application/gzip with no Content-Encoding, and an
// SVG and a Markdown file as what they are, not what their bytes look like.
func TestSyncStoresAsIs(t *testing.T) {
	gz := "\x1f\x8b\x08\x00bundle"
	w := newWorld(t, map[string]string{"bundles/3b7d.tar.gz": gz, "logo.svg": `<?xml version="1.0"?><svg/>`, "README.md": "# Read me\n"})
	if err := w.do(delivery.BucketPublish, true, nil); err != nil {
		t.Fatal(err)
	}
	want := map[string][3]string{"site/bundles/3b7d.tar.gz": {gz, immutable, "application/gzip"},
		"site/logo.svg": {`<?xml version="1.0"?><svg/>`, "", "image/svg+xml"}, "site/README.md": {"# Read me\n", "", "text/markdown; charset=utf-8"}}
	if got := w.held(t); !reflect.DeepEqual(got, want) {
		t.Errorf("the bucket holds %q, want %q", got, want)
	}
	bucket, err := w.open(context.Background(), "", delivery.BucketLogin{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bucket.Close() }()
	if attributes, err := bucket.Attributes(context.Background(), "site/bundles/3b7d.tar.gz"); err != nil || attributes.ContentEncoding != "" {
		t.Errorf("the archive's Content-Encoding = %q, %v, want none", attributes.ContentEncoding, err)
	}
}
