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
	plans "cobranch.dev/internal/services/delivery"
)

// TestTeardown deletes what an environment holds, then its namespace, and ends Succeeded once both are gone; it looks
// again while something remains, and fails once the teardown timeout passed, naming what remains. Each look, the root
// keeps what the cluster no longer holds, pruned.
func TestTeardown(t *testing.T) {
	const running, gone = "root  running", "root  succeeded: "
	const keepsBoth, keepsOld = `root  keeps ["ConfigMap/site pruned" "ConfigMap/old pruned"]`, `root  keeps ["ConfigMap/old pruned"]`
	deleted := "deleted 2 from website-x"
	tests := []struct {
		name      string
		noCluster bool
		started   time.Duration
		world     func(*world)
		want      []string
		wantErr   bool
	}{
		{name: "all gone", want: []string{running, deleted, keepsBoth, "released namespace website-x: true", gone, `teardown succeeded "", holding []`}},
		{name: "an object someone else holds now, which it didn't delete", world: func(w *world) { w.gone = []deliverer.Object{object("old")} },
			want: []string{running, deleted, keepsOld, "released namespace website-x: true", gone, `teardown succeeded "", holding []`}},
		{name: "objects that remain", world: func(w *world) {
			w.gone, w.remaining = []deliverer.Object{object("old")}, []deliverer.Object{object("site")}
		},
			want: []string{running, deleted, keepsOld, "looking again at 09:00:15"}},
		{name: "objects that remain past the timeout", started: 11 * time.Minute,
			world: func(w *world) { w.gone, w.remaining = nil, []deliverer.Object{object("site"), object("old")} },
			want: []string{deleted, `teardown failed "2 objects remain after 10m0s: ConfigMap/site, ConfigMap/old", ` +
				`holding ["ConfigMap/site:unknown" "ConfigMap/old:unknown"]`}},
		{name: "a namespace that is still deleting", world: func(w *world) { w.released = false },
			want: []string{running, deleted, keepsBoth, "released namespace website-x: false", "looking again at 09:00:15"}},
		{name: "a namespace still there past the timeout", started: 11 * time.Minute, world: func(w *world) { w.released = false },
			want: []string{deleted, keepsBoth, "released namespace website-x: false",
				`teardown failed "namespace website-x is still there after 10m0s", holding []`}},
		{name: "a delete that fails", wantErr: true, world: func(w *world) {
			w.gone, w.remaining, w.teardownErr = []deliverer.Object{object("old")}, []deliverer.Object{object("site")}, errors.New("deleting ConfigMap/site: forbidden")
		}, want: []string{running, deleted, keepsOld, "looking again at 09:00:15"}},
		{name: "a delete that fails past the timeout keeps what it deleted", started: 11 * time.Minute, world: func(w *world) {
			w.gone, w.remaining, w.teardownErr = []deliverer.Object{object("old")}, []deliverer.Object{object("site")}, errors.New("forbidden")
		}, want: []string{deleted, keepsOld, `teardown failed "1 object remains after 10m0s: ConfigMap/site; the last attempt failed: ` +
			`deleting environment ` + "ENV" + `'s objects: forbidden", holding ["ConfigMap/site:unknown"]`}},
		{name: "no cluster, and nothing applied there", noCluster: true, world: func(w *world) { w.inventory = nil },
			want: []string{gone, `teardown succeeded "", holding []`}},
		{name: "no cluster, with what it holds", noCluster: true,
			want: []string{`teardown failed "this installation requires a clusterSecretID on every target", ` +
				`holding ["ConfigMap/site:unknown" "ConfigMap/old:unknown"]`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, env := teardownWorld(tt.world, tt.started)
			_, err := service(w, settings, tt.noCluster).Dispatch(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Dispatch() = %v, want an error: %t", err, tt.wantErr)
			}
			want := slices.Concat([]string{"claimed #7 until 09:02:00", "deleting", "holding teardown #7 until 09:02:00"}, tt.want)
			for i := range want {
				want[i] = strings.ReplaceAll(want[i], "ENV", env.ID.String())
			}
			if !slices.Equal(w.events, want) {
				t.Errorf("events = %q, want %q", w.events, want)
			}
		})
	}
}

// teardownWorld is a world whose one queued delivery is teardown #7 of a preview, holding site and old as change
// leaves them, which no root applied: its one root, without a name, deletes them, the cluster then holding neither
// unless change says otherwise, and began to started ago if that is some time.
func teardownWorld(change func(*world), started time.Duration) (*world, deliverer.Environment) {
	w, d := newWorld(), delivery()
	d.Kind, d.SHA = code.Teardown, ""
	w.inventory = []deliverer.Object{object("site"), object("old")}
	w.gone = w.inventory
	if change != nil {
		change(w)
	}
	env := deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID, TargetID: d.TargetID, Target: "preview",
		Namespace: "website-x"}
	unnamed := deliverer.Root{ID: uuid.New(), State: deliverer.RootWaiting, StartedAt: now}
	if started > 0 {
		unnamed.State, unnamed.StartedAt = deliverer.RootRunning, now.Add(-started)
	}
	w.teardowns[d.ID] = deliverer.Teardown{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: 7, Environment: env,
		Inventory: w.inventory, StartedAt: now.Add(-started), Roots: []deliverer.Root{unnamed}}
	w.queued = []deliverer.Delivery{d}
	return w, env
}

// TestFollowTeardown follows a teardown that deletes, without a render pod to look at, and leaves one another
// controller holds.
func TestFollowTeardown(t *testing.T) {
	w, d := newWorld(), delivery()
	held := uuid.New()
	env := deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID, Namespace: "website-x"}
	w.teardowns[d.ID] = deliverer.Teardown{ID: d.ID, Number: 7, Environment: env, StartedAt: now,
		Roots: []deliverer.Root{{ID: uuid.New(), State: deliverer.RootWaiting}}}
	w.working = []deliverer.Working{
		{ID: d.ID, OrgID: d.OrgID, Number: 7, Kind: code.Teardown, State: code.DeliveryDeleting},
		{ID: held, OrgID: d.OrgID, Number: 8, Kind: code.Teardown, State: code.DeliveryDeleting},
	}
	if err := service(w, settings, false).Follow(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"holding teardown #7 until 09:02:00", "root  running", "deleted 0 from website-x", "released namespace website-x: true",
		"root  succeeded: ", `teardown succeeded "", holding []`}
	if !slices.Equal(w.events, want) {
		t.Errorf("events = %q, want %q", w.events, want)
	}
}

// TestTeardownRoots plans the roots a teardown takes apart in the reverse of the order they deliver in, the objects
// no root applied first.
func TestTeardownRoots(t *testing.T) {
	of := func(root, name string) deliverer.Object {
		o := object(name)
		o.Root = root
		return o
	}
	infra := func(roots ...plans.TerraformRoot) *deliverer.Terraform { return &deliverer.Terraform{Roots: roots} }
	tests := []struct {
		name      string
		inventory []deliverer.Object
		terraform *deliverer.Terraform
		releases  []deliverer.Release
		namespace string
		dependsOn map[string][]string
		want      []string
	}{
		{name: "nothing"},
		{name: "a namespace alone", namespace: "website-x", want: []string{"kubernetes "}},
		{name: "objects no root applied, before the Terraform roots, last first", namespace: "website-x",
			inventory: []deliverer.Object{object("site")}, terraform: infra(plans.TerraformRoot{Name: "network"}, plans.TerraformRoot{Name: "dns"}),
			want: []string{"kubernetes ", "terraform dns", "terraform network"}},
		{name: "a Kubernetes root after the Terraform root that depends on it, and before the one it depends on", namespace: "website-x",
			inventory: []deliverer.Object{of("crds", "site"), of("crds", "old")},
			terraform: infra(plans.TerraformRoot{Name: "cluster"}, plans.TerraformRoot{Name: "dns", DependsOn: []string{"crds"}}),
			dependsOn: map[string][]string{"crds": {"cluster"}},
			want:      []string{"terraform dns", "kubernetes crds", "terraform cluster"}},
		{name: "Kubernetes roots in the reverse of what they depend on", namespace: "website-x",
			inventory: []deliverer.Object{of("app", "site"), of("crds", "old"), object("stray")},
			dependsOn: map[string][]string{"app": {"crds"}, "crds": {"gone"}},
			want:      []string{"kubernetes ", "kubernetes app", "kubernetes crds"}},
		{name: "objects of a root that is now Terraform's go with those no root applied",
			inventory: []deliverer.Object{of("dns", "site")}, terraform: infra(plans.TerraformRoot{Name: "dns"}),
			want: []string{"kubernetes ", "terraform dns"}},
		{name: "a Helm root's release after the Kubernetes root that depends on it, its objects under it", namespace: "website-x",
			inventory: []deliverer.Object{of("app", "site"), of("web", "deployment")},
			releases:  []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x"}}, dependsOn: map[string][]string{"app": {"web"}},
			want: []string{"kubernetes app", "helm web"}},
		{name: "a release alone leaves no root for the namespace, which its release's uninstall leaves", namespace: "website-x",
			releases: []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x"}}, want: []string{"helm web"}},
		{name: "roots that depend on each other in a circle keep their order, reversed",
			inventory: []deliverer.Object{of("a", "site"), of("b", "old")}, dependsOn: map[string][]string{"a": {"b"}, "b": {"a"}},
			want: []string{"kubernetes b", "kubernetes a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := teardownRoots(t, deliverer.TeardownRoots(tt.inventory, tt.terraform, tt.releases, tt.namespace, tt.dependsOn)); !slices.Equal(got, tt.want) {
				t.Errorf("TeardownRoots() = %q, want %q", got, tt.want)
			}
		})
	}
}

// teardownRoots lists roots as "<kind> <name>", each of which must wait and depend on nothing.
func teardownRoots(t *testing.T, roots []deliverer.Root) []string {
	t.Helper()
	var got []string
	for _, r := range roots {
		kind := "kubernetes "
		switch {
		case r.Terraform:
			kind = "terraform "
		case r.Helm:
			kind = "helm "
		}
		if r.State != deliverer.RootWaiting || len(r.DependsOn) > 0 {
			t.Errorf("root %s = %+v, want it waiting and depending on nothing", r.Name, r)
		}
		got = append(got, kind+r.Name)
	}
	return got
}
