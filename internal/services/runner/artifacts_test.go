package runner_test

import (
	"context"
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
