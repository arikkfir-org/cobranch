package deliverer_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/deliverer"
)

// TestRoute opens the cluster route of a Helm root that runs, to its environment's cluster as its target delivers
// into it, reading a kubeconfig once for the root's requests; refuses a token no Helm root that runs holds; and says
// why when the environment's cluster can't be reached.
func TestRoute(t *testing.T) {
	secret := uuid.MustParse("0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90")
	tests := []struct {
		name string
		// cluster is the environment's cluster secret; nil for the installation's own.
		cluster *uuid.UUID
		// noCluster is whether the operator listed no repository for the installation's own cluster.
		noCluster bool
		// token is the token the request holds: the root's when empty.
		token   string
		wantErr error
		wantWhy string
		want    []string
	}{
		{name: "the installation's own cluster"},
		{name: "another cluster", cluster: &secret, want: []string{`opened "apiVersion: v1"`}},
		{name: "a token of no Helm root that runs", token: auth.NewSecret(auth.PrefixDeliveryToken), wantErr: deliverer.ErrNoRoute},
		{name: "a repository the operator didn't list", noCluster: true, wantWhy: "this installation requires a clusterSecretID on every target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			w.kubeconfigs[secret] = []byte("apiVersion: v1")
			token, route := w.helmRoot(tt.cluster)
			if tt.token != "" {
				token = tt.token
			}
			svc := service(w, settings, tt.noCluster)
			for range 2 {
				checkRoute(t, svc, token, route, tt.wantWhy, tt.wantErr)
			}
			if !slices.Equal(w.events, tt.want) {
				t.Errorf("events = %q, want %q", w.events, tt.want)
			}
		})
	}
}

// checkRoute fails t unless the route token opens is want's, or svc answers wantWhy and wantErr.
func checkRoute(t *testing.T, svc *deliverer.Service, token string, want deliverer.Route, wantWhy string, wantErr error) {
	t.Helper()
	got, why, err := svc.Route(context.Background(), auth.Hash(token))
	switch {
	case !errors.Is(err, wantErr) || why != wantWhy:
		t.Fatalf("Route() = %q, %v, want %q, %v", why, err, wantWhy, wantErr)
	case err == nil && why == "" && (got.RootID != want.RootID || got.Root != "web" || got.Environment.Namespace != "website-x" || got.Target == nil):
		t.Errorf("Route() = %+v, want root web's to website-x", got)
	}
}

// TestRouteOpen reports a route open while its root runs, and closed once it ends.
func TestRouteOpen(t *testing.T) {
	w := newWorld()
	_, route := w.helmRoot(nil)
	svc := service(w, settings, false)
	if open, err := svc.RouteOpen(context.Background(), route); err != nil || !open {
		t.Fatalf("RouteOpen() = %t, %v, want open while the root runs", open, err)
	}
	delete(w.routes, route.RootID)
	if open, err := svc.RouteOpen(context.Background(), route); err != nil || open {
		t.Fatalf("RouteOpen() = %t, %v, want closed once the root ended", open, err)
	}
}

// helmRoot is a Helm root named web that runs, of a delivery to namespace website-x in the cluster the secret cluster
// holds the kubeconfig of, or the installation's own, and the token its pod holds.
func (w *world) helmRoot(cluster *uuid.UUID) (string, deliverer.Route) {
	d := delivery()
	token := auth.NewSecret(auth.PrefixDeliveryToken)
	route := deliverer.Route{RootID: uuid.New(), DeliveryID: d.ID, Root: "web", Deadline: now.Add(time.Hour),
		Environment: deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID, TargetID: d.TargetID, Target: d.Target,
			Cluster: cluster, Namespace: d.Namespace}}
	w.tokenRoots[string(auth.Hash(token))] = route.RootID
	w.routes[route.RootID] = route
	return token, route
}
