package deliverer_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/runner"
)

// routeURL is the cluster route the tests' installation serves, and noRouteWhy why a Helm root fails without one.
const (
	routeURL   = "http://cobranch-controller.cobranch.svc:8090"
	noRouteWhy = "this installation serves no cluster route, through which a Helm root's pod reaches its cluster"
)

// web is a Helm root that installs release web in the environment's namespace, as the tests name it.
func web() deliverer.Root {
	return deliverer.Root{ID: uuid.MustParse("0195d3c4-0000-7000-8000-00000000b001"), Name: "web", Helm: true,
		Release: deliverer.Release{Root: "web", Name: "web", Namespace: "website-x", Timeout: 5 * time.Minute}}
}

// releaseArgs are `cobranch release`'s flags for web at the tests' delivery, then more.
func releaseArgs(d deliverer.Delivery, more ...string) []string {
	return append([]string{"release", "--target", "preview", "--namespace", "website-x", "--branch", "feature/x", "--commit", d.SHA,
		"--repository", "site", "--organization", "acme", "--root", "web"}, more...)
}

// TestReleasePods starts `cobranch release` for a Helm root, in a pod that checks the commit out and reaches the
// cluster only through the cluster route: with the revision a delivery last recorded, or, for a root whose render an
// environment holds, taking those objects over; with when the release's earlier roots last reached the cluster, past
// the route's check, for a revision their Helm left pending; dry for a dry delivery. A release the commit no longer declares is
// uninstalled, without a checkout. Without a route, the root fails.
func TestReleasePods(t *testing.T) {
	dropped := web()
	dropped.Name, dropped.Dropped = "web (dropped)", true
	tests := []struct {
		name         string
		root         deliverer.Root
		dry, noRoute bool
		world        func(w *world, d deliverer.Delivery)
		wantArgs     []string
		wantCheckout bool
		want         []string
	}{
		{name: "a release no delivery recorded", root: web(), wantArgs: releaseArgs(delivery()), wantCheckout: true,
			want: []string{"prepared namespace website-x", "root web running", "started render pod"}},
		{name: "a release a delivery recorded", root: web(), wantArgs: releaseArgs(delivery(), "--revision", "3"), wantCheckout: true,
			world: func(w *world, d deliverer.Delivery) {
				w.releases[d.EnvironmentID] = []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x", Revision: 3}}
			},
			want: []string{"prepared namespace website-x", "root web running", "started render pod"}},
		{name: "a root whose render the environment holds", root: web(), wantArgs: releaseArgs(delivery(), "--adopt"), wantCheckout: true,
			world: func(w *world, d deliverer.Delivery) {
				o := object("site")
				o.Root = deliverer.EveryRoot
				w.objects[d.EnvironmentID] = []deliverer.Object{o}
			},
			want: []string{"prepared namespace website-x", "root web running", "started render pod"}},
		{name: "a release earlier roots reached until the route stopped serving them a minute ago", root: web(),
			wantArgs: releaseArgs(delivery(), "--earlier-stopped-by", "2026-11-02T08:59:15Z"), wantCheckout: true,
			world: func(w *world, _ deliverer.Delivery) { w.routesClosedAt = now.Add(-time.Minute) },
			want:  []string{"prepared namespace website-x", "root web running", "started render pod"}},
		{name: "a dry delivery", root: web(), dry: true, wantArgs: releaseArgs(delivery(), "--dry-run"), wantCheckout: true,
			want: []string{"root web running", "started render pod"}},
		{name: "a release the commit dropped", root: dropped, wantArgs: []string{"release", "--uninstall", "--root", "web (dropped)", "--release", "web",
			"--release-namespace", "website-x", "--timeout", "5m0s"}, want: []string{"root web (dropped) running", "started render pod"}},
		{name: "an installation without a route", root: web(), noRoute: true,
			want: []string{"root web failed: " + noRouteWhy, "failed: root web: " + noRouteWhy}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d, s := newWorld(), delivery(), settings
			d.Number, d.DryRun = 7, tt.dry
			d.SHA = delivery().SHA
			if !tt.noRoute {
				s.ClusterRouteURL, s.ClusterRouteCutTimeout = routeURL, 10*time.Second
			}
			if tt.world != nil {
				tt.world(w, d)
			}
			hold(w, d, tt.root)
			if err := service(w, s, false).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := trimmed(w.events); !slices.Equal(got[1:len(got)-1], tt.want) {
				t.Errorf("events = %q, want %q between holding and letting go", got, tt.want)
			}
			if tt.wantArgs == nil {
				return
			}
			checkReleasePod(t, w, d, tt.root, tt.wantArgs, tt.wantCheckout)
		})
	}
}

// checkReleasePod checks that the one pod w started runs wantArgs for root of delivery d, checking the commit out when
// wantCheckout, with the route and where to report, and a token of its own that outlives Helm's timeout.
func checkReleasePod(t *testing.T, w *world, d deliverer.Delivery, root deliverer.Root, wantArgs []string, wantCheckout bool) {
	t.Helper()
	if len(w.started) != 1 {
		t.Fatalf("started %d pods, want one; events %q", len(w.started), w.events)
	}
	r := w.started[0]
	if !slices.Equal(r.Args, wantArgs) || r.ID != root.ID || r.Checkout != wantCheckout || r.Terraform != nil {
		t.Errorf("pod %s = args %q, checkout %t, want the root's, %s, with %q, checkout %t", r.ID, r.Args, r.Checkout, root.ID, wantArgs, wantCheckout)
	}
	for k, v := range map[string]string{"COBRANCH_CLUSTER_URL": routeURL, "COBRANCH_RELEASE_REPORT_URL": "http://rest/v1/orgs/acme/repos/site/deliveries/7/releases",
		"COBRANCH_UPLOAD_URL": ""} {
		if r.Env[k] != v {
			t.Errorf("%s = %q, want %q", k, r.Env[k], v)
		}
	}
	if r.Timeout != 15*time.Minute || !w.tokens[d.ID].Equal(now.Add(30*time.Minute)) {
		t.Errorf("pod's timeout %s, token expires %s, want 15m, Helm's 5m after the root's 10m, and %s", r.Timeout, w.tokens[d.ID], now.Add(30*time.Minute))
	}
}

// TestSettleReleases records a Helm root's release as its pod reported it, with its status, chart and notes, once the
// pod succeeded: the objects its first install took from the environment are the release's, what the root's render
// held that the release doesn't is pruned; a dry delivery's root only succeeds; an uninstall forgets the release; a pod
// that didn't report fails its root.
func TestSettleReleases(t *testing.T) {
	report := &deliverer.ReleaseReport{Revision: 2, Status: "deployed", Chart: "web", ChartVersion: "0.1.0", Notes: "Visit web.\n", ChartDigest: "c1",
		ValuesDigest: "v1", Objects: []deliverer.Object{object("site")}}
	dropped := web()
	dropped.Name, dropped.Dropped = "web (dropped)", true
	tests := []settleCase{
		{name: "a first install takes the render's objects and prunes the rest", root: web(), report: report,
			world: func(w *world, d deliverer.Delivery) {
				site, old := object("site"), object("old")
				site.Root, old.Root = "web", "web"
				w.objects[d.EnvironmentID] = []deliverer.Object{site, old}
			},
			want: []string{"kept checkout log", "kept render log", `disowned ["ConfigMap/site:unknown@web"] in website-x`, "pruned 1 against 1",
				`recorded release web in namespace website-x at revision 2 (deployed, chart web 0.1.0, notes "Visit web.\n") of c1 and v1, holding ["ConfigMap/site:unknown@web"], letting go of ["ConfigMap/old:unknown@web"]`,
				"removed render pod"}},
		{name: "an upgrade of a recorded release changes no object's owner", root: web(), report: report,
			world: func(w *world, d deliverer.Delivery) {
				w.releases[d.EnvironmentID] = []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x", Revision: 1}}
			},
			want: []string{"kept checkout log", "kept render log",
				`recorded release web in namespace website-x at revision 2 (deployed, chart web 0.1.0, notes "Visit web.\n") of c1 and v1, holding ["ConfigMap/site:unknown@web"], letting go of []`,
				"removed render pod"}},
		{name: "a release of a new name leaves the old one's objects to its dropped root", root: web(), report: report,
			world: func(w *world, d deliverer.Delivery) {
				w.releases[d.EnvironmentID] = []deliverer.Release{{Root: "web", Name: "site", Namespace: "website-x", Revision: 4}}
				old := object("old")
				old.Root = "web"
				w.objects[d.EnvironmentID] = []deliverer.Object{old}
			},
			want: []string{"kept checkout log", "kept render log", `disowned ["ConfigMap/site:unknown@web"] in website-x`, "pruned 0 against 1",
				`recorded release web in namespace website-x at revision 2 (deployed, chart web 0.1.0, notes "Visit web.\n") of c1 and v1, holding ["ConfigMap/site:unknown@web"], letting go of []`,
				"removed render pod"}},
		{name: "a release whose cluster can't be reached fails its root", root: web(), report: report, noCluster: true,
			want: []string{"kept checkout log", "kept render log", "root web failed: this installation requires a clusterSecretID on every target",
				"removed render pod"}},
		{name: "a dry delivery's root records nothing", root: web(), report: report, dry: true,
			want: []string{"kept checkout log", "kept render log", "root web succeeded: ", "removed render pod"}},
		{name: "an uninstall forgets the release", root: dropped, report: &deliverer.ReleaseReport{Status: "uninstalled", Objects: []deliverer.Object{object("site")}},
			want: []string{"kept checkout log", "kept render log", `forgot release web in namespace website-x, letting go of ["ConfigMap/site:unknown"]`,
				"removed render pod"}},
		{name: "a pod that didn't report fails its root", root: web(),
			want: []string{"kept checkout log", "kept render log", "root web failed: its pod ended without reporting its release", "removed render pod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.check(t) })
	}
}

// settleCase is a Helm root whose pod succeeded with report, in a delivery, dry or not, to a world, and the events
// following it should start with.
type settleCase struct {
	name   string
	root   deliverer.Root
	report *deliverer.ReleaseReport
	dry    bool
	// noCluster is whether the installation's own cluster refuses the delivery's repository.
	noCluster bool
	world     func(w *world, d deliverer.Delivery)
	want      []string
}

// check follows the delivery and checks its events.
func (tt settleCase) check(t *testing.T) {
	t.Helper()
	w, d, s := newWorld(), delivery(), settings
	s.ClusterRouteURL, d.DryRun = routeURL, tt.dry
	root := tt.root
	root.State, root.StartedAt, root.Report = deliverer.RootRunning, now, tt.report
	w.pods[d.OrgID] = map[uuid.UUID]runner.Pod{root.ID: done}
	if tt.world != nil {
		tt.world(w, d)
	}
	hold(w, d, root)
	if err := service(w, s, tt.noCluster).Follow(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := trimmed(w.events)
	if got = got[1:]; len(got) < len(tt.want) || !slices.Equal(got[:len(tt.want)], tt.want) {
		t.Errorf("events = %q, want them to start with %q", got, tt.want)
	}
}

// TestObserveReleases compares an environment's Helm releases with the cluster as it compares its render, and queues
// a delivery of its revision, rather than a resync, when one differs.
func TestObserveReleases(t *testing.T) {
	w := newWorld()
	env := deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), Namespace: "website-x"}
	w.observations = []deliverer.Observation{{Environment: env, Revision: "abc", Manifests: []byte("kind: ConfigMap"),
		Releases: []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x", Revision: 2}}}}
	w.releaseDifferences = map[string][]string{"web": {"its revision is 3, not 2, which the last delivery made"}}
	if err := service(w, settings, false).Schedule(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"scheduled every 10m0s", `compared website-x with "kind: ConfigMap"`, "compared release web in namespace website-x",
		"website-x at abc drifted: drift: release web: its revision is 3, not 2, which the last delivery made (a release drifted)"}
	if !slices.Equal(w.events, want) {
		t.Errorf("events = %q, want %q", w.events, want)
	}
}

// TestObserveChartRanges compares each release whose root names a range of chart versions with the newest version the
// range admits now, and queues a delivery of the environment's revision when they differ, either way: the range wins.
// A chart that can't be read is no difference, and an exact version, or a chart of the commit, isn't read at all.
func TestObserveChartRanges(t *testing.T) {
	const shop = "oci://registry.example.com/charts/shop"
	compared := []string{"scheduled every 10m0s", `compared website-x with "kind: ConfigMap"`, "compared release web in namespace website-x"}
	read := "read the versions of " + shop + " in range ^1.2"
	tests := []struct {
		name     string
		source   deliverer.ChartSource
		newest   string
		chartErr error
		want     []string
	}{
		{name: "a newer version in its range", source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}, newest: "1.3.0",
			want: append(slices.Clone(compared), read,
				"website-x at abc drifted: drift: release web: chart shop 1.3.0 is the newest in its range, the release has 1.2.0 (a release drifted)")},
		{name: "an older version, once the newest is gone", source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}, newest: "1.1.0",
			want: append(slices.Clone(compared), read,
				"website-x at abc drifted: drift: release web: chart shop 1.1.0 is the newest in its range, the release has 1.2.0 (a release drifted)")},
		{name: "the release's own version", source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}, newest: "1.2.0",
			want: append(slices.Clone(compared), read)},
		{name: "a source that fails", source: deliverer.ChartSource{Chart: shop, Version: "^1.2"}, chartErr: errors.New("registry.example.com answered 503"),
			want: append(slices.Clone(compared), read)},
		{name: "an exact version", source: deliverer.ChartSource{Chart: shop, Version: "1.2.0"}, newest: "1.3.0", want: compared},
		{name: "a chart of the commit", newest: "1.3.0", want: compared},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			env := deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), Namespace: "website-x"}
			w.observations = []deliverer.Observation{{Environment: env, Revision: "abc", Manifests: []byte("kind: ConfigMap"),
				Releases: []deliverer.Release{{Root: "web", Name: "web", Namespace: "website-x", Revision: 2, Chart: "shop", ChartVersion: "1.2.0",
					Source: tt.source}}}}
			w.newestCharts, w.chartsErr = map[string]string{shop: tt.newest}, tt.chartErr
			if err := service(w, settings, false).Schedule(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(w.events, tt.want) {
				t.Errorf("events = %q, want %q", w.events, tt.want)
			}
		})
	}
}

// TestDryRunReleases has a dry delivery's outcome say what its Helm roots' dry runs would change.
func TestDryRunReleases(t *testing.T) {
	w, d := newWorld(), delivery()
	w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
		Kind: code.DeliverCommit, Target: "preview", SHA: d.SHA, Namespace: "website-x", Rendered: true, DryRun: true,
		ReleaseChanges: []string{"release web: would be upgraded from revision 2, as its values changed"}}
	w.working = []deliverer.Working{{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: 7, Kind: code.DeliverCommit,
		State: code.DeliveryRendering, Rendered: true, StartedAt: now}}
	if err := service(w, settings, false).Follow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.recorded) != 1 || w.recorded[0].Reason != "dry run: release web: would be upgraded from revision 2, as its values changed" {
		t.Errorf("recorded %+v, want the dry run's outcome to name the release's change; events %q", w.recorded, w.events)
	}
}

// TestUninstallReleases ends a teardown's Helm root as the pod that uninstalls its release stands: one that succeeded
// keeps the pod's logs before it forgets the release, as a delivery's page reads an ended root's logs from the
// archive; one that failed fails the root and the teardown; one that runs is looked at again.
func TestUninstallReleases(t *testing.T) {
	tests := []struct {
		name string
		pod  runner.Pod
		want []string
	}{
		{name: "an uninstall that succeeded", pod: runner.Pod{Outcome: runner.Succeeded},
			want: []string{"released namespace website-x: true", "kept checkout log", "kept render log",
				"forgot release web in namespace website-x, letting go of []", "removed render pod", `teardown succeeded "", holding []`}},
		{name: "an uninstall that failed", pod: runner.Pod{Outcome: runner.Failed, Reason: "container release exited 1"},
			want: []string{"kept checkout log", "kept render log", "root web failed: rendering failed: container release exited 1", "removed render pod",
				`teardown failed "root web: rendering failed: container release exited 1", holding []`}},
		{name: "an uninstall that runs", want: []string{"looking again at 09:00:15"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := teardownWorld(nil, 0)
			for id, teardown := range w.teardowns {
				root := web()
				root.State, root.StartedAt = deliverer.RootRunning, now
				teardown.Inventory, teardown.Roots = nil, []deliverer.Root{root}
				w.pods[teardown.OrgID] = map[uuid.UUID]runner.Pod{root.ID: tt.pod}
				w.teardowns[id] = teardown
			}
			if _, err := service(w, settings, false).Dispatch(context.Background()); err != nil {
				t.Fatalf("Dispatch() = %v", err)
			}
			want := slices.Concat([]string{"claimed #7 until 09:02:00", "deleting", "holding teardown #7 until 09:02:00"}, tt.want)
			if got := trimmed(w.events); !slices.Equal(got, want) {
				t.Errorf("events = %q, want %q", got, want)
			}
		})
	}
}
