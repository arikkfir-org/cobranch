package images_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/content/oci"

	"cobranch.dev/internal/adapters/images"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// layout writes an OCI image layout into a new directory, as a job's build does: imageCount images of one layer
// each, untagged, or, with indexed, one image index over them, which its index.json lists alone. It answers the
// directory and the digest of its last image, or of the index.
func layout(t *testing.T, imageCount int, indexed bool) (string, string) {
	t.Helper()
	ctx, dir := context.Background(), t.TempDir()
	store, err := oci.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	var manifests []ocispec.Descriptor
	for i := range imageCount {
		layer, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageLayer, []byte{byte(i)})
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "application/vnd.example+type", oras.PackManifestOptions{
			Layers: []ocispec.Descriptor{layer}, ManifestAnnotations: map[string]string{ocispec.AnnotationCreated: "2026-01-01T00:00:00Z"}})
		if err != nil {
			t.Fatal(err)
		}
		manifests = append(manifests, manifest)
	}
	if !indexed {
		return dir, manifests[len(manifests)-1].Digest.String()
	}
	list := func(manifests []ocispec.Descriptor) []byte {
		encoded, err := json.Marshal(ocispec.Index{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageIndex, Manifests: manifests})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	index, err := oras.PushBytes(ctx, store, ocispec.MediaTypeImageIndex, list(manifests))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), list([]ocispec.Descriptor{index}), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, index.Digest.String()
}

// linkOut moves the layout's file name, if any, out of dir and leaves a link to it there, as a hostile artifact would
// to have the pod read another file of its own.
func linkOut(t *testing.T, dir, name string) {
	t.Helper()
	if name == "" {
		return
	}
	outside := filepath.Join(t.TempDir(), filepath.Base(name))
	if err := errors.Join(os.Rename(filepath.Join(dir, name), outside), os.Symlink(outside, filepath.Join(dir, name))); err != nil {
		t.Fatal(err)
	}
}

// TestLayout opens an artifact's OCI image layout, once it is restored, as the one image or image index it lists,
// which a Copier publishes whole, and refuses an artifact that isn't a layout, lists several images, can't be
// restored, or reaches out of its directory through a link.
func TestLayout(t *testing.T) {
	tests := []struct {
		name       string
		imageCount int
		indexed    bool
		restoreErr error
		// linked is a file of the layout that is a link to one outside it.
		linked  string
		wantErr string
	}{
		{name: "one image", imageCount: 1},
		{name: "one index of two images", imageCount: 2, indexed: true},
		{name: "two images", imageCount: 2, wantErr: "the artifact's layout lists 2 images, and a root publishes one image or one image index"},
		{name: "no layout", wantErr: "the artifact is no OCI image layout: "},
		{name: "an artifact that can't be restored", imageCount: 1, restoreErr: errors.New("404 Not Found"), wantErr: "404 Not Found"},
		{name: "an index.json that links out of the artifact", imageCount: 1, linked: "index.json", wantErr: "the artifact is no OCI image layout: "},
		{name: "an oci-layout that links out of the artifact", imageCount: 1, linked: "oci-layout", wantErr: "opening the artifact's layout: "},
		{name: "blobs that link out of the artifact", imageCount: 1, linked: "blobs", wantErr: "path escapes from parent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, digest := t.TempDir(), ""
			if tt.imageCount > 0 {
				dir, digest = layout(t, tt.imageCount, tt.indexed)
			}
			linkOut(t, dir, tt.linked)
			restored := 0
			open := images.Layout(dir, func(context.Context) error { restored++; return tt.restoreErr })
			prod := &registries{repositories: map[string]*memory.Store{}, logins: map[string]*delivery.RegistryLogin{}}
			var report code.ImageRootReport
			copier := images.Copier{Open: prod.open, Source: open, Stdout: &bytes.Buffer{},
				Report: func(_ context.Context, r code.ImageRootReport) error { report = r; return nil }}
			err := copier.Do(context.Background(), delivery.ImageRun{Action: delivery.ImagePublish, Name: "api", Source: "artifact image of run #4",
				Destinations: []string{"prod.example.com/acme/api:latest"}})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || report.State != code.ImageFailed {
					t.Fatalf("Do() = %v, reported %s, want %q and a failed root", err, report.State, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			held, err := prod.repositories["prod.example.com/acme/api"].Resolve(context.Background(), "latest")
			if err != nil || held.Digest.String() != digest || report.SourceDigest != digest || report.Source != "artifact image of run #4" ||
				report.State != code.ImagePublished || restored != 1 {
				t.Errorf("latest = %s, %v; report %+v; restored %d times, want %s published from the artifact, restored once", held.Digest, err, report, restored, digest)
			}
		})
	}
}

// TestLayoutLook leaves an artifact where it is when every tag holds the digest its delivery recorded, and refuses
// one that holds another image than that delivery published.
func TestLayoutLook(t *testing.T) {
	dir, digest := layout(t, 1, false)
	other := "sha256:" + strings.Repeat("d", 64)
	tests := []struct {
		name         string
		recorded     string
		wantRestored int
		wantErr      string
	}{
		{name: "tags in place", recorded: digest},
		{name: "an artifact that isn't the image recorded", recorded: other, wantRestored: 1, wantErr: "source artifact image of run #4 is " + digest + ", and the delivery recorded " + other},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prod := &registries{repositories: map[string]*memory.Store{}, logins: map[string]*delivery.RegistryLogin{}}
			first := images.Copier{Open: prod.open, Source: images.Layout(dir, func(context.Context) error { return nil }), Stdout: &bytes.Buffer{},
				Report: func(context.Context, code.ImageRootReport) error { return nil }}
			run := delivery.ImageRun{Action: delivery.ImagePublish, Name: "api", Source: "artifact image of run #4", Destinations: []string{"prod.example.com/acme/api:latest"}}
			if err := first.Do(context.Background(), run); err != nil {
				t.Fatal(err)
			}
			restored := 0
			look := first
			look.Source = images.Layout(dir, func(context.Context) error { restored++; return nil })
			run.Digest = tt.recorded
			err := look.Do(context.Background(), run)
			if restored != tt.wantRestored || (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("Do() = %v, restored %d times, want %q and %d", err, restored, tt.wantErr, tt.wantRestored)
			}
		})
	}
}
