package repos

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs"
)

// SetVisibility turns the repository public or private; it takes repo.manage. Turning it public takes an installation
// that allows public access (orgs.ErrPublicAccessForbidden) and a public organization (ErrOrganizationPrivate); turning
// it private is always allowed, and leaves it Internal when others than its creator and the organization's Owners
// read it. It answers the repository with the visibility it has since.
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
