package repos

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// WithChecks has the service turn a repository public only once c says its newest publication check clears it;
// without it, nothing turns public.
func (s *Service) WithChecks(c orgs.Checks) *Service {
	s.checks = c
	return s
}

// SetVisibility turns the repository public or private; it takes repo.manage. Turning it public takes an installation
// that allows public access (orgs.ErrPublicAccessForbidden), a newest publication check of it that clears it
// (orgs.ErrNotCleared) and a public organization (ErrOrganizationPrivate); turning it private is always allowed, and
// leaves it Internal when others than its creator and the organization's Owners read it. It answers the repository
// with the visibility it has since.
func (s *Service) SetVisibility(ctx context.Context, v Viewer, repoID uuid.UUID, visibility Visibility) (Repository, error) {
	repo, _, err := s.require(ctx, v, repoID, PermManage)
	if err != nil {
		return Repository{}, err
	}
	if visibility != VisibilityPrivate && visibility != VisibilityPublic {
		return Repository{}, &orgs.ValidationError{Field: "visibility", Code: "visibility.invalid", Message: "the visibility is public or private"}
	}
	if visibility == VisibilityPublic {
		access, err := s.store.PublicAccess(ctx)
		if err != nil {
			return Repository{}, fmt.Errorf("reading what the installation allows of public access: %w", err)
		}
		if access != orgs.PublicAccessAllowed {
			return Repository{}, orgs.ErrPublicAccessForbidden
		}
		// One already public has published what it holds: its check gates the turn, not each push after it.
		if repo.Visibility != VisibilityPublic {
			if err := orgs.Cleared(ctx, s.checks, repo.OrgID, repo.ID); err != nil {
				return Repository{}, fmt.Errorf("turning the repository public: %w", err)
			}
		}
	}
	if err := s.store.SetVisibility(ctx, v.ID, repo, visibility); err != nil {
		return Repository{}, wrap("setting the repository's visibility", err)
	}
	repo, err = s.store.ByID(ctx, repo.ID)
	if err != nil {
		return Repository{}, wrap("reading the repository again", err)
	}
	return repo, nil
}

// Preview answers what a preview as a visitor of the repository reads as public, for v, who may turn it public:
// repo.manage on a repository of a public organization, which only an installation that allows public access has.
// ErrNotFound where v doesn't read it, and auth.ErrForbidden for anyone else or while its organization is private. A
// preview doesn't ask for a publication check, which turning it public still does.
func (s *Service) Preview(ctx context.Context, v Viewer, repoID uuid.UUID) (auth.Preview, error) {
	repo, _, err := s.require(ctx, v, repoID, PermManage)
	if err != nil {
		return auth.Preview{}, err
	}
	public, err := s.authz.Holds(ctx, auth.AnonymousID, auth.ScopeOrganization, repo.OrgID)
	if err != nil {
		return auth.Preview{}, fmt.Errorf("reading whether the repository's organization is public: %w", err)
	}
	if !slices.Contains(public, orgs.PermView) {
		return auth.Preview{}, fmt.Errorf("%w: %w", auth.ErrForbidden, ErrOrganizationPrivate)
	}
	return auth.Preview{OrgID: repo.OrgID, RepoID: repo.ID}, nil
}
