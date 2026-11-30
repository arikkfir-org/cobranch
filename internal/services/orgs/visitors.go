package orgs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Visitor reports whether v reads the organization slug names as a visitor (Visits). An organization that isn't there
// has no visitors: whoever asks for it is answered as if it weren't there.
func (s *Service) Visitor(ctx context.Context, v Viewer, slug string) (bool, error) {
	if v.ID == auth.AnonymousID {
		return true, nil
	}
	org, err := s.store.BySlug(ctx, slug)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finding organization %s: %w", slug, err)
	}
	return s.Visits(ctx, v, org)
}

// VisitorByID reports whether v reads the organization id names as a visitor (Visits). An organization that isn't
// there has no visitors, as for Visitor.
func (s *Service) VisitorByID(ctx context.Context, v Viewer, id uuid.UUID) (bool, error) {
	if v.ID == auth.AnonymousID {
		return true, nil
	}
	org, err := s.store.ByID(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finding organization %s: %w", id, err)
	}
	return s.Visits(ctx, v, org)
}

// Visits reports whether v reads org as a visitor: v is Anonymous, or org is public and v holds nothing of their own
// there, neither at the organization nor on any of its repositories (auth.Authorizer.Own), so that all v reads there is
// what Anonymous's grants give everyone. The API then serves v's reads as a visitor's (auth.AsVisitor), which the
// database holds to public rows and to reading alone, and answers any other request as if org weren't there. A private
// organization gives a signed-in caller who holds nothing there nothing to read, and its services answer them so
// already, so finding whether they hold anything there is left to them.
func (s *Service) Visits(ctx context.Context, v Viewer, org Organization) (bool, error) {
	if v.ID == auth.AnonymousID {
		return true, nil
	}
	if org.Visibility != VisibilityPublic {
		return false, nil
	}
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeOrganization, org.ID)
	if err != nil {
		return false, fmt.Errorf("reading what %s holds at organization %s: %w", v.ID, org.Slug, err)
	}
	if len(own) > 0 {
		return false, nil
	}
	repoIDs, err := s.authz.OwnRepositories(ctx, v.ID, org.ID, "repo.read")
	if err != nil {
		return false, fmt.Errorf("listing the repositories %s reads of their own at organization %s: %w", v.ID, org.Slug, err)
	}
	return len(repoIDs) == 0, nil
}
