package images_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/memory"

	"cobranch.dev/internal/adapters/images"
	"cobranch.dev/internal/adapters/podreport"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// registries are the repositories a test's references name, in memory, by the reference without its tag, and the
// logins each was opened with.
type registries struct {
	repositories map[string]*memory.Store
	logins       map[string]*delivery.RegistryLogin
}

// open is the images.Opener over r: a reference's repository is everything before its tag.
func (r *registries) open(reference string, login *delivery.RegistryLogin) (oras.Target, string, error) {
	name, tag, ok := strings.Cut(reference, ":")
	if !ok {
		return nil, "", errors.New("no tag")
	}
	if r.repositories[name] == nil {
		r.repositories[name] = memory.New()
	}
	r.logins[name] = login
	return r.repositories[name], tag, nil
}

// push keeps an image of one layer that holds content in the repository named name, tagged tag, and answers its
// digest.
func (r *registries) push(t *testing.T, name, tag, content string) string {
	t.Helper()
	ctx := context.Background()
	store, _, err := r.open(name+":"+tag, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The image is built apart and copied in, so that a repository takes one image under two tags.
	built := memory.New()
	layer, err := oras.PushBytes(ctx, built, ocispec.MediaTypeImageLayer, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := oras.PackManifest(ctx, built, oras.PackManifestVersion1_1, "application/vnd.example.test", oras.PackManifestOptions{
		Layers: []ocispec.Descriptor{layer}, ManifestAnnotations: map[string]string{ocispec.AnnotationCreated: "2026-01-01T00:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := built.Tag(ctx, manifest, tag); err != nil {
		t.Fatal(err)
	}
	if _, err := oras.Copy(ctx, built, tag, store, tag, oras.DefaultCopyOptions); err != nil {
		t.Fatal(err)
	}
	return manifest.Digest.String()
}

const (
	source = "ci.example.com/api"
	prod   = "prod.example.com/api"
)

// TestCopierDo copies a root's source to each destination that lacks it, leaves one that holds it, only looks for a
// dry delivery, and reports the root as it starts and ends, failed when its source isn't there.
func TestCopierDo(t *testing.T) {
	destinations := []string{prod + ":1", prod + ":latest"}
	tests := []struct {
		name   string
		action delivery.ImageAction
		// held is what each of prod's tags holds before: "same" for the source's image, "other" for another, none
		// without the tag.
		held       map[string]string
		noSource   bool
		wantStates []code.ImageRootState
		wantTags   []code.ImageDestinationState
		// wantHeld is whether each tag holds the source's image after.
		wantHeld []bool
		wantErr  string
	}{
		{name: "copies to a registry that holds nothing", action: delivery.ImagePublish,
			wantStates: []code.ImageRootState{code.ImageCopying, code.ImagePublished},
			wantTags:   []code.ImageDestinationState{code.ImageCopied, code.ImageCopied}, wantHeld: []bool{true, true}},
		{name: "copies over a tag that holds another image, and leaves one that holds it", action: delivery.ImagePublish,
			held:       map[string]string{"1": "same", "latest": "other"},
			wantStates: []code.ImageRootState{code.ImageCopying, code.ImagePublished},
			wantTags:   []code.ImageDestinationState{code.ImagePresent, code.ImageCopied}, wantHeld: []bool{true, true}},
		{name: "changes nothing where every tag holds it", action: delivery.ImagePublish, held: map[string]string{"1": "same", "latest": "same"},
			wantStates: []code.ImageRootState{code.ImageCopying, code.ImageUnchanged},
			wantTags:   []code.ImageDestinationState{code.ImagePresent, code.ImagePresent}, wantHeld: []bool{true, true}},
		{name: "a look copies nothing", action: delivery.ImageLook, held: map[string]string{"latest": "other"},
			wantStates: []code.ImageRootState{code.ImagePending},
			wantTags:   []code.ImageDestinationState{code.ImageMissing, code.ImageDiffers}, wantHeld: []bool{false, false}},
		{name: "a look that finds every tag", action: delivery.ImageLook, held: map[string]string{"1": "same", "latest": "same"},
			wantStates: []code.ImageRootState{code.ImageUnchanged},
			wantTags:   []code.ImageDestinationState{code.ImagePresent, code.ImagePresent}, wantHeld: []bool{true, true}},
		{name: "a source that isn't there", action: delivery.ImagePublish, noSource: true,
			wantStates: []code.ImageRootState{code.ImageFailed}, wantHeld: []bool{false, false},
			wantErr: "source ci.example.com/api:3b7d0c4 isn't there"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, digest := stocked(t, tt.noSource, tt.held)
			var reports []code.ImageRootReport
			var log bytes.Buffer
			copier := images.Copier{Open: r.open, Stdout: &log, Report: func(_ context.Context, report code.ImageRootReport) error {
				reports = append(reports, report)
				return nil
			}}
			in, out := &delivery.RegistryLogin{Username: "ci", Password: "a"}, &delivery.RegistryLogin{Username: "robot", Password: "b"}
			err := copier.Do(context.Background(), delivery.ImageRun{Action: tt.action, Name: "api", Source: source + ":3b7d0c4",
				Destinations: destinations, SourceCredentials: in, DestinationCredentials: out})
			if (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Do() = %v, want error %q", err, tt.wantErr)
			}
			checkReports(t, reports, tt.wantStates, tt.wantTags, digest)
			checkHeld(t, r, digest, tt.wantHeld)
			if err != nil {
				return
			}
			if r.logins[source] != in || r.logins[prod] != out {
				t.Errorf("signed in as %+v and %+v, want each side's own credentials", r.logins[source], r.logins[prod])
			}
			if !strings.Contains(log.String(), "Source "+source+":3b7d0c4 is "+digest) {
				t.Errorf("log = %q, want it to name the source's digest", log.String())
			}
		})
	}
}

// stocked are registries whose source holds the image, unless noSource, and whose prod holds, under each of held's
// tags, the same image or another, with the source's digest, empty without one.
func stocked(t *testing.T, noSource bool, held map[string]string) (*registries, string) {
	t.Helper()
	r := &registries{repositories: map[string]*memory.Store{prod: memory.New()}, logins: map[string]*delivery.RegistryLogin{}}
	digest := ""
	if !noSource {
		digest = r.push(t, source, "3b7d0c4", "the image")
	}
	for tag, what := range held {
		r.push(t, prod, tag, map[string]string{"same": "the image", "other": "another image"}[what])
	}
	return r, digest
}

// checkHeld checks whether each of prod's tags, 1 and latest, holds the image whose digest is digest, as wantHeld
// says.
func checkHeld(t *testing.T, r *registries, digest string, wantHeld []bool) {
	t.Helper()
	for i, tag := range []string{"1", "latest"} {
		held, err := r.repositories[prod].Resolve(context.Background(), tag)
		if holds := err == nil && held.Digest.String() == digest; holds != wantHeld[i] {
			t.Errorf("tag %s holds the source: %t, want %t", tag, holds, wantHeld[i])
		}
	}
}

// checkReports checks that reports are the root's in wantStates, the last with wantTags for its destinations, each
// naming the source's digest.
func checkReports(t *testing.T, reports []code.ImageRootReport, wantStates []code.ImageRootState, wantTags []code.ImageDestinationState, digest string) {
	t.Helper()
	var states []code.ImageRootState
	for _, report := range reports {
		states = append(states, report.State)
		if report.Name != "api" || report.Source != source+":3b7d0c4" || report.SourceDigest != digest {
			t.Errorf("report = %+v, want root api's, of its source at %s", report, digest)
		}
	}
	if !reflect.DeepEqual(states, wantStates) {
		t.Fatalf("reported %v, want %v", states, wantStates)
	}
	var tags []code.ImageDestinationState
	for _, d := range reports[len(reports)-1].Destinations {
		tags = append(tags, d.State)
		if (d.State == code.ImageCopied || d.State == code.ImagePresent) && d.Digest != digest {
			t.Errorf("destination %+v, want the source's digest", d)
		}
	}
	if !reflect.DeepEqual(tags, wantTags) {
		t.Errorf("destinations %v, want %v", tags, wantTags)
	}
}

// TestRemote refuses a reference that names no image before it reaches any registry.
func TestRemote(t *testing.T) {
	tests := []struct {
		name, reference, wantTag, wantErr string
	}{
		{name: "a tag", reference: "registry.example.com/acme/api:1.2.3", wantTag: "1.2.3"},
		{name: "a digest", reference: "registry.example.com/acme/api@sha256:" + strings.Repeat("a", 64), wantTag: "sha256:" + strings.Repeat("a", 64)},
		{name: "neither", reference: "registry.example.com/acme/api", wantErr: "names no tag or digest"},
		{name: "no repository", reference: "registry.example.com", wantErr: "is no image's reference"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, tag, err := images.Remote(tt.reference, &delivery.RegistryLogin{Username: "robot", Password: "s3cret"})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Remote() = %v, want error %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || target == nil || tag != tt.wantTag {
				t.Errorf("Remote() = %v, %q, %v, want its repository at %q", target, tag, err, tt.wantTag)
			}
		})
	}
}

// TestReporter posts a root's report as the REST API takes it, with the delivery's token, again when the server
// failed, and fails with the server's problem when it refuses it.
func TestReporter(t *testing.T) {
	tests := []struct {
		name      string
		statuses  []int
		wantTries int
		wantErr   string
	}{
		{name: "taken", statuses: []int{http.StatusCreated}, wantTries: 1},
		{name: "taken once the server is back", statuses: []int{http.StatusBadGateway, http.StatusCreated}, wantTries: 2},
		{name: "refused", statuses: []int{http.StatusConflict}, wantTries: 1, wantErr: "409 Conflict: Not copying: The delivery copies no such image root."},
		{name: "a server that stays down", statuses: []int{http.StatusBadGateway, http.StatusBadGateway, http.StatusBadGateway}, wantTries: 3, wantErr: "502 Bad Gateway"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var bodies []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body) // a body that can't be read fails the comparison below
				bodies = append(bodies, r.Header.Get("Authorization")+" "+string(body))
				status := tt.statuses[len(bodies)-1]
				if status == http.StatusConflict {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(map[string]string{"title": "Not copying", "detail": "The delivery copies no such image root."}) // the client's to notice
					return
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			r := images.Reporter{Poster: podreport.Poster{URL: server.URL, Token: "cbd_secret", Client: server.Client(), Tries: 3, Wait: time.Millisecond}}
			err := r.Report(context.Background(), code.ImageRootReport{Name: "api", State: code.ImageCopying, Source: "ci.example.com/api:1", SourceDigest: "sha256:abc"})
			if (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Report() = %v, want error %q", err, tt.wantErr)
			}
			const want = `Bearer cbd_secret {"name":"api","state":"copying","source":"ci.example.com/api:1","sourceDigest":"sha256:abc","destinations":[]}`
			if len(bodies) != tt.wantTries || bodies[0] != want {
				t.Errorf("posted %q, want %d of %s", bodies, tt.wantTries, want)
			}
		})
	}
}

// movingSource is a source whose tag moves to another image as soon as it is resolved, as a job's next push moves
// one.
type movingSource struct {
	*memory.Store
	move func()
}

// Resolve answers what reference names, then moves the tag.
func (s movingSource) Resolve(ctx context.Context, reference string) (ocispec.Descriptor, error) {
	found, err := s.Store.Resolve(ctx, reference)
	s.move()
	return found, err //nolint:wrapcheck // the store's own answer, as a registry gives it
}

// TestCopierDoCopiesTheDigestItResolved gives every destination the image the source's tag named when the root
// started, though the tag moves under it.
func TestCopierDoCopiesTheDigestItResolved(t *testing.T) {
	r, digest := stocked(t, false, nil)
	moved := false
	open := func(reference string, login *delivery.RegistryLogin) (oras.Target, string, error) {
		target, tag, err := r.open(reference, login)
		if strings.HasPrefix(reference, source+":") {
			return movingSource{Store: r.repositories[source], move: func() {
				if !moved {
					moved = true
					r.push(t, source, "3b7d0c4", "the next push's image")
				}
			}}, tag, err
		}
		return target, tag, err
	}
	var last code.ImageRootReport
	copier := images.Copier{Open: open, Stdout: io.Discard, Report: func(_ context.Context, report code.ImageRootReport) error {
		last = report
		return nil
	}}
	err := copier.Do(context.Background(), delivery.ImageRun{Action: delivery.ImagePublish, Name: "api", Source: source + ":3b7d0c4",
		Destinations: []string{prod + ":1", prod + ":latest"}})
	if err != nil || !moved || last.State != code.ImagePublished || last.SourceDigest != digest {
		t.Fatalf("Do() = %v with %+v, moved %t, want it published at %s", err, last, moved, digest)
	}
	checkHeld(t, r, digest, []bool{true, true})
}
