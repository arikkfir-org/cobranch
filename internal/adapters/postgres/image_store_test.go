package postgres

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/repos"
)

// imageFile declares image roots alone, worker after api, for an environment of main, prod, whose registry signs in.
const imageFile = `delivery:
  options:
    image:
      registry: dev.example.com/acme
      driftInterval: 1h
  roots:
    image:
      worker:
        source: ci.example.com/acme/worker:${commit.short}
        repository: worker
        tags: [latest]
        dependsOn: [api]
      api:
        source: ci.example.com/acme/api:${commit.short}
        repository: ${repository}/api
        tags: ["${commit.short}", "${environment}"]
  environments:
    prod:
      branches: [main]
      image:
        registry: prod.example.com/acme
        credentials:
          username: robot
          password: hunter2
`

// TestDeliveryStorePlansImages has a claim plan the images a commit's delivery copies, each root after those it
// depends on, keeps what each root's pod reports, refusing a root it doesn't copy, and ends the delivery, which
// renders nothing, with its environment delivered.
func TestDeliveryStorePlansImages(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", imageFile))
	d := f.claim(t)
	short := shaA[:7]
	signedIn := &code.RegistryCredentials{Username: code.EnvValue{Value: "robot"}, Password: code.EnvValue{Value: "hunter2"}}
	if d.Images == nil || d.Images.Commit != shaA || len(d.Images.Roots) != 2 || d.Namespace != "" || d.Terraform != nil ||
		d.Images.Roots[0].Name != "worker" || !slices.Equal(d.Images.Roots[0].DependsOn, []string{"api"}) ||
		d.Images.Roots[1].Source != "ci.example.com/acme/api:"+short ||
		!slices.Equal(d.Images.Roots[1].Destinations, []string{"prod.example.com/acme/website/api:" + short, "prod.example.com/acme/website/api:prod"}) ||
		!reflect.DeepEqual(d.Images.Roots[1].DestinationCredentials, signedIn) {
		t.Fatalf("Claim() = %+v with %+v, want prod's two image roots at a, signed in to prod's registry", d, d.Images)
	}
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, []string{"api", "worker after api"}) {
		t.Fatalf("Claim() planned roots %v, want api, then worker after it", planned)
	}
	copying := code.ImageRootReport{Name: "api", State: code.ImageCopying, Source: "ci.example.com/acme/api:" + short, SourceDigest: "sha256:abc"}
	if err := f.c.ReportImageRoot(ctx, d.ID, copying); !errors.Is(err, code.ErrNotCopyingImage) {
		t.Errorf("ReportImageRoot() of a delivery whose pods don't run yet = %v, want %v", err, code.ErrNotCopyingImage)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	roots := f.hold(t, d.ID)
	if len(roots) != 2 || !roots["api"].Image || !roots["worker"].Image {
		t.Fatalf("HoldRoots() = %+v, want two image roots", roots)
	}
	published := copying
	published.State = code.ImagePublished
	published.Destinations = []code.ImageDestination{
		{Reference: "prod.example.com/acme/website/api:" + short, Digest: "sha256:abc", State: code.ImageCopied},
		{Reference: "prod.example.com/acme/website/api:prod", Digest: "sha256:abc", State: code.ImagePresent}}
	for _, report := range []code.ImageRootReport{copying, published, {Name: "worker", State: code.ImageUnchanged, Source: "ci.example.com/acme/worker:" + short}} {
		if err := f.c.ReportImageRoot(ctx, d.ID, report); err != nil {
			t.Fatalf("ReportImageRoot(%s, %s) = %v", report.Name, report.State, err)
		}
	}
	if err := f.c.ReportImageRoot(ctx, d.ID, code.ImageRootReport{Name: "web", State: code.ImageCopying}); !errors.Is(err, code.ErrNotCopyingImage) {
		t.Errorf("ReportImageRoot() of a root it doesn't copy = %v, want %v", err, code.ErrNotCopyingImage)
	}
	reports, err := f.c.ImageRoots(ctx, d.ID)
	if err != nil || len(reports) != 2 || reports[0].Name != "api" || reports[0].State != code.ImagePublished || reports[0].ReportedAt.IsZero() ||
		reports[0].SourceDigest != "sha256:abc" || !reflect.DeepEqual(reports[0].Destinations, published.Destinations) ||
		reports[1].Name != "worker" || reports[1].State != code.ImageUnchanged || reports[1].Destinations == nil {
		t.Fatalf("ImageRoots() = %+v, %v, want api published to both, then worker unchanged", reports, err)
	}
	f.checkImageIDToken(t, d, nil)
	f.endImages(t, d, roots)
	if e := f.state(t, d.EnvironmentID); e.Sync != code.Synced || e.Revision != shaA {
		t.Errorf("prod once its images are copied = %+v, want synced at a", e)
	}
	f.checkImageIDToken(t, d, repos.ErrNotFound)
}

// checkImageIDToken checks that delivery d, which runs image roots alone, is issued an ID token that says prod, the
// commit and no Terraform workspace, for its pods to sign in to a registry with, or wantErr once it ended.
func (f *deliveryFixture) checkImageIDToken(t *testing.T, d deliverer.Delivery, wantErr error) {
	t.Helper()
	var got idtokens.Delivery
	err := f.c.IssueDeliveryIDToken(context.Background(), d.RepoID, d.Number, "registry.example", 2, time.Now().Add(-time.Hour),
		func(d idtokens.Delivery) (uuid.UUID, error) {
			got = d
			return uuid.New(), nil
		})
	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Errorf("IssueDeliveryIDToken() of a delivery of images that ended = %v, want %v", err, wantErr)
		}
		return
	}
	if err != nil || got.ID != d.ID || got.Environment != "prod" || got.EnvironmentID != d.EnvironmentID || got.Ref != "refs/heads/main" ||
		got.SHA != shaA || got.Workspace != "" || got.Action != idtokens.ActionApply || got.Number != d.Number {
		t.Errorf("IssueDeliveryIDToken() of a delivery of images = %+v, %v, want prod's delivery of a, applying, in no workspace", got, err)
	}
}

// endImages takes delivery d, whose image roots' pods ran, through each root's end and its own, which applies an
// empty render.
func (f *deliveryFixture) endImages(t *testing.T, d deliverer.Delivery, roots map[string]deliverer.Root) {
	t.Helper()
	ctx := context.Background()
	for _, name := range []string{"api", "worker"} {
		if started, err := f.d.StartRoot(ctx, roots[name].ID); !started || err != nil {
			t.Fatalf("StartRoot(%s) = %t, %v", name, started, err)
		}
		if err := f.d.EndRoot(ctx, roots[name].ID, deliverer.RootSucceeded, ""); err != nil {
			t.Fatalf("EndRoot(%s) = %v", name, err)
		}
	}
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || !a.Rendered || a.Namespace != "" || len(a.Manifests) != 0 {
		t.Fatalf("TakeApply() = %+v, %t, %v, want its empty render and no namespace", a, ok, err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
}
