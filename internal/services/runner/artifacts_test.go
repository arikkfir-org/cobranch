package runner_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// artifacts is runner.ArtifactStore and runner.ArtifactArchive: what one run registered, the size of each archive the
// object store holds, and what was settled and deleted.
type artifacts struct {
	registered []runner.Artifact
	unsettled  map[uuid.UUID]runner.Standing
	sizes      map[string]int64
	events     []string
	// keepers are the latest run of each job at the commit, by the job's name.
	keepers map[string]runner.Keeper
}

func (a *artifacts) Keeper(_ context.Context, _ uuid.UUID, _, job, _ string) (runner.Keeper, error) {
	return a.keepers[job], nil
}

func (a *artifacts) PendingArtifacts(context.Context, uuid.UUID) ([]runner.Artifact, error) {
	return a.registered, nil
}

func (a *artifacts) UnsettledRuns(context.Context) (map[uuid.UUID]runner.Standing, error) {
	return a.unsettled, nil
}

func (a *artifacts) SettleArtifact(_ context.Context, _ uuid.UUID, name string, kept bool) error {
	a.events = append(a.events, map[bool]string{true: "kept ", false: "forgot "}[kept]+name)
	return nil
}

func (a *artifacts) Size(_ context.Context, _, _ uuid.UUID, name string) (int64, error) {
	if size, ok := a.sizes[name]; ok {
		return size, nil
	}
	return -1, nil
}

func (a *artifacts) Delete(_ context.Context, _, _ uuid.UUID, name string) error {
	a.events = append(a.events, "deleted "+name)
	return nil
}

func TestFollowKeepsArtifacts(t *testing.T) {
	image, always := runner.Artifact{Name: "image", Size: 3}, runner.Artifact{Name: "report", Size: 3, SaveOnFailures: true}
	tests := []struct {
		name    string
		outcome runner.Outcome
		sizes   map[string]int64
		want    []string
	}{
		{name: "a run that succeeded keeps both", outcome: runner.Succeeded, sizes: map[string]int64{"image": 3, "report": 3},
			want: []string{"kept image", "kept report"}},
		{name: "a run that failed keeps what asks to be kept on failures", outcome: runner.Failed, sizes: map[string]int64{"image": 3, "report": 3},
			want: []string{"deleted image", "forgot image", "kept report"}},
		{name: "an archive of another size goes", outcome: runner.Succeeded, sizes: map[string]int64{"image": 2, "report": 3},
			want: []string{"deleted image", "forgot image", "kept report"}},
		{name: "an archive never uploaded goes", outcome: runner.Succeeded, sizes: map[string]int64{"image": 3},
			want: []string{"kept image", "deleted report", "forgot report"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &store{running: []runner.Running{{ID: id("aaaa"), OrgID: id("0001"), RepoID: id("0002"), StartedAt: now.Add(-time.Minute)}}}
			c := &cluster{pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{id("0001"): {id("aaaa"): {Outcome: tt.outcome}}}}
			a := &artifacts{registered: []runner.Artifact{image, always}, sizes: tt.sizes}
			svc := runner.NewService(s, c, vault{}, archive{}, &poster{}, authz{}, settings).WithArtifacts(a, a)
			svc.SetClock(func() time.Time { return now })
			if err := svc.Follow(context.Background()); err != nil {
				t.Fatalf("Follow() = %v", err)
			}
			if !slices.Equal(a.events, tt.want) {
				t.Errorf("artifacts %q, want %q", a.events, tt.want)
			}
		})
	}
}

// A run that ended without the controller, its pod gone, has its artifacts settled by the sweep.
func TestSweepSettlesArtifacts(t *testing.T) {
	a := &artifacts{registered: []runner.Artifact{{Name: "image", Size: 3}, {Name: "report", Size: 3, SaveOnFailures: true}},
		sizes:     map[string]int64{"image": 3, "report": 3},
		unsettled: map[uuid.UUID]runner.Standing{id("aaaa"): {RepoID: id("0002"), State: jobs.StateCancelled}}}
	svc := runner.NewService(&store{}, &cluster{}, vault{}, archive{}, &poster{}, authz{}, settings).WithArtifacts(a, a)
	svc.SetClock(func() time.Time { return now })
	if err := svc.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep() = %v", err)
	}
	if want := []string{"deleted image", "forgot image", "kept report"}; !slices.Equal(a.events, want) {
		t.Errorf("artifacts %q, want %q", a.events, want)
	}
}

func TestDispatchTakesArtifacts(t *testing.T) {
	claimed := "claimed #7 until 09:02:00"
	image := jobs.TakenArtifact{Name: "image", Job: "build", Target: "/in", Required: true}
	optional := jobs.TakenArtifact{Name: "image", Job: "build", Target: "/in"}
	kept := func(t jobs.TakenArtifact) []jobs.TakenArtifact {
		t.RunNumber, t.Size = 4, 100
		return []jobs.TakenArtifact{t}
	}
	tests := []struct {
		name       string
		takes      jobs.TakenArtifact
		keeper     runner.Keeper
		noStore    bool
		want       []jobs.TakenArtifact
		wantEvents []string
	}{
		{name: "a keeper that succeeded and kept it", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 100},
			want: kept(image), wantEvents: []string{claimed, "running"}},
		{name: "a rerun takes from the latest run", takes: optional, keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded, Size: 100},
			want: kept(optional), wantEvents: []string{claimed, "running"}},
		{name: "a keeper that is queued", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateQueued},
			wantEvents: []string{claimed, "deferred until 09:00:05: waits for run #4 of job build, which keeps artifact image"}},
		{name: "a keeper that runs, for one not required", takes: optional, keeper: runner.Keeper{Number: 4, State: jobs.StateRunning},
			wantEvents: []string{claimed, "deferred until 09:00:05: waits for run #4 of job build, which keeps artifact image"}},
		{name: "a keeper that waits for a member", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateWaiting},
			wantEvents: []string{claimed, "deferred until 09:00:05: waits for run #4 of job build, which keeps artifact image"}},
		{name: "a keeper that failed", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateFailed},
			wantEvents: []string{claimed, "failed: it takes artifact image, and run #4 of job build failed"}},
		{name: "a keeper that failed and kept it all the same", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateFailed, Size: 100},
			wantEvents: []string{claimed, "failed: it takes artifact image, and run #4 of job build failed"}},
		{name: "a keeper that was cancelled", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateCancelled},
			wantEvents: []string{claimed, "failed: it takes artifact image, and run #4 of job build cancelled"}},
		{name: "a keeper that kept none", takes: image, keeper: runner.Keeper{Number: 4, State: jobs.StateSucceeded},
			wantEvents: []string{claimed, "failed: it takes artifact image, and run #4 of job build kept none"}},
		{name: "a keeper that never ran", takes: image,
			wantEvents: []string{claimed, "failed: it takes artifact image, and job build has no run of this commit"}},
		{name: "a keeper that failed, for one not required", takes: optional, keeper: runner.Keeper{Number: 4, State: jobs.StateFailed},
			want: []jobs.TakenArtifact{optional}, wantEvents: []string{claimed, "running"}},
		{name: "a keeper that never ran, for one not required", takes: optional,
			want: []jobs.TakenArtifact{optional}, wantEvents: []string{claimed, "running"}},
		{name: "an installation that keeps no artifacts", takes: optional, noStore: true,
			wantEvents: []string{claimed, "failed: this installation keeps no artifacts"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, started := dispatchTaker(t, tt.takes, tt.keeper, !tt.noStore)
			if !slices.Equal(events, tt.wantEvents) {
				t.Fatalf("events = %q, want %q", events, tt.wantEvents)
			}
			if len(started) == 0 {
				return
			}
			l := started[0]
			listed, _ := json.Marshal(tt.want)
			if got := l.ContainerEnv[runner.ArtifactsRestoreContainer][runner.TakesVariable]; !slices.Equal(l.Takes, tt.want) || got != string(listed) {
				t.Errorf("launch takes %+v, its container %s, want %+v", l.Takes, got, tt.want)
			}
		})
	}
}

// dispatchTaker dispatches the queued run of a job that takes an artifact of job build, whose latest run is keeper,
// and answers the store's events and what the cluster started. keeps is whether the installation keeps artifacts.
func dispatchTaker(t *testing.T, takes jobs.TakenArtifact, keeper runner.Keeper, keeps bool) ([]string, []runner.Launch) {
	t.Helper()
	s := &store{queued: []runner.Run{scriptRun(func(j *jobs.Job) { j.Takes = []jobs.TakenArtifact{takes} })}, tokens: map[uuid.UUID]time.Time{}}
	c := &cluster{}
	svc := runner.NewService(s, c, vault{values: map[uuid.UUID][]byte{id("5ec1"): []byte("s3cret")}}, archive{}, &poster{}, authz{}, settings)
	if keeps {
		a := &artifacts{keepers: map[string]runner.Keeper{"build": keeper}}
		svc = svc.WithArtifacts(a, a)
	}
	svc.SetClock(func() time.Time { return now })
	if _, err := svc.Dispatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s.events, c.started
}
