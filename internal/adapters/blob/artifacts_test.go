package blob_test

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	gocloudblob "gocloud.dev/blob"
	"gocloud.dev/blob/fileblob"
	"gocloud.dev/blob/memblob"

	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/services/code"
)

func TestArtifactsWrite(t *testing.T) {
	repoID, runID := uuid.New(), uuid.New()
	tests := []struct {
		name     string
		body     string
		size     int64
		wantErr  error
		wantSize int64
	}{
		{name: "a body of the size registered", body: "tarball", size: 7, wantSize: 7},
		{name: "a longer body writes nothing", body: "tarball and more", size: 7, wantErr: code.ErrArtifactSize, wantSize: -1},
		{name: "a shorter body writes nothing", body: "tar", size: 7, wantErr: code.ErrArtifactSize, wantSize: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := blob.Artifacts{Bucket: memblob.OpenBucket(nil)}
			if err := a.Write(t.Context(), repoID, runID, "image", strings.NewReader(tt.body), tt.size); !errors.Is(err, tt.wantErr) {
				t.Fatalf("Write() = %v, want %v", err, tt.wantErr)
			}
			if size, err := a.Size(t.Context(), repoID, runID, "image"); err != nil || size != tt.wantSize {
				t.Fatalf("Size() = %d, %v, want %d", size, err, tt.wantSize)
			}
			if tt.wantErr != nil {
				return
			}
			checkArchive(t, a, repoID, runID, tt.body)
		})
	}
}

// checkArchive checks that a holds the run's image as body, and no longer once deleted.
func checkArchive(t *testing.T, a blob.Artifacts, repoID, runID uuid.UUID, body string) {
	t.Helper()
	r, err := a.Open(t.Context(), repoID, runID, "image")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }() // read to its end already
	if got, err := io.ReadAll(r); err != nil || string(got) != body {
		t.Errorf("Open() read %q, %v, want %q", got, err, body)
	}
	if err := a.Delete(t.Context(), repoID, runID, "image"); err != nil {
		t.Fatal(err)
	}
	if size, _ := a.Size(t.Context(), repoID, runID, "image"); size != -1 {
		t.Errorf("Size() after Delete() = %d, want -1", size)
	}
}

func TestArtifactsSignedURL(t *testing.T) {
	signing := func(t *testing.T) *gocloudblob.Bucket {
		base, _ := url.Parse("https://store.example/files")
		bucket, err := fileblob.OpenBucket(t.TempDir(), &fileblob.Options{URLSigner: fileblob.NewURLSignerHMAC(base, []byte("key"))})
		if err != nil {
			t.Fatal(err)
		}
		return bucket
	}
	tests := []struct {
		name   string
		bucket func(*testing.T) *gocloudblob.Bucket
		want   string
	}{
		{name: "a store that signs", bucket: signing, want: "https://store.example/files?"},
		{name: "a store that signs none", bucket: func(*testing.T) *gocloudblob.Bucket { return memblob.OpenBucket(nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := blob.Artifacts{Bucket: tt.bucket(t)}
			for _, method := range []string{"PUT", "GET"} {
				got, err := a.SignedURL(t.Context(), uuid.New(), uuid.New(), "image", method)
				if err != nil || !strings.HasPrefix(got, tt.want) || (got == "") != (tt.want == "") {
					t.Errorf("SignedURL(%s) = %q, %v, want it to start with %q", method, got, err, tt.want)
				}
			}
		})
	}
}

func TestArtifactsExpire(t *testing.T) {
	a := blob.Artifacts{Bucket: memblob.OpenBucket(nil)}
	live, gone, runID := uuid.New(), uuid.New(), uuid.New()
	for _, repoID := range []uuid.UUID{live, gone} {
		if err := a.Write(t.Context(), repoID, runID, "image", strings.NewReader("tar"), 3); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := a.Expire(t.Context(), time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("Expire() within the retention = %d, %v, want 0", n, err)
	}
	dropped, err := a.DropGone(t.Context(), func(context.Context, []uuid.UUID) ([]uuid.UUID, error) { return []uuid.UUID{live}, nil })
	if size, _ := a.Size(t.Context(), gone, runID, "image"); err != nil || dropped != 1 || size != -1 {
		t.Fatalf("DropGone() = %d, %v, the gone repository's archive %d bytes; want 1 and none", dropped, err, size)
	}
	if n, err := a.Expire(t.Context(), time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("Expire() past the retention = %d, %v, want 1", n, err)
	}
}
