package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// helmFile delivers main to production in namespace shop: manifests app, and chart web as release site after them.
const helmFile = `delivery:
  roots:
    manifests:
      app:
        path: deploy
    helm:
      web:
        path: chart
        release: site
        timeout: 2m
        dependsOn: [app]
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
`

// renamedFile is helmFile with chart web's release renamed to shop.
const renamedFile = `delivery:
  roots:
    manifests:
      app:
        path: deploy
    helm:
      web:
        path: chart
        release: shop
        timeout: 2m
        dependsOn: [app]
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
`

// manifestsFile is helmFile without its chart.
const manifestsFile = `delivery:
  roots:
    manifests:
      app:
        path: deploy
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
`

// legacyHelmFile delivers main to production in namespace shop from a file that declares targets: two charts, the
// second its own release in namespace shop, around manifests.
const legacyHelmFile = `delivery:
  targets:
    production:
      branches: [main]
      namespace: shop
  roots:
    - path: chart
      helm:
    - path: deploy
    - path: other
      helm: {release: extra}
`

// rangeFile delivers main to production in namespace shop: chart shop of a registry, at the newest version a range
// of prereleases admits, as release site.
const rangeFile = `delivery:
  roots:
    helm:
      web:
        chart: oci://registry.example.com/charts/shop
        version: ">=0.0.0-0 <0.0.0"
        release: site
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
`

// siteNotes is what Helm rendered from chart web's NOTES.txt for release site.
const siteNotes = "Visit http://site.shop\n"

// siteRelease is release site in namespace shop as a delivery of helmFile installed it, at revision.
func siteRelease(revision int) deliverer.Release {
	return deliverer.Release{Root: "web", Name: "site", Namespace: "shop", Revision: revision, ChartDigest: "chart-1", ValuesDigest: "values-1",
		Timeout: 2 * time.Minute}
}

// TestDeliveryStoreRunsReleases plans a Helm root as its release, keeps what its pod reports while it runs, records
// the release the environment then holds, and plans the uninstall of a release the next commit drops, after the
// roots it keeps.
func TestDeliveryStoreRunsReleases(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	installed := f.installRelease(t)
	f.dropRelease(t, installed, manifestsFile, []string{"app", "web after app"}, "web")
}

// TestDeliveryStoreForgetsRenamedRelease plans the uninstall of a root's release whose name the next commit changes
// under a name of its own, after every other root, and forgets the objects the root held under its name.
func TestDeliveryStoreForgetsRenamedRelease(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	installed := f.installRelease(t)
	f.dropRelease(t, installed, renamedFile, []string{"app", "web after app", "web (dropped) after app, web"}, "web (dropped)")
}

// installRelease pushes helmFile and takes its delivery through installing chart web as release site, which it
// answers, recorded with its object, ConfigMap site, under root web.
func (f *deliveryFixture) installRelease(t *testing.T) deliverer.Release {
	t.Helper()
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", helmFile))
	d := f.claim(t)
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, []string{"app", "web after app"}) {
		t.Fatalf("Claim() planned roots %v, want app, then web", planned)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	web := f.hold(t, d.ID)["web"]
	if !web.Helm || web.Dropped || web.Release != (deliverer.Release{Root: "web", Name: "site", Namespace: "shop", Timeout: 2 * time.Minute}) || web.Report != nil {
		t.Fatalf("held root web = %+v, want Helm root web, release site in shop, unreported", web)
	}
	f.reportRelease(t, d)
	read, err := f.c.DeliveryRoots(ctx, f.website.ID, d.Number)
	if err != nil || len(read) != 2 || read[0].Release != nil || read[1].Name != "web" || read[1].Kind != code.RootHelm {
		t.Fatalf("DeliveryRoots() = %+v, %v, want root web read as a Helm root", read, err)
	}
	if r := read[1].Release; r == nil || r.Name != "site" || r.Namespace != "shop" || r.Uninstalled || r.Revision != 1 || r.Status != "deployed" ||
		r.Chart != "web" || r.ChartVersion != "0.1.0" || r.Notes != siteNotes {
		t.Errorf("root web's release = %+v, want release site as its pod reported it", r)
	}
	installed := siteRelease(1)
	installed.Status, installed.Chart, installed.ChartVersion, installed.Notes = "deployed", "web", "0.1.0", siteNotes
	f.recordInstalled(t, d, web.ID, installed)
	if releases, err := f.d.Releases(ctx, d.EnvironmentID); err != nil || !slices.Equal(releases, []deliverer.Release{installed}) {
		t.Fatalf("Releases() = %+v, %v, want release site at revision 1", releases, err)
	}
	want := []code.EnvironmentRelease{{Name: "site", Namespace: "shop", Root: "web", Revision: 1, Status: "deployed", Chart: "web", ChartVersion: "0.1.0",
		Notes: siteNotes, DeliveryNumber: d.Number}}
	if releases, err := f.c.EnvironmentReleases(ctx, f.website.ID, d.EnvironmentID); err != nil || !slices.Equal(releases, want) {
		t.Errorf("EnvironmentReleases() = %+v, %v, want %+v", releases, err, want)
	}
	if _, err := f.c.EnvironmentReleases(ctx, f.website.ID, uuid.New()); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("EnvironmentReleases() of no environment = %v, want %v", err, repos.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM environment_objects WHERE environment_id = $1 AND name = 'site'", d.EnvironmentID); n != 1 {
		t.Errorf("the environment holds %d of the release's objects, want 1", n)
	}
	if state := f.rootState(t, web.ID); state != string(deliverer.RootSucceeded) {
		t.Errorf("root web is %s once its release is recorded, want succeeded", state)
	}
	if finished, err := f.d.Finish(ctx, d.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	return installed
}

// recordInstalled records release installed of delivery d's root rootID with the object it created, ConfigMap site,
// and the one it pruned, ConfigMap rendered, and checks that the root keeps both with their actions.
func (f *deliveryFixture) recordInstalled(t *testing.T, d deliverer.Delivery, rootID uuid.UUID, installed deliverer.Release) {
	t.Helper()
	ctx := context.Background()
	held := inventory(code.Healthy, "site")
	held[0].Root = "web"
	held[0].Action = code.ActionCreated
	left := inventory(code.Healthy, "rendered")
	pruned := slices.Clone(left)
	pruned[0].Action = code.ActionPruned
	if err := f.d.RecordRelease(ctx, rootID, deliveredEnvironment(d), installed, held, left, pruned); err != nil {
		t.Fatalf("RecordRelease() = %v", err)
	}
	touched := []code.DeliveryObject{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "site", Action: code.ActionCreated},
		{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "rendered", Action: code.ActionPruned}}
	if read, err := f.c.DeliveryRoots(ctx, f.website.ID, d.Number); err != nil || len(read) != 2 || !slices.Equal(read[1].Objects, touched) {
		t.Errorf("DeliveryRoots() = %+v, %v, want root web to keep %+v", read, err, touched)
	}
}

// reportRelease has rendering delivery d's pod of Helm root web report its release twice, the second report kept
// over the first, and checks that a report of a root d doesn't run is refused.
func (f *deliveryFixture) reportRelease(t *testing.T, d deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	first := code.ReleaseReport{Root: "web", Revision: 1, Status: "deployed", ChartDigest: "chart-1", ValuesDigest: "values-0"}
	second := code.ReleaseReport{Root: "web", Revision: 1, Status: "deployed", Chart: "web", ChartVersion: "0.1.0", Notes: siteNotes,
		ChartDigest: "chart-1", ValuesDigest: "values-1", Objects: []code.ReleaseObject{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "site"}}}
	if err := errors.Join(f.c.ReportRelease(ctx, d.ID, first), f.c.ReportRelease(ctx, d.ID, second)); err != nil {
		t.Fatalf("ReportRelease() = %v", err)
	}
	for name, report := range map[string]code.ReleaseReport{"of manifests": {Root: "app", Revision: 1}, "of no root": {Root: "api", Revision: 1}} {
		if err := f.c.ReportRelease(ctx, d.ID, report); !errors.Is(err, code.ErrNotRunningRelease) {
			t.Errorf("ReportRelease() %s = %v, want %v", name, err, code.ErrNotRunningRelease)
		}
	}
	got := f.hold(t, d.ID)["web"].Report
	want := &deliverer.ReleaseReport{Revision: 1, Status: "deployed", Chart: "web", ChartVersion: "0.1.0", Notes: siteNotes, ChartDigest: "chart-1",
		ValuesDigest: "values-1", Objects: []deliverer.Object{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "site"}}}
	if got == nil || got.Revision != want.Revision || got.Status != want.Status || got.Chart != want.Chart || got.ChartVersion != want.ChartVersion ||
		got.Notes != want.Notes || got.ValuesDigest != want.ValuesDigest || !slices.Equal(got.Objects, want.Objects) {
		t.Errorf("root web's report = %+v, want the second, %+v", got, want)
	}
}

// dropRelease pushes file, which drops release site, and takes the delivery of it, which plans the roots planned,
// root dropped the uninstall of installed, through it: the environment then holds neither the release nor its
// objects, but one another root's release took, the root keeps the one the uninstall deleted, and a report of the
// ended root is refused.
func (f *deliveryFixture) dropRelease(t *testing.T, installed deliverer.Release, file string, planned []string, dropped string) {
	t.Helper()
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Max", "max@example.com"), shaA)), tip(t, "main", "blob-2", file))
	d := f.claim(t)
	if got := f.plannedRoots(t, d.ID); !slices.Equal(got, planned) {
		t.Fatalf("Claim() planned roots %v, want %v", got, planned)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	web := f.hold(t, d.ID)[dropped]
	if !web.Helm || !web.Dropped || web.Release.Name != "site" || web.Release.Namespace != "shop" || web.Release.Timeout != installed.Timeout {
		t.Fatalf("held root %s = %+v, want the uninstall of release site in shop", dropped, web)
	}
	roots, err := f.c.DeliveryRoots(ctx, f.website.ID, d.Number)
	if err != nil || len(roots) != len(planned) {
		t.Fatalf("DeliveryRoots() = %+v, %v, want %d roots", roots, err, len(planned))
	}
	if r := roots[len(roots)-1]; r.Name != dropped || r.Release == nil || r.Release.Name != "site" || r.Release.Namespace != "shop" ||
		!r.Release.Uninstalled || r.Release.Revision != 0 || r.Release.Status != "" || r.Release.Chart != "" {
		t.Errorf("root %s = %+v, want the uninstall of release site in shop, unreported", r.Name, r.Release)
	}
	exec(ctx, t, f.pool, `INSERT INTO environment_objects (environment_id, position, api_group, version, kind, namespace, name, uid, root)
		VALUES ($1, 99, '', 'v1', 'ConfigMap', 'shop', 'taken', 'uid-taken', 'api')`, d.EnvironmentID)
	left := inventory(code.Healthy, "site", "taken")
	left[0].Action = code.ActionPruned
	if err := f.d.ForgetRelease(ctx, web.ID, deliveredEnvironment(d), web.Release, left); err != nil {
		t.Fatalf("ForgetRelease() = %v", err)
	}
	deleted := []code.DeliveryObject{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "site", Action: code.ActionPruned}}
	if roots, err := f.c.DeliveryRoots(ctx, f.website.ID, d.Number); err != nil || !slices.Equal(roots[len(roots)-1].Objects, deleted) {
		t.Errorf("DeliveryRoots() = %+v, %v, want root %s to keep %+v", roots, err, dropped, deleted)
	}
	if releases, err := f.d.Releases(ctx, d.EnvironmentID); err != nil || len(releases) != 0 {
		t.Errorf("Releases() = %+v, %v, want none", releases, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM environment_objects WHERE environment_id = $1 AND name = 'site'", d.EnvironmentID); n != 0 {
		t.Errorf("the environment holds %d of the uninstalled release's objects, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM environment_objects WHERE environment_id = $1 AND name = 'taken' AND root = 'api'", d.EnvironmentID); n != 1 {
		t.Errorf("the environment holds %d of the objects root api's release took from it, want 1", n)
	}
	if err := f.c.ReportRelease(ctx, d.ID, code.ReleaseReport{Root: dropped, Status: "uninstalled"}); !errors.Is(err, code.ErrNotRunningRelease) {
		t.Errorf("ReportRelease() of an ended root = %v, want %v", err, code.ErrNotRunningRelease)
	}
}

// deliveredEnvironment is the environment delivery d delivers to.
func deliveredEnvironment(d deliverer.Delivery) deliverer.Environment {
	return deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID, TargetID: d.TargetID, Target: d.Target, Namespace: d.Namespace}
}

// rootState reads the state a delivery root is in.
func (f *deliveryFixture) rootState(t *testing.T, rootID uuid.UUID) string {
	t.Helper()
	var state string
	if err := f.pool.QueryRow(context.Background(), "SELECT state FROM delivery_roots WHERE id = $1", rootID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

// TestDeliveryStorePlansLegacyReleases plans each chart of a file that declares targets as a release of its own,
// named by its place in the file, and the rest rendered together after them, and a dropped release's uninstall under
// a name no planned root has.
func TestDeliveryStorePlansLegacyReleases(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", legacyHelmFile))
	var environmentID, orgID uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT id, org_id FROM environments WHERE repo_id = $1", f.website.ID).Scan(&environmentID, &orgID); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, `INSERT INTO environment_releases (environment_id, org_id, namespace, name, root, revision, chart_digest, values_digest,
		timeout_seconds) VALUES ($1, $2, 'shop', 'gone', '1', 4, 'c', 'v', 60)`, environmentID, orgID)
	d := f.claim(t)
	want := []string{"1", "3 after 1", "* after 1, 3", "1 (dropped) after 1, 3, *"}
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, want) {
		t.Fatalf("Claim() planned roots %v, want %v", planned, want)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	roots := f.hold(t, d.ID)
	for name, release := range map[string]deliverer.Release{
		"1":           {Root: "1", Name: "chart", Namespace: "shop", Timeout: code.DefaultHelmTimeout},
		"3":           {Root: "3", Name: "extra", Namespace: "shop", Timeout: code.DefaultHelmTimeout},
		"1 (dropped)": {Root: "1 (dropped)", Name: "gone", Namespace: "shop", Timeout: time.Minute},
	} {
		if r := roots[name]; !r.Helm || r.Release != release || r.Dropped != (name == "1 (dropped)") {
			t.Errorf("held root %s = %+v, want release %+v", name, r, release)
		}
	}
	if r := roots[deliverer.EveryRoot]; r.Helm || r.Terraform {
		t.Errorf("held root * = %+v, want the manifests rendered together", r)
	}
}

// TestDeliveryStoreObservesReleases has an observation of production carry the releases it holds, and a drift of one
// of them queue a delivery of production's commit, whose Helm roots put their releases back, rather than a resync.
func TestDeliveryStoreObservesReleases(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	production, _ := f.pushTwoDeliveries(t)
	f.deliverOnce(t, code.DeliverySucceeded)
	exec(ctx, t, f.pool, `INSERT INTO environment_releases (environment_id, org_id, namespace, name, root, revision, chart_digest, values_digest,
		timeout_seconds) SELECT id, org_id, 'shop', 'site', 'web', 1, 'chart-1', 'values-1', 120 FROM environments WHERE id = $1`, production.ID)
	_, observations := f.schedule(t, time.Nanosecond)
	if len(observations) != 1 || !slices.Equal(observations[0].Releases, []deliverer.Release{siteRelease(1)}) {
		t.Fatalf("Schedule() = %+v, want production's observation with release site", observations)
	}
	const differences = "drift: release site in namespace shop is at revision 2, not 1"
	if drifted, err := f.d.Drifted(ctx, observations[0], differences, true); !drifted || err != nil {
		t.Fatalf("Drifted() = %t, %v", drifted, err)
	}
	want := []string{"#1 production main@a succeeded", "#2 previews feature/login@b waiting: waits for a member to start it",
		"#3 production main@a queued: " + differences}
	if got := f.history(t, f.website.ID); !slices.Equal(got, want) {
		t.Errorf("deliveries = %q, want %q", got, want)
	}
}

// TestDeliveryStoreKeepsChartSources keeps the chart a Helm root names, its range as the file writes it, with the
// root as its claim plans it, then with the release the root's delivery records, which the environment's releases
// carry, as an observation of it does, for the look at which version the range admits now.
func TestDeliveryStoreKeepsChartSources(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", rangeFile))
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	want := deliverer.ChartSource{Chart: "oci://registry.example.com/charts/shop", Version: ">=0.0.0-0 <0.0.0"}
	web := f.hold(t, d.ID)["web"]
	if web.Release.Source != want {
		t.Fatalf("held root web's chart = %+v, want %+v", web.Release.Source, want)
	}
	installed := web.Release
	installed.Revision, installed.Status, installed.Chart, installed.ChartVersion = 1, "deployed", "shop", "0.0.0-main.1860.gee5666a"
	installed.ChartDigest, installed.ValuesDigest = "chart-1", "values-1"
	if err := f.d.RecordRelease(ctx, web.ID, deliveredEnvironment(d), installed, nil, nil, nil); err != nil {
		t.Fatalf("RecordRelease() = %v", err)
	}
	if releases, err := f.d.Releases(ctx, d.EnvironmentID); err != nil || !slices.Equal(releases, []deliverer.Release{installed}) {
		t.Errorf("Releases() = %+v, %v, want release site with its chart's range", releases, err)
	}
}

// TestDeliveryStoreListsRangeReleases has the look at version ranges read production while it is in sync, with only
// its releases of a registry's chart whose root names a range, and not while it is paused, out of sync, waiting for a
// try, being deleted or delivered.
func TestDeliveryStoreListsRangeReleases(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	production, _ := f.pushTwoDeliveries(t)
	f.deliverOnce(t, code.DeliverySucceeded)
	for name, source := range map[string][3]string{
		"registry-range":   {"oci://registry.example.com/charts/shop", "", ">=0.0.0-0 <0.0.0"},
		"registry-exact":   {"oci://registry.example.com/charts/shop", "", "1.2.0"},
		"repository-range": {"shop", "https://charts.example.com", "^1.2"},
		"commit":           {"", "", ""},
	} {
		exec(ctx, t, f.pool, `INSERT INTO environment_releases (environment_id, org_id, namespace, name, root, revision, chart_digest, values_digest,
			timeout_seconds, chart, chart_version, source_chart, source_repository, source_version)
			SELECT id, org_id, 'shop', $2, $2, 1, 'chart-1', 'values-1', 120, 'shop', '0.0.0-main.1.gaaaaaaa', $3, $4, $5 FROM environments WHERE id = $1`,
			production.ID, name, source[0], source[1], source[2])
	}
	observations, err := f.d.RangeObservations(ctx)
	if err != nil || len(observations) != 1 {
		t.Fatalf("RangeObservations() = %+v, %v, want production's", observations, err)
	}
	o := observations[0]
	wantRelease := deliverer.Release{Root: "registry-range", Name: "registry-range", Namespace: "shop", Revision: 1, Chart: "shop",
		ChartVersion: "0.0.0-main.1.gaaaaaaa", ChartDigest: "chart-1", ValuesDigest: "values-1", Timeout: 2 * time.Minute,
		Source: deliverer.ChartSource{Chart: "oci://registry.example.com/charts/shop", Version: ">=0.0.0-0 <0.0.0"}}
	if o.Environment.ID != production.ID || o.Environment.RepoID != f.website.ID || o.Revision != shaA || o.Manifests != nil ||
		!slices.Equal(o.Releases, []deliverer.Release{wantRelease}) {
		t.Fatalf("RangeObservations() = %+v, want production at %s with release registry-range alone", o, shaA)
	}
	for _, tt := range []struct{ name, change, undo string }{
		{name: "paused", change: "UPDATE environments SET paused = true WHERE id = $1", undo: "UPDATE environments SET paused = false WHERE id = $1"},
		{name: "out of sync", change: "UPDATE environments SET sync_status = 'out_of_sync' WHERE id = $1",
			undo: "UPDATE environments SET sync_status = 'synced' WHERE id = $1"},
		{name: "waiting for a try", change: "UPDATE environments SET retry_at = now() WHERE id = $1", undo: "UPDATE environments SET retry_at = NULL WHERE id = $1"},
		{name: "its repository being deleted", change: "UPDATE repositories SET deleting_at = now() WHERE id = (SELECT repo_id FROM environments WHERE id = $1)",
			undo: "UPDATE repositories SET deleting_at = NULL WHERE id = (SELECT repo_id FROM environments WHERE id = $1)"},
	} {
		exec(ctx, t, f.pool, tt.change, production.ID)
		if observations, err := f.d.RangeObservations(ctx); err != nil || len(observations) != 0 {
			t.Errorf("RangeObservations() of production %s = %+v, %v, want none", tt.name, observations, err)
		}
		exec(ctx, t, f.pool, tt.undo, production.ID)
	}
	if drifted, err := f.d.Drifted(ctx, o, "drift: release registry-range: chart shop 0.0.0-main.2.gbbbbbbb is the newest in its range", true); !drifted || err != nil {
		t.Fatalf("Drifted() = %t, %v", drifted, err)
	}
	if observations, err := f.d.RangeObservations(ctx); err != nil || len(observations) != 0 {
		t.Errorf("RangeObservations() of production with a delivery queued = %+v, %v, want none", observations, err)
	}
}
