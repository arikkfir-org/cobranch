package repos

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Visitor reports whether v reads the repository orgSlug and slug name as a visitor (Visits). A repository that isn't
// there has no visitors: whoever asks for it is answered as if it weren't there.
func (s *Service) Visitor(ctx context.Context, v Viewer, orgSlug, slug string) (bool, error) {
	if v.ID == auth.AnonymousID {
		return true, nil
	}
	repo, err := s.store.ByPath(ctx, orgSlug, slug)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("finding repository %s/%s: %w", orgSlug, slug, err)
	}
	return s.Visits(ctx, v, repo)
}

// Visits reports whether v reads repo as a visitor: v is Anonymous, or repo is public and v holds nothing of their own
// at its organization nor on it (auth.Authorizer.Own), so that all v reads there is what Anonymous's grants give
// everyone. The API then serves v's reads as a visitor's (auth.AsVisitor), which the database holds to public rows and
// to reading alone, and answers any other request as if repo weren't there. A private repository gives a signed-in
// caller who holds nothing on it nothing to read, and its services answer them so already.
func (s *Service) Visits(ctx context.Context, v Viewer, repo Repository) (bool, error) {
	if v.ID == auth.AnonymousID {
		return true, nil
	}
	if repo.Visibility != VisibilityPublic {
		return false, nil
	}
	held, err := s.holdsOwn(ctx, v, auth.ScopeOrganization, repo.OrgID)
	if err != nil || held {
		return false, err
	}
	held, err = s.holdsOwn(ctx, v, auth.ScopeRepository, repo.ID)
	if err != nil {
		return false, err
	}
	return !held, nil
}

// holdsOwn reports whether v holds anything of their own at the scope (auth.Authorizer.Own).
func (s *Service) holdsOwn(ctx context.Context, v Viewer, scope auth.Scope, scopeID uuid.UUID) (bool, error) {
	own, err := s.authz.Own(ctx, v.ID, scope, scopeID)
	if err != nil {
		return false, fmt.Errorf("reading what %s holds of their own at the %s %s: %w", v.ID, scope, scopeID, err)
	}
	return len(own) > 0, nil
}
