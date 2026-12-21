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
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
)

// artifactImageFile is a /cobranch.yaml whose job ci/image keeps artifact image, which image root api publishes to
// prod's registry.
const artifactImageFile = `jobs:
  ci/image:
    on: {push: }
    script: make image
    artifacts: [{source: /image}]
delivery:
  options:
    image:
      registry: prod.example.com/acme
      driftInterval: 1h
  roots:
    image:
      api:
        source: {artifact: image}
        repository: api
        tags: [latest]
  environments:
    prod:
      branches: [main]
`

// artifactDelivery is a delivery of artifactImageFile that took artifact image from run RunID.
type artifactDelivery struct {
	deliverer.Delivery
	RunID uuid.UUID
	Roots map[string]deliverer.Root
}

// takeArtifact pushes commit sha over old to main, has ci/image's run keep artifact image, and claims the commit's
// delivery, whose root api waits, saying why, and then records that run as the one it takes the artifact from.
func (f *deliveryFixture) takeArtifact(t *testing.T, runs *RunStore, pack, old, sha string) artifactDelivery {
	t.Helper()
	ctx := context.Background()
	parents := []string{}
	if old != git.ZeroSHA {
		parents = append(parents, old)
	}
	f.push(t, pushOf(f.website.ID, f.olivia, pack, []git.RefUpdate{{Name: "refs/heads/main", Old: old, New: sha}},
		commit(sha, person("Olivia", "olivia@example.com"), parents...)), tip(t, "main", "blob-"+pack, artifactImageFile))
	run, ok, err := runs.Claim(ctx, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("Claim() of ci/image's run = %t, %v", ok, err)
	}
	if err := errors.Join(f.c.RegisterRunArtifact(ctx, uuid.Nil, run.ID, code.RunArtifact{Name: "image", Size: 3}, limits.Limits{}), runs.SettleArtifact(ctx, run.ID, "image", true)); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Finish(ctx, run.ID, jobs.StateSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	d := f.claim(t)
	if d.Images == nil || len(d.Images.Roots) != 1 || d.Images.Roots[0].Artifact == nil || d.Images.Roots[0].Artifact.Job != "ci/image" ||
		d.Images.Roots[0].Artifact.Target != "/cobranch-image/image" || d.Images.Roots[0].Artifact.RunNumber != 0 {
		t.Fatalf("Claim() = %+v, want root api to take artifact image of job ci/image, from no run yet", d.Images)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	roots := f.hold(t, d.ID)
	if err := f.d.WaitRoot(ctx, roots["api"].ID, "it waits for run #1"); err != nil {
		t.Fatal(err)
	}
	if api := f.hold(t, d.ID)["api"]; api.State != deliverer.RootWaiting || api.Reason != "it waits for run #1" {
		t.Errorf("root api = %s, %q, want it waiting, saying why", api.State, api.Reason)
	}
	k, err := runs.Keeper(ctx, d.RepoID, sha, "ci/image", "image")
	if err != nil || k.Number != run.Number || k.Size != 3 {
		t.Fatalf("Keeper() = %+v, %v, want run #%d's artifact", k, err, run.Number)
	}
	d.Images.Roots[0].Artifact.RunNumber, d.Images.Roots[0].Artifact.Size, d.Images.Roots[0].Source = k.Number, k.Size, "artifact image of run"
	if err := f.d.KeepImages(ctx, d.ID, *d.Images); err != nil {
		t.Fatal(err)
	}
	return artifactDelivery{Delivery: d, RunID: run.ID, Roots: roots}
}

// publishArtifact ends delivery d as its root api's pod and its apply do, succeeded: prod's images are then d's.
func (f *deliveryFixture) publishArtifact(t *testing.T, d artifactDelivery) {
	t.Helper()
	ctx := context.Background()
	if started, err := f.d.StartRoot(ctx, d.Roots["api"].ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	if api := f.hold(t, d.ID)["api"]; api.State != deliverer.RootRunning || api.Reason != "" {
		t.Errorf("root api = %s, %q, want it running, waiting for nothing", api.State, api.Reason)
	}
	report := code.ImageRootReport{Name: "api", State: code.ImagePublished, Source: "artifact image of run", SourceDigest: apiDigest,
		Destinations: []code.ImageDestination{{Reference: "prod.example.com/acme/api:latest", Digest: apiDigest, State: code.ImageCopied}}}
	if err := errors.Join(f.c.ReportImageRoot(ctx, d.ID, report), f.d.EndRoot(ctx, d.Roots["api"].ID, deliverer.RootSucceeded, "")); err != nil {
		t.Fatal(err)
	}
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("TakeApply() = %t, %v", ok, err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
}

// TestRunArtifactsHeldByDeliveries keeps an artifact past its retention while a delivery that takes it runs, and
// while that delivery is the one an environment's images were last published by. The artifact expires as any other
// once the environment publishes another's, and so does the last once the environment is torn down.
func TestRunArtifactsHeldByDeliveries(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, runs := context.Background(), NewRunStore(f.pool)
	check := func(t *testing.T, when string, wantRunIDs ...uuid.UUID) {
		t.Helper()
		expired, err := runs.ExpiredArtifacts(ctx, time.Now().Add(2*time.Hour), time.Hour)
		var got []uuid.UUID
		for _, a := range expired {
			got = append(got, a.RunID)
		}
		if err != nil || !slices.Equal(got, wantRunIDs) {
			t.Errorf("ExpiredArtifacts() %s = %v, %v, want the artifacts of runs %v", when, got, err, wantRunIDs)
		}
	}
	// held is whether a delivery holds the run's artifact, as the run's page shows it.
	held := func(runID uuid.UUID) bool {
		t.Helper()
		kept, err := f.c.RunArtifacts(ctx, runID, true)
		if err != nil || len(kept) != 1 {
			t.Fatalf("RunArtifacts() = %+v, %v", kept, err)
		}
		return kept[0].Held
	}
	first := f.takeArtifact(t, runs, "pack-1", git.ZeroSHA, shaA)
	// Its job named a retention of its own, a minute: held all the same, and expired by it after.
	exec(ctx, t, f.pool, "UPDATE run_artifacts SET retention_seconds = 60 WHERE run_id = $1", first.RunID)
	check(t, "while the delivery that takes it runs")
	if !held(first.RunID) {
		t.Error("the artifact a running delivery takes isn't held")
	}
	f.publishArtifact(t, first)
	check(t, "while prod's images are that delivery's")
	// A look takes the run the delivery recorded, held to the digest its pod reported.
	f.queueLook(t, first.EnvironmentID)
	look := f.claim(t)
	if look.Kind != code.Resync || look.Images == nil || len(look.Images.Roots) != 1 || look.Images.Roots[0].Digest != apiDigest ||
		look.Images.Roots[0].Source != "artifact image of run" || !reflect.DeepEqual(look.Images.Roots[0].Artifact, first.Images.Roots[0].Artifact) {
		t.Fatalf("Claim() = %+v with %+v, want a look at the artifact the delivery took, at the digest it recorded", look, look.Images)
	}
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	second := f.takeArtifact(t, runs, "pack-2", shaA, shaB)
	check(t, "while a second delivery runs")
	f.publishArtifact(t, second)
	check(t, "once prod's images are another delivery's", first.RunID)
	if held(first.RunID) || !held(second.RunID) {
		t.Error("want the first artifact let go and the second held, once prod's images are the second delivery's")
	}
	if own, err := runs.ExpiredArtifacts(ctx, time.Now().Add(2*time.Hour), 0); err != nil || len(own) != 1 || own[0].RunID != first.RunID {
		t.Errorf("ExpiredArtifacts() where the installation keeps the rest = %+v, %v, want the first by its own retention", own, err)
	}
	exec(ctx, t, f.pool, "UPDATE environments SET deleted_at = now() WHERE id = $1", second.EnvironmentID)
	check(t, "once prod is torn down", first.RunID, second.RunID)
}
