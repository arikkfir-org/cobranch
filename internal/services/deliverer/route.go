package deliverer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// ErrNoRoute is a token the cluster route serves nothing for: one that isn't a Helm root's, whose root has ended or
// whose delivery no longer runs, or that expired.
var ErrNoRoute = errors.New("no Helm root that runs holds this token")

// Route is the cluster route as one Helm root's pod uses it: the root, the environment it installs its release into,
// and that environment's cluster, as its target delivers into it, until Deadline, when the root's token expires.
type Route struct {
	RootID, DeliveryID uuid.UUID
	// Root is the root's name.
	Root        string
	Environment Environment
	Deadline    time.Time
	// Target is the environment's cluster; the store leaves it nil.
	Target Target
}

// routedTarget is the cluster a root's requests reach, kept for the requests that follow until the root's token
// expires.
type routedTarget struct {
	target   Target
	deadline time.Time
}

// Route is the cluster route of the Helm root whose pod holds the token with hash tokenHash, while the root runs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "The cluster route"): its
// environment's cluster, reached as a delivery to it applies, through a cluster secret's kubeconfig or as the account
// the operator listed. ErrNoRoute for any other token. It answers why it can't when the environment's cluster can't be
// reached, as a delivery would fail for it.
func (s *Service) Route(ctx context.Context, tokenHash []byte) (_ Route, _ string, err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.Route")
	defer span.End()
	defer func() { record(span, err) }()
	r, ok, err := s.store.Route(ctx, tokenHash)
	switch {
	case err != nil:
		return Route{}, "", fmt.Errorf("finding the root of a token: %w", err)
	case !ok:
		return Route{}, "", ErrNoRoute
	}
	span.SetAttributes(attribute.String("cobranch.org.id", r.Environment.OrgID.String()), attribute.String("cobranch.delivery.id", r.DeliveryID.String()),
		attribute.String("cobranch.delivery.root", r.Root))
	if target, ok := s.routedTarget(r.RootID); ok {
		r.Target = target
		return r, "", nil
	}
	target, why, err := s.open(ctx, r.Environment)
	if err != nil || why != "" {
		return Route{}, why, err
	}
	s.keepTarget(r.RootID, target, r.Deadline)
	r.Target = target
	return r, "", nil
}

// RouteOpen reports whether r's root still runs, so its pod's requests may go on.
func (s *Service) RouteOpen(ctx context.Context, r Route) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.RouteOpen")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.org.id", r.Environment.OrgID.String()), attribute.String("cobranch.delivery.root", r.Root))
	defer func() { record(span, err) }()
	open, err := s.store.RouteOpen(ctx, r.Environment.OrgID, r.RootID)
	if err != nil {
		return false, fmt.Errorf("checking that root %s runs: %w", r.Root, err)
	}
	return open, nil
}

// routedTarget is the cluster a request of root rootID reached before, while its token holds.
func (s *Service) routedTarget(rootID uuid.UUID) (Target, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, ok := s.routes[rootID]
	if !ok || !s.now().Before(kept.deadline) {
		return nil, false
	}
	return kept.target, true
}

// keepTarget keeps the cluster root rootID's requests reach until deadline, forgetting those whose tokens expired.
func (s *Service) keepTarget(rootID uuid.UUID, target Target, deadline time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, kept := range s.routes {
		if !now.Before(kept.deadline) {
			delete(s.routes, id)
		}
	}
	s.routes[rootID] = routedTarget{target: target, deadline: deadline}
}
