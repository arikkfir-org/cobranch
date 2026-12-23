package orgs

import (
	"context"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
)

// Profile is what a username's address shows its viewer: the person or the agent that holds it, and the organizations
// it belongs to that the viewer reads, by name.
type Profile struct {
	auth.Principal
	Organizations []Organization
}

// Principal finds who holds username, for v's look at its address, /@username
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mentions.mdx, "A username's address"):
// v themselves, or a person or an agent of an organization where v holds org.read, with the organizations it belongs
// to that v reads. A username nobody holds, one that isn't a username's shape, and one whose holder shares no
// organization with v are ErrNotFound alike, so nobody learns of a person or an agent outside their organizations.
func (s *Service) Principal(ctx context.Context, v Viewer, username string) (_ Profile, err error) {
	ctx, span := tracer.Start(ctx, "orgs.Service.Principal", trace.WithAttributes(attribute.String("enduser.id", v.ID.String()),
		attribute.String("cobranch.username", username)))
	defer span.End()
	defer func() { record(span, err) }()
	name, err := auth.ParseUsername("username", username)
	if err != nil {
		return Profile{}, ErrNotFound
	}
	holder, err := s.store.PrincipalNamed(ctx, name)
	if err != nil {
		return Profile{}, wrap("finding who holds the username", err)
	}
	theirs, err := s.store.OrganizationsOf(ctx, holder.ID)
	if err != nil {
		return Profile{}, fmt.Errorf("listing the organizations of %s: %w", holder.ID, err)
	}
	shared := make([]Organization, 0, len(theirs))
	for _, org := range theirs {
		permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, org.ID)
		if err != nil {
			return Profile{}, fmt.Errorf("reading the viewer's permissions at %s: %w", org.ID, err)
		}
		if slices.Contains(permissions, PermRead) {
			shared = append(shared, org)
		}
	}
	if len(shared) == 0 && holder.ID != v.ID {
		return Profile{}, ErrNotFound
	}
	return Profile{Principal: holder, Organizations: shared}, nil
}
