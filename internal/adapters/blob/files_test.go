package blob

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gocloud.dev/blob/memblob"

	"cobranch.dev/internal/services/artifacts"
)

func TestFiles(t *testing.T) {
	t.Parallel()
	bucket := memblob.OpenBucket(nil)
	defer func() { _ = bucket.Close() }()
	files, key := Files{Bucket: bucket}, artifacts.FileKey(uuid.New(), uuid.New(), 1)
	for name, body := range map[string]io.Reader{"short": strings.NewReader("it"), "long": strings.NewReader("it broke twice")} {
		if err := files.Write(t.Context(), key, body, 8); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("Write() of a %s body = %v, want %v", name, err, io.ErrUnexpectedEOF)
		}
		if _, err := files.Open(t.Context(), key); err == nil {
			t.Errorf("a %s body was kept", name)
		}
	}
	if err := files.Write(t.Context(), key, strings.NewReader("it broke"), 8); err != nil {
		t.Fatal(err)
	}
	body, err := files.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	if content, err := io.ReadAll(body); err != nil || string(content) != "it broke" {
		t.Errorf("the file reads %q, %v", content, err)
	}
}

func TestFilesSweep(t *testing.T) {
	t.Parallel()
	bucket := memblob.OpenBucket(nil)
	defer func() { _ = bucket.Close() }()
	files := Files{Bucket: bucket}
	listed, unlisted := artifacts.FileKey(uuid.New(), uuid.New(), 1), artifacts.FileKey(uuid.New(), uuid.New(), 1)
	others := []string{LogKey(uuid.New(), uuid.New(), "main"), artifacts.FilesPrefix + "notes.txt"}
	for _, key := range append([]string{listed, unlisted}, others...) {
		if err := files.Write(t.Context(), key, strings.NewReader("a"), 1); err != nil {
			t.Fatal(err)
		}
	}
	names := rows{files: []string{listed}}.ListedFiles
	failing := func(context.Context, []string) ([]string, error) { return nil, errors.New("the database is gone") }
	for _, tc := range []struct {
		name    string
		before  time.Time
		listed  func(context.Context, []string) ([]string, error)
		deleted int
		wantErr bool
		kept    []string
	}{
		{name: "files younger than the sweep's age", before: time.Now().Add(-time.Hour), listed: names, kept: append([]string{listed, unlisted}, others...)},
		{name: "a database that fails", before: time.Now().Add(time.Hour), listed: failing, wantErr: true, kept: append([]string{listed, unlisted}, others...)},
		{name: "older ones", before: time.Now().Add(time.Hour), listed: names, deleted: 1, kept: append([]string{listed}, others...)},
	} {
		deletedCount, err := files.Sweep(t.Context(), tc.before, tc.listed)
		if deletedCount != tc.deleted || (err != nil) != tc.wantErr {
			t.Errorf("%s: Sweep() = %d, %v; want %d", tc.name, deletedCount, err, tc.deleted)
		}
		slices.Sort(tc.kept)
		if got := keys(t, bucket); !slices.Equal(got, tc.kept) {
			t.Errorf("%s: the store holds %q, want %q", tc.name, got, tc.kept)
		}
	}
}
