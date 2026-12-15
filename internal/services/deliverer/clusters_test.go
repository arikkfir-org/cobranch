package deliverer_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/secrets"
)

// TestRootOtherCluster renders a root of a delivery to another cluster once its target reads the kubeconfig in the
// cluster's secret and the controller opens it, for what that cluster serves; and fails it, and the delivery with
// it, saying why, when the target may not read the secret, the secret is gone, the kubeconfig is refused or the
// cluster doesn't answer.
func TestRootOtherCluster(t *testing.T) {
	secret := uuid.MustParse("0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90")
	claimed := "holding #7's roots until 09:02:00"
	tests := []struct {
		name  string
		world func(*world)
		want  []string
	}{
		{name: "a kubeconfig the target reads", want: []string{claimed, `opened "apiVersion: v1"`, "root * running", "started render pod", "let go of the roots held until 09:02:00"}},
		{name: "an organization's secret the target may not read", world: func(w *world) {
			w.secretErr = &secrets.RefusedError{Label: secrets.Label{ID: secret, Name: "prod-kubeconfig"}}
		}, want: failedRoot(claimed, `target preview may not read the organization's secret "prod-kubeconfig", which holds its cluster's kubeconfig: grant it Secret reader on the secret`)},
		{name: "a repository's secret the target may not read", world: func(w *world) {
			w.secretErr = &secrets.RefusedError{Label: secrets.Label{ID: secret, Name: "preview-kubeconfig", Repo: "api"}}
		}, want: failedRoot(claimed, `target preview may not read repository api's secret "preview-kubeconfig", which holds its cluster's kubeconfig: grant it Secret reader on the secret`)},
		{name: "a secret that is gone", world: func(w *world) { w.secretErr = &secrets.RefusedError{Label: secrets.Label{ID: secret}, Missing: true} },
			want: failedRoot(claimed, "secret "+secret.String()+", which holds target preview's kubeconfig, isn't there")},
		{name: "no secrets key", world: func(w *world) { w.secretErr = secrets.ErrNoSecretsKey },
			want: failedRoot(claimed, "this installation has no secrets key to open its secrets with")},
		{name: "a kubeconfig the controller refuses", world: func(w *world) {
			w.openErr = fmt.Errorf("%w: user ci: exec plugins are refused", deliverer.ErrRefused)
		}, want: failedRoot(claimed, `the kubeconfig in repository api's secret "preview-kubeconfig": user ci: exec plugins are refused`)},
		{name: "a cluster that doesn't answer", world: func(w *world) { w.capErr = errors.New("dial tcp 10.0.0.1:443: i/o timeout") },
			want: failedRoot(claimed, `opened "apiVersion: v1"`, "reaching the cluster failed: dial tcp 10.0.0.1:443: i/o timeout")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Cluster = &secret
			w.kubeconfigs[secret] = []byte("apiVersion: v1")
			if tt.world != nil {
				tt.world(w)
			}
			hold(w, d, everyRoot())
			// Without a cluster of its own, the installation still delivers to others.
			if err := service(w, settings, true).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := trimmed(w.events); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}

// failedRoot is what a delivery whose one root fails for reason does after before: the root fails, and the delivery
// with it.
func failedRoot(before ...string) []string {
	reason := before[len(before)-1]
	return append(before[:len(before)-1], "root * failed: "+reason, "failed: "+reason, "let go of the roots held until 09:02:00")
}

// TestDispatchResync applies an environment's last render again, as it applies a commit's, without a render pod or an
// annotation, and fails a resync that finds no render.
func TestDispatchResync(t *testing.T) {
	tests := []struct {
		name     string
		rendered bool
		want     []string
	}{
		{name: "a render to apply again", rendered: true, want: []string{"claimed #7 until 09:02:00", "applying #7 until 09:02:00",
			"prepared namespace website-x", `applied "kind: ConfigMap" to website-x`, "pruned 2 against 2",
			`recorded succeeded, healthy: successful "Healthy"`}},
		{name: "no render", want: []string{"claimed #7 until 09:02:00", "applying #7 until 09:02:00",
			`recorded failed, healthy: failed "No delivery of a commit to this environment succeeded, so there is no render to apply again"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Kind = code.Resync
			w.queued = []deliverer.Delivery{d}
			w.applied = []deliverer.Object{object("site"), object("settings")}
			w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
				Kind: code.Resync, Target: "preview", SHA: d.SHA, Namespace: "website-x", Health: code.Healthy,
				Manifests: []byte("kind: ConfigMap"), Rendered: tt.rendered, Inventory: []deliverer.Object{object("site"), object("settings")}}
			if _, err := service(w, settings, false).Dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(w.events, tt.want) {
				t.Errorf("events = %q, want %q", w.events, tt.want)
			}
			if len(w.recorded) != 1 || w.recorded[0].Apply.Kind != code.Resync {
				t.Errorf("recorded %v, want the resync's outcome", w.recorded)
			}
		})
	}
}

// observation is an environment in namespace, due to be compared with its cluster.
func observation(namespace string) deliverer.Observation {
	return deliverer.Observation{Environment: deliverer.Environment{ID: uuid.New(), Namespace: namespace}, Revision: "3b7d0c4", Manifests: []byte("kind: ConfigMap\n")}
}

// dryObservation is observation of an environment in dry mode.
func dryObservation(namespace string) deliverer.Observation {
	o := observation(namespace)
	o.DryRun = true
	return o
}

// TestSchedule looks at the environments every DriftInterval, compares those the store answers with their clusters,
// and queues the resync of each that differs, naming how; one in dry mode that matches is recorded so.
func TestSchedule(t *testing.T) {
	many := []string{"Deployment/a differs", "Deployment/b differs", "Deployment/c differs", "Deployment/d differs", "Deployment/e differs",
		"Deployment/f differs", "Deployment/g differs"}
	tests := []struct {
		name         string
		observations []deliverer.Observation
		differences  map[string][]string
		superseded   bool
		scheduleErr  error
		wantEvents   []string
		wantErr      string
	}{
		{name: "none is due to be compared", wantEvents: []string{"scheduled every 10m0s"}},
		{name: "an environment that matches its render", observations: []deliverer.Observation{observation("shop")},
			wantEvents: []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`}},
		{name: "an environment in dry mode that matches its render", observations: []deliverer.Observation{dryObservation("shop")},
			wantEvents: []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`, "shop at 3b7d0c4 matches"}},
		{name: "an environment that drifted", observations: []deliverer.Observation{observation("shop"), observation("blog")},
			differences: map[string][]string{"blog": {"ConfigMap/a differs", "Deployment/web is missing"}},
			wantEvents: []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`, `compared blog with "kind: ConfigMap\n"`,
				"blog at 3b7d0c4 drifted: drift: ConfigMap/a differs; Deployment/web is missing"}},
		{name: "more differences than a reason names", observations: []deliverer.Observation{observation("shop")},
			differences: map[string][]string{"shop": many},
			wantEvents: []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`,
				"shop at 3b7d0c4 drifted: drift: Deployment/a differs; Deployment/b differs; Deployment/c differs; Deployment/d differs; Deployment/e differs; and 2 more"}},
		{name: "a delivery came meanwhile", observations: []deliverer.Observation{observation("shop")}, superseded: true,
			differences: map[string][]string{"shop": {"ConfigMap/a differs"}},
			wantEvents:  []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`, "shop at 3b7d0c4 drifted: drift: ConfigMap/a differs"}},
		{name: "a cluster that doesn't answer, and the next one still compared", observations: []deliverer.Observation{observation("unreachable"), observation("shop")},
			wantEvents: []string{"scheduled every 10m0s", `compared unreachable with "kind: ConfigMap\n"`, `compared shop with "kind: ConfigMap\n"`},
			wantErr:    "no route to host"},
		{name: "a schedule that failed partway still compares what it answered", observations: []deliverer.Observation{observation("shop")},
			scheduleErr: errors.New("database is gone"),
			wantEvents:  []string{"scheduled every 10m0s", `compared shop with "kind: ConfigMap\n"`}, wantErr: "scheduling the environments: database is gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			w.observations, w.differences, w.superseded, w.scheduleErr = tt.observations, tt.differences, tt.superseded, tt.scheduleErr
			err := service(w, settings, false).Schedule(context.Background())
			if (tt.wantErr == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Schedule() = %v, want %q", err, tt.wantErr)
			}
			if !slices.Equal(w.events, tt.wantEvents) {
				t.Errorf("events = %q, want %q", w.events, tt.wantEvents)
			}
		})
	}
}

// TestDispatchLeavesCluster moves a claimed delivery's environment from its kubeconfig's cluster to the installation's
// own once the default branch names no cluster secret for its target, for a repository the operator listed alone,
// and fails the delivery when the environment's namespace is another's there.
func TestDispatchLeavesCluster(t *testing.T) {
	const held = "Namespace website-x is another environment's in this installation's cluster"
	tests := []struct {
		name                         string
		targetNamesNoCluster, listed bool
		moveRefusal                  string
		want                         []string
	}{
		{name: "a listed repository whose target dropped its secret", targetNamesNoCluster: true, listed: true,
			want: []string{"claimed #7 until 09:02:00", "moved the environment to the installation's cluster", "prepared job namespace", "rendering"}},
		{name: "a repository the operator didn't list keeps its kubeconfig", targetNamesNoCluster: true,
			want: []string{"claimed #7 until 09:02:00", "prepared job namespace", "rendering"}},
		{name: "a target that still names its secret", listed: true,
			want: []string{"claimed #7 until 09:02:00", "prepared job namespace", "rendering"}},
		{name: "a namespace another environment holds here", targetNamesNoCluster: true, listed: true, moveRefusal: held,
			want: []string{"claimed #7 until 09:02:00", "failed: " + held}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			d := delivery()
			secretID := uuid.New()
			d.Cluster, d.TargetNamesNoCluster = &secretID, tt.targetNamesNoCluster
			if tt.listed {
				w.listedRepositoryIDs = []uuid.UUID{d.RepoID}
			}
			w.queued, w.moveRefusal = []deliverer.Delivery{d}, tt.moveRefusal
			started, err := service(w, settings, true).Dispatch(context.Background())
			if err != nil || !started {
				t.Fatalf("Dispatch() = %t, %v", started, err)
			}
			if got := trimmed(w.events); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}
