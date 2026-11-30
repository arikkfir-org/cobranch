package orgs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Visibility is who sees an organization, as Anonymous's grants say: public while Anonymous holds Visitor there. A
// public organization shows its name, its slug and the repositories that are public themselves, and nothing else.
type Visibility string

// The visibilities of an organization.
const (
	// VisibilityPrivate is an organization only those who hold a role there see.
	VisibilityPrivate Visibility = "private"
	// VisibilityPublic is an organization everyone sees, while the installation allows public access.
	VisibilityPublic Visibility = "public"
)

// PublicAccess is whether the installation allows public organizations and repositories: an administrator's choice in
// the Back-office, forbidden by default.
type PublicAccess string

// What the installation allows of public access.
const (
	// PublicAccessForbidden makes nothing public: Anonymous's grants stay, and count for nothing.
	PublicAccessForbidden PublicAccess = "forbidden"
	// PublicAccessAllowed lets organizations and repositories turn public.
	PublicAccessAllowed PublicAccess = "allowed"
)

// The errors of turning something public.
var (
	// ErrPublicAccessForbidden is an organization or a repository turned public on an installation that forbids it.
	ErrPublicAccessForbidden = errors.New("the installation forbids public access")
	// ErrNotCleared is an organization or a repository turned public while the newest publication check of what it
	// would publish doesn't let it be: there is none, or it is unfinished, failed, holds findings nobody decided or more
	// than it records, read only part, or is stale. The error that wraps it says which.
	ErrNotCleared = errors.New("no clean and current publication check")
)

// Checks answers whether the newest publication check of an organization's own content, or of one of its
// repositories with a non-zero repoID, clears making it public: nil when it does, and ErrNotCleared, wrapped with why,
// when it doesn't. publication.Service.
type Checks interface {
	Cleared(ctx context.Context, orgID, repoID uuid.UUID) error
}

// WithChecks has the service turn an organization public only once c says its newest publication check clears it;
// without it, nothing turns public.
func (s *Service) WithChecks(c Checks) *Service {
	s.checks = c
	return s
}

// Cleared answers whether c clears making the organization's own content, or its repository with a non-zero repoID,
// public: ErrNotCleared when c is nil, since nothing then checked what it would publish.
func Cleared(ctx context.Context, c Checks, orgID, repoID uuid.UUID) error {
	if c == nil {
		return fmt.Errorf("%w: nothing checks what it would publish", ErrNotCleared)
	}
	if err := c.Cleared(ctx, orgID, repoID); err != nil {
		return fmt.Errorf("asking whether its publication check clears it: %w", err)
	}
	return nil
}

// Installation is what an installation tells everyone about itself.
type Installation struct {
	PublicAccess PublicAccess
}

// Installation answers what the installation allows of public access, which anyone may read, as its version.
func (s *Service) Installation(ctx context.Context) (Installation, error) {
	access, err := s.store.PublicAccess(ctx)
	if err != nil {
		return Installation{}, fmt.Errorf("reading what the installation allows of public access: %w", err)
	}
	return Installation{PublicAccess: access}, nil
}

// SetVisibility turns the organization public or private, if it is at version (any with AnyVersion); it takes
// org.manage. Turning it public takes an installation that allows public access, or ErrPublicAccessForbidden, and a
// newest publication check of its own content that clears it, or ErrNotCleared, and makes none of its repositories
// public; turning it private takes every one of its repositories private with it, in the same transaction, and is
// always allowed. ErrChanged when it changed since version.
func (s *Service) SetVisibility(ctx context.Context, v Viewer, orgID uuid.UUID, version int64, visibility Visibility) (Organization, error) {
	org, _, err := s.require(ctx, v, orgID, PermManage)
	if err != nil {
		return Organization{}, err
	}
	if err := ValidateVisibility(visibility); err != nil {
		return Organization{}, err
	}
	if visibility == VisibilityPublic {
		if err := s.allowsPublicAccess(ctx); err != nil {
			return Organization{}, err
		}
		// One already public has published what it holds: its check gates the turn, not each write after it.
		if org.Visibility != VisibilityPublic {
			if err := Cleared(ctx, s.checks, orgID, uuid.Nil); err != nil {
				return Organization{}, err
			}
		}
	}
	newVersion, err := s.store.SetVisibility(ctx, v.ID, orgID, visibility, version)
	if err != nil {
		return Organization{}, fmt.Errorf("setting the organization's visibility: %w", err)
	}
	org.Visibility, org.Version = visibility, newVersion
	return org, nil
}

// Preview answers what a preview as a visitor of the organization reads as public, for v, who may turn it public:
// org.manage, on an installation that allows public access. ErrNotFound where v may not see it, and auth.ErrForbidden
// for anyone else or while the installation forbids public access. A preview doesn't ask for a publication check, which
// turning it public still does.
func (s *Service) Preview(ctx context.Context, v Viewer, orgID uuid.UUID) (auth.Preview, error) {
	if _, _, err := s.require(ctx, v, orgID, PermManage); err != nil {
		return auth.Preview{}, err
	}
	if err := s.allowsPublicAccess(ctx); err != nil {
		return auth.Preview{}, fmt.Errorf("%w: %w", auth.ErrForbidden, err)
	}
	return auth.Preview{OrgID: orgID}, nil
}

// allowsPublicAccess answers ErrPublicAccessForbidden unless the installation allows public access.
func (s *Service) allowsPublicAccess(ctx context.Context) error {
	installation, err := s.Installation(ctx)
	if err != nil {
		return err
	}
	if installation.PublicAccess != PublicAccessAllowed {
		return ErrPublicAccessForbidden
	}
	return nil
}

// ValidateVisibility refuses a visibility an organization can't be set to: public and private are.
func ValidateVisibility(visibility Visibility) error {
	if visibility != VisibilityPrivate && visibility != VisibilityPublic {
		return &ValidationError{Field: "visibility", Code: "visibility.invalid", Message: "the visibility is public or private"}
	}
	return nil
}
