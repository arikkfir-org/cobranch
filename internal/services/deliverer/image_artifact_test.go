package deliverer_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	plans "cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// artifactImages is what a delivery copies: root api, whose image is artifact image, which job ci/image keeps.
func artifactImages() *deliverer.Images {
	return &deliverer.Images{Commit: strings.Repeat("a", 40), Roots: []plans.ImageRoot{{Name: "api", Destinations: []string{"prod.example.com/acme/api:latest"},
		Artifact: &jobs.TakenArtifact{Name: "image", Job: "ci/image", Target: plans.ImageLayoutsDir + "/image", Required: true}}}}
}

// TestRootImageArtifact has an image root take its artifact from the latest run of the keeping job at the delivery's
// commit: it starts once that run kept it, with the run recorded on the delivery and its pod given the artifact; it
// waits, saying for which run, while that run runs; and it fails, saying why, when that run gives none.
func TestRootImageArtifact(t *testing.T) {
	commit := " (" + strings.Repeat("a", 40) + "): a delivery takes the artifact kept for the commit it delivers, on main the merge commit"
	tests := []struct {
		name       string
		keeper     runner.Keeper
		dry        bool
		wantReason string
		wantFailed bool
	}{
		{name: "kept", keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 1 << 20}},
		{name: "kept, for a dry delivery", keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 1 << 20}, dry: true},
		{name: "its run still runs", keeper: runner.Keeper{Number: 4, State: jobs.StateRunning},
			wantReason: "it waits for run #4 of job ci/image, which keeps artifact image"},
		{name: "no run of the commit", wantFailed: true, wantReason: "it takes artifact image, and job ci/image has no run of this commit" + commit},
		{name: "its run kept none", keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded}, wantFailed: true,
			wantReason: "it takes artifact image, and run #4 of job ci/image kept none" + commit},
		{name: "its run failed", keeper: runner.Keeper{Number: 4, State: jobs.StateFailed}, wantFailed: true,
			wantReason: "it takes artifact image, and run #4 of job ci/image failed" + commit},
		{name: "its run was cancelled", keeper: runner.Keeper{Number: 4, State: jobs.StateCancelled}, wantFailed: true,
			wantReason: "it takes artifact image, and run #4 of job ci/image cancelled" + commit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Images, d.DryRun, w.keeper = artifactImages(), tt.dry, tt.keeper
			api := deliverer.Root{ID: uuid.New(), Name: "api", Image: true}
			hold(w, d, api)
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			root := w.held[d.ID].Roots[0]
			if tt.wantReason != "" {
				if wantState := map[bool]deliverer.RootState{true: deliverer.RootFailed, false: deliverer.RootWaiting}[tt.wantFailed]; len(w.started) != 0 ||
					root.State != wantState || root.Reason != tt.wantReason {
					t.Fatalf("root = %s, %q, with %d pods, want %s, %q and none; events %q", root.State, root.Reason, len(w.started), wantState, tt.wantReason, w.events)
				}
				return
			}
			checkArtifactPod(t, w, d, tt.dry)
		})
	}
}

// checkArtifactPod checks that d's one pod takes artifact image of run #4, which d's images record: its volume, and
// a run that names the artifact, where its archive is, and the run for people.
func checkArtifactPod(t *testing.T, w *world, d deliverer.Delivery, dry bool) {
	t.Helper()
	if len(w.started) != 1 {
		t.Fatalf("started %+v, want root api's pod; events %q", w.started, w.events)
	}
	taken := &jobs.TakenArtifact{Name: "image", Job: "ci/image", Target: "/cobranch-image/image", Required: true, RunNumber: 4, Size: 1 << 20}
	var run plans.ImageRun
	if err := json.Unmarshal([]byte(w.started[0].Env["COBRANCH_IMAGE"]), &run); err != nil {
		t.Fatal(err)
	}
	want := plans.ImageRun{Action: plans.ImagePublish, Name: "api", Source: "artifact image of run #4", Destinations: []string{"prod.example.com/acme/api:latest"},
		Artifact: taken, RunsURL: "http://rest/v1/orgs/acme/repos/site/runs"}
	if dry {
		want.Action = plans.ImageLook
	}
	if !reflect.DeepEqual(run, want) || !reflect.DeepEqual(w.started[0].Artifact, taken) {
		t.Errorf("run = %+v, its pod's artifact %+v, want %+v with artifact %+v", run, w.started[0].Artifact, want, taken)
	}
	kept := w.keptImages[d.ID]
	if len(kept.Roots) != 1 || !reflect.DeepEqual(kept.Roots[0].Artifact, taken) || kept.Roots[0].Source != "artifact image of run #4" {
		t.Errorf("kept images %+v, want root api with run #4", kept)
	}
}

// TestRootImageArtifactLook has a look at what a delivery published take the run that delivery recorded, whatever
// the job ran since, held to the digest it recorded.
func TestRootImageArtifactLook(t *testing.T) {
	w, d := newWorld(), delivery()
	d.Kind, d.Images = code.Resync, artifactImages()
	d.Images.Roots[0].Artifact.RunNumber, d.Images.Roots[0].Artifact.Size, d.Images.Roots[0].Source = 4, 1<<20, "artifact image of run #4"
	d.Images.Roots[0] = plans.Recorded(d.Images.Roots[0], recordedDigest)
	w.keeper = runner.Keeper{Number: 9, State: jobs.StateSucceeded, Size: 1}
	hold(w, d, deliverer.Root{ID: uuid.New(), Name: "api", Image: true})
	if err := service(w, settings, true).Follow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.started) != 1 || w.started[0].Artifact.RunNumber != 4 || !strings.Contains(w.started[0].Env["COBRANCH_IMAGE"], `"digest":"`+recordedDigest+`"`) ||
		!strings.Contains(w.started[0].Env["COBRANCH_IMAGE"], `"source":"artifact image of run #4"`) {
		t.Errorf("started %+v, want one pod that takes run #4's artifact, held to the recorded digest", w.started)
	}
}
