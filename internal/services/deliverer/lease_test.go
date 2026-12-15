package deliverer_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/runner"
)

// TestRootStartFails puts a root whose pod didn't start back to waiting, for the next pass to start, and answers why.
func TestRootStartFails(t *testing.T) {
	w, d := newWorld(), delivery()
	root := deliverer.Root{ID: uuid.New(), Name: "crds"}
	hold(w, d, root)
	w.startErr = errors.New("the API server didn't answer")
	err := service(w, settings, false).Follow(context.Background())
	if err == nil || !strings.Contains(err.Error(), "the API server didn't answer") {
		t.Errorf("Follow() = %v, want the start's error", err)
	}
	want := []string{"holding #7's roots until 09:02:00", "root crds running", "root crds waiting again", "let go of the roots held until 09:02:00"}
	if got := trimmed(w.events); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestLease keeps a controller's lease on a delivery while a pass that renders its roots, or applies it, works past
// it, and stops a pass whose lease another controller holds, so that two controllers never work one delivery
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/root-causes/2026-12-15-vanished-root-pods.md).
func TestLease(t *testing.T) {
	short := settings
	short.Lease = 40 * time.Millisecond
	tests := []struct {
		name string
		// states are the roots' by name, the Kubernetes root crds rendered when it runs.
		states  map[string]deliverer.RootState
		takes   time.Duration
		lost    bool
		wantErr string
		want    []string
	}{
		{name: "a root's apply that outlives the lease keeps it",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running, "app": waiting}, takes: 100 * time.Millisecond,
			want: []string{`applied "kind: crds" to website-x`, `recorded root crds succeeded, holding ["ConfigMap/site:unknown@crds"]: `,
				"root app running", "started render pod"}},
		{name: "the delivery's apply that outlives its lease keeps it",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": succeeded, "app": succeeded}, takes: 100 * time.Millisecond,
			want: []string{`applied "kind: crds, kind: app" to website-x`, `recorded succeeded, healthy: successful "Healthy"`}},
		{name: "a pass whose lease another controller holds stops",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running, "app": waiting}, takes: 10 * time.Second,
			lost: true, wantErr: "another controller holds it",
			want: []string{`stopped applying "kind: crds" to website-x`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := leaseWorld(tt.states)
			w.applyTakes, w.keepLost = tt.takes, tt.lost
			began := time.Now()
			err := service(w, short, false).Follow(context.Background())
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Follow() = %v, want %q", err, tt.wantErr)
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("Follow() took %s, want it to stop once it lost its lease", took)
			}
			checkLease(t, w.events, tt.lost, tt.want)
		})
	}
}

// checkLease checks that events kept the lease unless lost, and hold want, in any order; a pass that lost its lease
// leaves root crds for the controller that holds the delivery.
func checkLease(t *testing.T, events []string, lost bool, want []string) {
	t.Helper()
	if kept := slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "kept the lease until") }); kept == lost {
		t.Errorf("events = %q, want the lease kept: %t", events, !lost)
	}
	for _, e := range want {
		if !slices.Contains(events, e) {
			t.Errorf("events = %q, want %q among them", events, e)
		}
	}
	if lost && slices.ContainsFunc(events, func(e string) bool { return strings.HasPrefix(e, "recorded root crds") }) {
		t.Errorf("events = %q, want root crds left for the controller that holds the delivery", events)
	}
}

// leaseWorld is a world holding a rendering delivery whose roots stand as states say, crds' render in and its pod
// done when it runs.
func leaseWorld(states map[string]deliverer.RootState) *world {
	w, d, roots := newWorld(), delivery(), graph()
	d.Terraform = terraform()
	d.Terraform.Roots[0].Name, d.Terraform.Roots[1].Name = "infra", "edge"
	w.applied = []deliverer.Object{object("site")}
	w.pods[d.OrgID] = map[uuid.UUID]runner.Pod{}
	for i := range roots {
		r := &roots[i]
		r.State, r.StartedAt = states[r.Name], now
		if r.Name == "crds" && r.State == running {
			r.Rendered = true
			w.pods[d.OrgID][r.ID] = done
			w.rootApplies[r.ID] = deliverer.RootApply{DeliveryID: d.ID, Manifests: []byte("kind: crds"),
				Environment: deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, Namespace: "website-x"}}
		}
	}
	hold(w, d, roots...)
	w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
		Kind: code.DeliverCommit, Target: "preview", SHA: d.SHA, Namespace: "website-x", Health: code.Healthy,
		Manifests: []byte("kind: crds, kind: app"), Rendered: true, Inventory: []deliverer.Object{object("site")}}
	return w
}
