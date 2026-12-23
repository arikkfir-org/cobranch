package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	plans "cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// plannedRoots lists the roots a claim planned for a delivery, in order, each as its name, and "after" the roots it
// depends on when it names any.
func (f *deliveryFixture) plannedRoots(t *testing.T, deliveryID uuid.UUID) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT name || CASE WHEN depends_on = '{}' THEN '' ELSE ' after ' || array_to_string(depends_on, ', ') END
		FROM delivery_roots WHERE delivery_id = $1 ORDER BY position`, deliveryID)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return planned
}

// hold holds the rendering delivery's roots, which must be free, and answers them by name.
func (f *deliveryFixture) hold(t *testing.T, deliveryID uuid.UUID) map[string]deliverer.Root {
	t.Helper()
	until := time.Now().Add(time.Hour)
	held, ok, err := f.d.HoldRoots(context.Background(), deliveryID, until)
	if err != nil || !ok {
		t.Fatalf("HoldRoots() = %t, %v, want the delivery", ok, err)
	}
	if err := f.d.ReleaseRoots(context.Background(), deliveryID, until); err != nil {
		t.Fatalf("ReleaseRoots() = %v", err)
	}
	roots := map[string]deliverer.Root{}
	for _, r := range held.Roots {
		roots[r.Name] = r
	}
	return roots
}

// holdOnce holds rendering delivery d's roots of environmentsFile's production, which only one controller may at a
// time, keeps its lease, which another controller's can neither keep nor let go of, lets go of them and answers them.
func (f *deliveryFixture) holdOnce(t *testing.T, d deliverer.Delivery) deliverer.Held {
	t.Helper()
	ctx := context.Background()
	until := time.Now().Add(time.Hour)
	held, ok, err := f.d.HoldRoots(ctx, d.ID, until)
	if err != nil || !ok || held.Delivery.ID != d.ID || held.Delivery.Namespace != "shop" || len(held.Roots) != 2 ||
		held.Roots[0].State != deliverer.RootWaiting || held.Roots[1].Name != "app" || !slices.Equal(held.Roots[1].DependsOn, []string{"extra"}) {
		t.Fatalf("HoldRoots() = %+v, %t, %v, want the delivery and its two waiting roots", held, ok, err)
	}
	if _, ok, err := f.d.HoldRoots(ctx, d.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("HoldRoots() of a held delivery = %t, %v, want false", ok, err)
	}
	other := until.Add(-time.Minute)
	if kept, err := f.d.KeepLease(ctx, d.ID, other, until.Add(time.Hour)); kept || err != nil {
		t.Errorf("KeepLease() of another controller's lease = %t, %v, want false", kept, err)
	}
	if err := f.d.ReleaseRoots(ctx, d.ID, other); err != nil {
		t.Fatalf("ReleaseRoots() of another controller's lease = %v", err)
	}
	if _, ok, err := f.d.HoldRoots(ctx, d.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("HoldRoots() of a delivery another controller's lease let go of = %t, %v, want false: it still holds", ok, err)
	}
	kept := until.Add(time.Minute)
	if ok, err := f.d.KeepLease(ctx, d.ID, until, kept); !ok || err != nil {
		t.Fatalf("KeepLease() = %t, %v, want the lease kept", ok, err)
	}
	if err := f.d.ReleaseRoots(ctx, d.ID, kept); err != nil {
		t.Fatalf("ReleaseRoots() = %v", err)
	}
	return held
}

// runRoot takes the delivery's waiting root through its pod's render and its apply of objects named names, to
// succeeded.
func (f *deliveryFixture) runRoot(t *testing.T, d deliverer.Delivery, root deliverer.Root, manifests string, names ...string) {
	t.Helper()
	ctx := context.Background()
	if err := f.c.KeepRender(ctx, d.ID, root.Name, []byte(manifests)); err != nil {
		t.Fatalf("KeepRender() of waiting root %s = %v, want it kept: a fast pod uploads before it is marked running", root.Name, err)
	}
	if started, err := f.d.StartRoot(ctx, root.ID); !started || err != nil {
		t.Fatalf("StartRoot(%s) = %t, %v", root.Name, started, err)
	}
	if err := f.c.KeepRender(ctx, d.ID, root.Name, []byte("kind: Secret\n")); !errors.Is(err, code.ErrDeliveryNotRendering) {
		t.Errorf("KeepRender() of root %s again = %v, want %v", root.Name, err, code.ErrDeliveryNotRendering)
	}
	a, ok, err := f.d.TakeRootApply(ctx, root.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || string(a.Manifests) != manifests || a.DeliveryID != d.ID || a.Environment.ID != d.EnvironmentID || a.Environment.Namespace != "shop" {
		t.Fatalf("TakeRootApply(%s) = %+v, %t, %v, want its render and production", root.Name, a, ok, err)
	}
	if _, ok, err := f.d.TakeRootApply(ctx, root.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("TakeRootApply(%s) of an apply in hand = %t, %v, want false", root.Name, ok, err)
	}
	if err := f.d.RecordRoot(ctx, root.ID, a, inventory(code.Progressing, names...), deliverer.RootSucceeded, ""); err != nil {
		t.Fatalf("RecordRoot(%s) = %v", root.Name, err)
	}
}

// TestDeliveryStoreRunsRoots takes a delivery of two roots through each root's render and apply, which add to its
// environment's inventory, to its joined render and its apply, after which its roots forget their renders.
func TestDeliveryStoreRunsRoots(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d := f.claim(t)
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, []string{"extra", "app after extra"}) {
		t.Fatalf("Claim() planned roots %v, want every root, app after extra, which it depends on", planned)
	}
	if _, ok, err := f.d.HoldRoots(ctx, d.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("HoldRoots() of a queued delivery = %t, %v, want false", ok, err)
	}
	first, second := f.token(t, d.ID, time.Now().Add(time.Hour)), f.token(t, d.ID, time.Now().Add(time.Hour))
	f.checkToken(t, first, d)
	f.checkToken(t, second, d)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	if working, err := f.d.Working(ctx); err != nil || len(working) != 1 || !working[0].RootsPlanned {
		t.Fatalf("Working() = %+v, %v, want the delivery, its roots planned", working, err)
	}
	held := f.holdOnce(t, d)
	if err := f.c.KeepRender(ctx, d.ID, "other", []byte("kind: ConfigMap\n")); !errors.Is(err, code.ErrDeliveryNotRendering) {
		t.Errorf("KeepRender() of a root the delivery doesn't have = %v, want %v", err, code.ErrDeliveryNotRendering)
	}
	standing, err := f.d.Deliveries(ctx, []uuid.UUID{held.Roots[0].ID, d.ID})
	if err != nil || len(standing) != 2 {
		t.Errorf("Deliveries() = %+v, %v, want the delivery by its ID and by its root's", standing, err)
	}
	f.runRoot(t, d, held.Roots[0], "kind: Namespace\n---\n", "site")
	f.runRoot(t, d, held.Roots[1], "kind: ConfigMap\n", "settings")
	roots := f.hold(t, d.ID)
	if roots["extra"].State != deliverer.RootSucceeded || roots["app"].State != deliverer.RootSucceeded || !roots["app"].Rendered {
		t.Fatalf("roots after their applies = %+v, want both succeeded", roots)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM environment_objects WHERE environment_id = $1", d.EnvironmentID); n != 2 {
		t.Errorf("the environment holds %d objects, want what both roots applied", n)
	}
	f.checkRootsRead(t, d)
	f.joinRenders(t, d, "kind: Namespace\n---\nkind: ConfigMap\n")
}

// checkRootsRead holds what a member reads of delivery d's two roots, both applied, to each root's kind, state, times
// and what it depends on, in the order planned, and another repository to none of them.
func (f *deliveryFixture) checkRootsRead(t *testing.T, d deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	read, err := f.c.DeliveryRoots(ctx, f.website.ID, 1)
	if err != nil || len(read) != 2 {
		t.Fatalf("DeliveryRoots(#1) = %+v, %v, want its two roots", read, err)
	}
	for i, want := range []code.DeliveryRoot{{Name: "extra", DependsOn: []string{}}, {Name: "app", DependsOn: []string{"extra"}}} {
		got := read[i]
		if got.Name != want.Name || got.Kind != code.RootKubernetes || got.State != code.RootSucceeded || got.Reason != "" || got.OrgID != d.OrgID ||
			!slices.Equal(got.DependsOn, want.DependsOn) || got.StartedAt == nil || got.EndedAt == nil || got.ID == uuid.Nil {
			t.Errorf("DeliveryRoots(#1)[%d] = %+v, want Kubernetes root %s, succeeded, after %v", i, got, want.Name, want.DependsOn)
		}
	}
	for name, at := range map[string]struct {
		repoID uuid.UUID
		number int64
	}{"another repository's": {f.secret.ID, 1}, "a delivery that isn't": {f.website.ID, 9}} {
		if read, err := f.c.DeliveryRoots(ctx, at.repoID, at.number); err != nil || len(read) != 0 {
			t.Errorf("%s DeliveryRoots() = %+v, %v, want none", name, read, err)
		}
	}
}

// joinRenders joins the renders of rendering delivery d's two roots, which must read want, takes its apply, and
// checks that its roots forget their renders only once it no longer renders.
func (f *deliveryFixture) joinRenders(t *testing.T, d deliverer.Delivery, want string) {
	t.Helper()
	ctx := context.Background()
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	const rootRenders = "SELECT count(*) FROM delivery_roots WHERE delivery_id = $1 AND manifests IS NOT NULL"
	if _, err := f.d.DropRenders(ctx, 1); err != nil || count(t, f.pool, rootRenders, d.ID) != 2 {
		t.Fatalf("DropRenders() = %v, want the roots of a delivery that renders to keep their renders", err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || string(a.Manifests) != want || len(a.Inventory) != 2 {
		t.Fatalf("TakeApply() = %+v, %t, %v, want the roots' renders, in order, and what they applied", a, ok, err)
	}
	if _, err := f.d.DropRenders(ctx, 1); err != nil || count(t, f.pool, rootRenders, d.ID) != 0 {
		t.Errorf("DropRenders() = %v, want the roots of a delivery that applies to forget their renders, which its own holds", err)
	}
	if got := f.rendered(t, f.website.ID); !slices.Equal(got, []int64{d.Number}) {
		t.Errorf("renders kept = %v, want the delivery's own", got)
	}
}

// TestDeliveryStoreEndsRoots ends a root once, whatever ends it later, plans a look's Terraform roots, and refuses to
// join renders larger together than a render may be.
func TestDeliveryStoreEndsRoots(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	roots := f.hold(t, d.ID)
	if err := f.d.EndRoot(ctx, roots["extra"].ID, deliverer.RootFailed, "its pod failed"); err != nil {
		t.Fatalf("EndRoot() = %v", err)
	}
	if err := f.d.EndRoot(ctx, roots["extra"].ID, deliverer.RootSucceeded, ""); err != nil {
		t.Fatalf("EndRoot() again = %v", err)
	}
	if err := f.d.EndRoot(ctx, roots["app"].ID, deliverer.RootSkipped, ""); err != nil {
		t.Fatalf("EndRoot() of a waiting root = %v", err)
	}
	if err := f.c.KeepRender(ctx, d.ID, "app", []byte("kind: ConfigMap\n")); !errors.Is(err, code.ErrDeliveryNotRendering) {
		t.Errorf("KeepRender() of a skipped root = %v, want %v", err, code.ErrDeliveryNotRendering)
	}
	roots = f.hold(t, d.ID)
	if extra, app := roots["extra"], roots["app"]; extra.State != deliverer.RootFailed || extra.Reason != "its pod failed" || app.State != deliverer.RootSkipped {
		t.Errorf("roots = %+v, want extra failed as it first ended and app skipped", roots)
	}
	exec(ctx, t, f.pool, "UPDATE delivery_roots SET manifests = convert_to(repeat('x', $1), 'UTF8') WHERE delivery_id = $2", code.MaxRender/2+1, d.ID)
	if why, err := f.d.JoinRenders(ctx, d.ID); err != nil || !strings.Contains(why, "larger than") {
		t.Errorf("JoinRenders() of renders too large together = %q, %v, want why", why, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM delivery_renders WHERE delivery_id = $1", d.ID); n != 0 {
		t.Errorf("the delivery keeps %d renders, want none", n)
	}
}

// applyRoots takes each root of rendering delivery delivered through its render and its apply of one object,
// named after the root, which it says the root applied.
func (f *deliveryFixture) applyRoots(t *testing.T, delivered deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	for name, root := range f.hold(t, delivered.ID) {
		if err := f.c.KeepRender(ctx, delivered.ID, name, []byte("kind: ConfigMap\n")); err != nil {
			t.Fatalf("KeepRender(%s) = %v", name, err)
		}
		if started, err := f.d.StartRoot(ctx, root.ID); !started || err != nil {
			t.Fatalf("StartRoot(%s) = %t, %v", name, started, err)
		}
		a, ok, err := f.d.TakeRootApply(ctx, root.ID, time.Now().Add(time.Hour))
		if err != nil || !ok {
			t.Fatalf("TakeRootApply(%s) = %t, %v", name, ok, err)
		}
		applied := inventory(code.Healthy, "of-"+name)
		applied[0].Root = name
		if err := f.d.RecordRoot(ctx, root.ID, a, applied, deliverer.RootSucceeded, ""); err != nil {
			t.Fatalf("RecordRoot(%s) = %v", name, err)
		}
	}
}

// checkRootsOf holds an inventory to the objects applyRoots applied for roots app and extra, each with its root.
func checkRootsOf(t *testing.T, objects []deliverer.Object) {
	t.Helper()
	holds := map[string]string{}
	for _, o := range objects {
		holds[o.Name] = o.Root
	}
	if len(holds) != 2 || holds["of-app"] != "app" || holds["of-extra"] != "extra" {
		t.Errorf("TakeTeardown() inventory = %+v, want each object with the root that applied it", objects)
	}
}

// TestDeliveryStoreTearsDownRoots says which root applied each object an environment holds, and plans its teardown
// once: its roots in the reverse of the order they deliver in, each as it stands when the teardown is taken again.
func TestDeliveryStoreTearsDownRoots(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	if finished, err := f.d.Finish(ctx, f.claim(t).ID, code.DeliveryFailed, "no cluster"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "feature/login", "blob-1", environmentsFile))
	delivered := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, delivered.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.applyRoots(t, delivered)
	if finished, err := f.d.Finish(ctx, delivered.ID, code.DeliveryFailed, "the render is too large"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.push(t, pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: git.ZeroSHA}}))
	d := f.claim(t)
	if marked, err := f.d.MarkDeleting(ctx, d.ID); d.Kind != code.Teardown || !marked || err != nil {
		t.Fatalf("MarkDeleting() of %+v = %t, %v, want the preview's teardown deleting", d, marked, err)
	}
	td, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || len(td.Roots) != 2 || td.Roots[0].Name != "app" || td.Roots[1].Name != "extra" || td.Roots[0].Terraform ||
		td.Roots[0].State != deliverer.RootWaiting || len(td.Roots[0].DependsOn) != 0 {
		t.Fatalf("TakeTeardown() = %+v, %t, %v, want app, which depends on extra, before it", td.Roots, ok, err)
	}
	checkRootsOf(t, td.Inventory)
	if _, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("TakeTeardown() of a teardown in hand = %t, %v, want false", ok, err)
	}
	if started, err := f.d.StartRoot(ctx, td.Roots[0].ID); !started || err != nil {
		t.Fatalf("StartRoot(app) of the teardown = %t, %v", started, err)
	}
	f.checkTeardownKeeps(t, d, td)
	if err := errors.Join(f.d.EndRoot(ctx, td.Roots[0].ID, deliverer.RootSucceeded, ""), f.d.LookAgain(ctx, d.ID, time.Now().Add(-time.Second))); err != nil {
		t.Fatalf("taking root app apart = %v", err)
	}
	again, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || len(again.Roots) != 2 || again.Roots[0].ID != td.Roots[0].ID || again.Roots[0].State != deliverer.RootSucceeded ||
		again.Roots[1].ID != td.Roots[1].ID || again.Roots[1].State != deliverer.RootWaiting {
		t.Errorf("TakeTeardown() again = %+v, %t, %v, want the roots it planned, app succeeded", again.Roots, ok, err)
	}
}

// checkTeardownKeeps has teardown d's root app, td's first, keep what each look of the teardown finds gone, pruned,
// and checks that d's roots answer, under app alone, every object a look found, once, though a later look can't read
// it.
func (f *deliveryFixture) checkTeardownKeeps(t *testing.T, d deliverer.Delivery, td deliverer.Teardown) {
	t.Helper()
	for _, look := range []struct {
		name       string
		gone, want []string
	}{
		{name: "the first look", gone: []string{"of-app"}, want: []string{"of-app pruned"}},
		{name: "a later look, which finds it gone again, and another", gone: []string{"of-app", "other"},
			want: []string{"of-app pruned", "other pruned"}},
		{name: "a look that can't read the first", gone: []string{"other"}, want: []string{"of-app pruned", "other pruned"}},
	} {
		deleted := inventory(code.Healthy, look.gone...)
		for i := range deleted {
			deleted[i].Root, deleted[i].Action = "app", code.ActionPruned
		}
		if err := f.d.KeepRootObjects(context.Background(), td.Roots[0].ID, deleted); err != nil {
			t.Fatalf("KeepRootObjects(app) in %s = %v", look.name, err)
		}
		f.checkTouched(t, d, map[string][]string{"app": look.want, "extra": nil})
	}
}

// TestDeliveryStoreKeepsWhatRootsTouched keeps, with each root, the objects its apply acted on and what it did to
// each, and adds those the delivery pruned once every root applied, under the root that held each: a root the
// delivery doesn't run gets a row after the others, a Kubernetes root that succeeded without starting.
func TestDeliveryStoreKeepsWhatRootsTouched(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.applyRootsTouching(t, d)
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("TakeApply() = %t, %v", ok, err)
	}
	pruned := inventory(code.Healthy, "gone", "of-a-dropped-root", "older")
	pruned[0].Root, pruned[1].Root = "app", "dropped"
	for i := range pruned {
		pruned[i].Action = code.ActionPruned
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Inventory: a.Inventory, Pruned: pruned, Health: code.Healthy,
		State: code.DeliverySucceeded, Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Healthy"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	f.checkTouched(t, d, map[string][]string{
		"extra":   {"new-extra created", "changed-extra configured", "same-extra unchanged"},
		"app":     {"new-app created", "changed-app configured", "same-app unchanged", "gone pruned"},
		"dropped": {"of-a-dropped-root pruned"},
		"*":       {"older pruned"},
	})
	read, err := f.c.DeliveryRoots(ctx, f.website.ID, d.Number)
	if err != nil {
		t.Fatal(err)
	}
	var unrun []string
	for _, r := range read[2:] {
		if r.Kind != code.RootKubernetes || r.State != code.RootSucceeded || r.StartedAt != nil || r.EndedAt == nil || len(r.DependsOn) != 0 {
			t.Errorf("root %s = %+v, want a Kubernetes root that succeeded without starting", r.Name, r)
		}
		unrun = append(unrun, r.Name)
	}
	if want := []string{"*", "dropped"}; !slices.Equal(unrun, want) {
		t.Errorf("the roots after those the delivery ran = %q, want %q", unrun, want)
	}
}

// applyRootsTouching applies each root of rendering delivery d, recording for each an object its apply created, one
// it configured, one it left unchanged and one it says nothing of.
func (f *deliveryFixture) applyRootsTouching(t *testing.T, d deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	for name, root := range f.hold(t, d.ID) {
		if err := f.c.KeepRender(ctx, d.ID, name, []byte("kind: ConfigMap\n")); err != nil {
			t.Fatalf("KeepRender(%s) = %v", name, err)
		}
		if started, err := f.d.StartRoot(ctx, root.ID); !started || err != nil {
			t.Fatalf("StartRoot(%s) = %t, %v", name, started, err)
		}
		a, ok, err := f.d.TakeRootApply(ctx, root.ID, time.Now().Add(time.Hour))
		if err != nil || !ok {
			t.Fatalf("TakeRootApply(%s) = %t, %v", name, ok, err)
		}
		applied := inventory(code.Healthy, "new-"+name, "changed-"+name, "same-"+name, "read-"+name)
		for i, action := range []code.ObjectAction{code.ActionCreated, code.ActionConfigured, code.ActionUnchanged, ""} {
			applied[i].Root, applied[i].Action = name, action
		}
		if err := f.d.RecordRoot(ctx, root.ID, a, applied, deliverer.RootSucceeded, ""); err != nil {
			t.Fatalf("RecordRoot(%s) = %v", name, err)
		}
	}
}

// checkTouched checks that each root of delivery d keeps the objects want names for it, each a ConfigMap of shop with
// its action.
func (f *deliveryFixture) checkTouched(t *testing.T, d deliverer.Delivery, want map[string][]string) {
	t.Helper()
	read, err := f.c.DeliveryRoots(context.Background(), f.website.ID, d.Number)
	if err != nil || len(read) != len(want) {
		t.Fatalf("DeliveryRoots() = %+v, %v, want its %d roots", read, err, len(want))
	}
	for _, root := range read {
		var got []string
		for _, o := range root.Objects {
			if o.Version != "v1" || o.Kind != "ConfigMap" || o.Namespace != "shop" || o.Group != "" {
				t.Errorf("object %+v, want ConfigMap %s of shop", o, o.Name)
			}
			got = append(got, o.Name+" "+string(o.Action))
		}
		if !slices.Equal(got, want[root.Name]) {
			t.Errorf("root %s touched %q, want %q", root.Name, got, want[root.Name])
		}
	}
}

// TestDeliveryStoreStartsRootOnce marks a waiting root running once, whichever controller asks first, puts one whose
// pod didn't start back to waiting, and starts none of a delivery that ended.
func TestDeliveryStoreStartsRootOnce(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	d, root := f.runningRoot(t, "kubernetes", "")
	if started, err := f.d.StartRoot(ctx, root.ID); started || err != nil {
		t.Errorf("StartRoot() of a root another controller started = %t, %v, want false", started, err)
	}
	if err := f.d.UnstartRoot(ctx, root.ID); err != nil {
		t.Fatalf("UnstartRoot() = %v", err)
	}
	if started, err := f.d.StartRoot(ctx, root.ID); !started || err != nil {
		t.Errorf("StartRoot() of a root put back to waiting = %t, %v, want true", started, err)
	}
	if err := f.d.UnstartRoot(ctx, root.ID); err != nil {
		t.Fatalf("UnstartRoot() = %v", err)
	}
	if finished, err := f.d.Finish(ctx, d.ID, code.DeliveryFailed, "superseded"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	if started, err := f.d.StartRoot(ctx, root.ID); started || err != nil {
		t.Errorf("StartRoot() of a root of a delivery that ended = %t, %v, want false", started, err)
	}
}

// TestDeliveryStoreReleaseRoutesClosed answers when the cluster route last served an environment's earlier Helm roots
// of a release, once none of them, nor its delivery, runs: when the root ended, or its delivery did first.
func TestDeliveryStoreReleaseRoutesClosed(t *testing.T) {
	t.Parallel()
	ended := time.Date(2026, 12, 15, 22, 21, 9, 0, time.UTC)
	tests := []struct {
		name  string
		setUp string
		// release is the release asked about, site in shop unless set, and asking whether the root itself asks.
		release    deliverer.Release
		asking     bool
		wantClosed bool
	}{
		{name: "a root that runs"},
		{name: "a root that ended", setUp: "UPDATE delivery_roots SET state = 'failed', ended_at = '2026-12-15T22:21:09Z' WHERE id = $1",
			wantClosed: true},
		{name: "a root whose delivery a newer one replaced",
			setUp:      "UPDATE deliveries SET state = 'cancelled', ended_at = '2026-12-15T22:21:09Z' WHERE id = (SELECT delivery_id FROM delivery_roots WHERE id = $1)",
			wantClosed: true},
		{name: "a root that never started", setUp: "UPDATE delivery_roots SET state = 'waiting', started_at = NULL, ended_at = now() WHERE id = $1"},
		{name: "another release", setUp: "UPDATE delivery_roots SET state = 'failed', ended_at = now() WHERE id = $1",
			release: deliverer.Release{Name: "web", Namespace: "shop"}},
		{name: "the root itself", setUp: "UPDATE delivery_roots SET state = 'failed', ended_at = now() WHERE id = $1", asking: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			d, root := f.runningRoot(t, "helm", tt.setUp)
			release, asking := tt.release, uuid.New()
			if release.Name == "" {
				release = deliverer.Release{Name: "site", Namespace: "shop"}
			}
			if tt.asking {
				asking = root.ID
			}
			closedAt, closed, err := f.d.ReleaseRoutesClosed(context.Background(), d.EnvironmentID, release, asking)
			if err != nil || closed != tt.wantClosed || closed && !closedAt.Equal(ended) {
				t.Errorf("ReleaseRoutesClosed() = %s, %t, %v, want %t at %s", closedAt, closed, err, tt.wantClosed, ended)
			}
		})
	}
}

// TestEnvironmentRootsAcrossBuckets orders an environment's roots across kinds and buckets: a bucket root to one
// bucket waits for a Helm root, which waits for a bucket root to another.
func TestEnvironmentRootsAcrossBuckets(t *testing.T) {
	credentials := &code.BucketCredentials{KeySecretID: &uuid.UUID{1}}
	bucketRoot := func(name, bucket string, dependsOn ...string) code.Root {
		return code.Root{Name: name, DependsOn: dependsOn, Bucket: &code.BucketRoot{Bucket: bucket, Prefix: "a/", Artifact: &jobs.TakenArtifact{Name: name, Job: "ci/" + name, Required: true}}}
	}
	target := code.Target{Name: "production", Namespace: "shop", EveryRoot: true,
		Buckets: map[string]code.BucketOptions{"y": {URL: "gs://y", Credentials: credentials}, "w": {URL: "gs://w", Credentials: credentials}}}
	tests := []struct {
		name  string
		roots []code.Root
		want  []string
	}{
		{name: "as the file lists them", want: []string{"x to gs://y", "app", "z to gs://w"},
			roots: []code.Root{bucketRoot("x", "y"), bucketRoot("z", "w", "app"), {Name: "app", Path: "deploy/chart", Helm: &code.HelmRoot{}, DependsOn: []string{"x"}}}},
		{name: "the last first", want: []string{"x to gs://y", "app", "z to gs://w"},
			roots: []code.Root{bucketRoot("z", "w", "app"), {Name: "app", Path: "deploy/chart", Helm: &code.HelmRoot{}, DependsOn: []string{"x"}}, bucketRoot("x", "y")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := plans.PlanFor(tt.roots, target, plans.Context{Branch: "main", Commit: shaA, Repository: "shop"})
			if err != nil {
				t.Fatal(err)
			}
			urls := map[string]string{}
			for _, r := range plan.Buckets {
				urls[r.Name] = " to " + r.URL
			}
			var got []string
			for _, r := range inDependencyOrder(environmentRoots(plan)) {
				got = append(got, r.name+urls[r.name])
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("roots in order = %v, want %v", got, tt.want)
			}
		})
	}
}
