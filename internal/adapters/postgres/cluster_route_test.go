package postgres

import (
	"cmp"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
)

// TestDeliveryStoreRoutes finds the Helm root that runs whose pod holds a token, with its environment, and nothing for
// a token of a root of another kind, of no root, of a root that ended, of a delivery that no longer renders, or one
// that expired.
func TestDeliveryStoreRoutes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// kind is the root's kind, and setUp what else the test changes, by SQL, with the root's ID.
		kind      string
		setUp     string
		noRoot    bool
		expiresIn time.Duration
		// want is whether the token opens the route, and wantOpen whether the root runs.
		want, wantOpen bool
	}{
		{name: "a Helm root that runs", kind: "helm", want: true, wantOpen: true},
		{name: "a Helm root that waits for its pod", kind: "helm", setUp: "UPDATE delivery_roots SET state = 'waiting' WHERE id = $1", want: true,
			wantOpen: true},
		{name: "a Kubernetes root", kind: "kubernetes"},
		{name: "a Terraform root", kind: "terraform"},
		{name: "no root", kind: "helm", noRoot: true, wantOpen: true},
		{name: "a Helm root that ended", kind: "helm", setUp: "UPDATE delivery_roots SET state = 'failed', ended_at = now() WHERE id = $1"},
		{name: "a delivery that ended", kind: "helm",
			setUp: "UPDATE deliveries SET state = 'failed', ended_at = now() WHERE id = (SELECT delivery_id FROM delivery_roots WHERE id = $1)"},
		{name: "a token that expired", kind: "helm", expiresIn: -time.Second, wantOpen: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			ctx := context.Background()
			d, root := f.runningRoot(t, tt.kind, tt.setUp)
			rootID := root.ID
			if tt.noRoot {
				rootID = uuid.Nil
			}
			hash := f.rootToken(t, d.ID, rootID, time.Now().Add(cmp.Or(tt.expiresIn, time.Hour)))
			route, ok, err := f.d.Route(ctx, hash)
			if err != nil || ok != tt.want {
				t.Fatalf("Route() = %+v, %t, %v, want %t", route, ok, err, tt.want)
			}
			if open, err := f.d.RouteOpen(ctx, d.OrgID, root.ID); err != nil || open != tt.wantOpen {
				t.Errorf("RouteOpen() = %t, %v, want %t", open, err, tt.wantOpen)
			}
			if ok {
				checkRoute(t, route, d, root)
			}
		})
	}
}

// checkRoute fails t unless route is root's, of delivery d to production, until its token expires in about an hour.
func checkRoute(t *testing.T, route deliverer.Route, d deliverer.Delivery, root deliverer.Root) {
	t.Helper()
	env := route.Environment
	if route.RootID != root.ID || route.DeliveryID != d.ID || route.Root != root.Name || env.ID != d.EnvironmentID || env.OrgID != d.OrgID ||
		env.RepoID != d.RepoID || env.TargetID != d.TargetID || env.Target != "production" || env.Namespace != "shop" || env.Cluster != nil ||
		route.Deadline.Before(time.Now().Add(59*time.Minute)) {
		t.Errorf("Route() = %+v, want root %s of production's delivery, until its token expires", route, root.Name)
	}
}

// runningRoot claims a delivery of main to production, marks it rendering and its first root of kind kind and
// running, runs setUp, when it isn't empty, with the root's ID, and answers both.
func (f *deliveryFixture) runningRoot(t *testing.T, kind, setUp string) (deliverer.Delivery, deliverer.Root) {
	t.Helper()
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	root := f.holdOnce(t, d).Roots[0]
	if started, err := f.d.StartRoot(ctx, root.ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE delivery_roots SET kind = $2, release_name = CASE WHEN $2 = 'helm' THEN 'site' END,
		release_namespace = CASE WHEN $2 = 'helm' THEN 'shop' END, timeout_seconds = CASE WHEN $2 = 'helm' THEN 300 END WHERE id = $1`,
		root.ID, kind); err != nil {
		t.Fatal(err)
	}
	if setUp == "" {
		return d, root
	}
	if _, err := f.pool.Exec(ctx, setUp, root.ID); err != nil {
		t.Fatal(err)
	}
	return d, root
}
