package orgs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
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

// ErrPublicAccessForbidden is an organization or a repository turned public on an installation that forbids it.
var ErrPublicAccessForbidden = errors.New("the installation forbids public access")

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
// org.manage. Turning it public takes an installation that allows public access, or ErrPublicAccessForbidden, and makes
// none of its repositories public; turning it private takes every one of its repositories private with it, in the same
// transaction, and is always allowed. ErrChanged when it changed since version.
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
	}
	newVersion, err := s.store.SetVisibility(ctx, v.ID, orgID, visibility, version)
	if err != nil {
		return Organization{}, fmt.Errorf("setting the organization's visibility: %w", err)
	}
	org.Visibility, org.Version = visibility, newVersion
	return org, nil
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
