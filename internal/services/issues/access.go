package issues

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// Role is a role held on one issue alone, by its name in the APIs
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-access.mdx). It gives nothing of the issue's
// repository, and never issues.manage.
type Role string

// The two roles.
const (
	RoleReader Role = "reader"
	RoleEditor Role = "editor"
)

// roles are the built-in roles behind the names, with the permissions each gives.
var roles = map[Role]struct {
	id          uuid.UUID
	permissions []string
}{
	RoleReader: {auth.RoleIssueReader, []string{PermRead}},
	RoleEditor: {auth.RoleIssueEditor, []string{PermRead, PermWrite}},
}

// RoleOf is the name of the built-in role of id; false for a role that isn't an issue's.
func RoleOf(id uuid.UUID) (Role, bool) {
	for name, role := range roles {
		if role.id == id {
			return name, true
		}
	}
	return "", false
}

// Grantee is whom an issue is shared with: a member, an agent or an API key of the organization.
type Grantee struct {
	ID          uuid.UUID
	Kind        auth.Kind
	DisplayName string
	// Username is its username; empty for a principal that holds none.
	Username string
}

// Grant is the role a principal holds on one issue itself.
type Grant struct {
	Principal Grantee
	Role      Role
}

// ErrGranteeNotFound is a principal that isn't the organization's, or one that holds no role on the issue to take.
var ErrGranteeNotFound = errors.New("grantee not found")

// AccessStore is what the database keeps of the roles held on single issues. Each write is one transaction that acts
// for actor.
type AccessStore interface {
	// Grants lists the roles principals hold on the issue itself, by display name; none for an issue that isn't there.
	Grants(ctx context.Context, orgID, issueID uuid.UUID) ([]Grant, error)
	// Grantee finds one of the organization's members, or an agent, an API key or a job of its own, or
	// ErrGranteeNotFound.
	Grantee(ctx context.Context, orgID, principalID uuid.UUID) (Grantee, error)
	// Share gives the principal the role of roleID on the issue, in place of any it held there, and records event
	// issue.shared at the organization. ErrNotFound once the issue is gone, and ErrGranteeNotFound once the principal is.
	Share(ctx context.Context, actor uuid.UUID, issue Issue, principalID, roleID uuid.UUID) error
	// Unshare takes the role the principal holds on the issue itself, and records event issue.unshared at the
	// organization. ErrGranteeNotFound when it holds none.
	Unshare(ctx context.Context, actor uuid.UUID, issue Issue, principalID uuid.UUID) error
}

// Access lists the roles principals hold on one of the organization's issues itself, by display name. Whoever reads its
// repository's issues reads it too, and isn't listed. It takes issues.read on the issue, and org.read, since who holds a
// role is the organization's own business.
func (s *Service) Access(ctx context.Context, v Viewer, orgID uuid.UUID, number int) ([]Grant, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Access")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "reading who the issue is shared with", err)
	}
	if err := s.require(ctx, v, orgID, orgs.PermRead); err != nil {
		return nil, recordFailure(span, "reading who the issue is shared with", err)
	}
	grants, err := s.store.Grants(ctx, orgID, issue.ID)
	return grants, recordFailure(span, "reading who the issue is shared with", err)
}

// Share gives one of the organization's members, agents or API keys role on one of its issues, in place of any role it
// held on the issue itself. It takes issues.manage on the issue's repository, or at the organization, and every
// permission the role gives, since nobody grants more than they hold.
func (s *Service) Share(ctx context.Context, v Viewer, orgID uuid.UUID, number int, principalID uuid.UUID, role Role) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Share")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.principal.id", principalID.String()), attribute.String("cobranch.issue.role", string(role)))
	issue, err := s.shareable(ctx, v, orgID, number)
	if err != nil {
		return recordFailure(span, "sharing the issue", err)
	}
	granted, ok := roles[role]
	if !ok {
		return &orgs.ValidationError{Field: "role", Code: "role.invalid", Message: "reader or editor"}
	}
	if !auth.Covers(issue.ViewerPermissions, granted.permissions) {
		return fmt.Errorf("%w: sharing an issue with its %s takes every permission the role gives", auth.ErrForbidden, role)
	}
	grantee, err := s.store.Grantee(ctx, orgID, principalID)
	if err != nil {
		return recordFailure(span, "sharing the issue", wrap("finding the principal", err))
	}
	if grantee.Kind != auth.KindUser && grantee.Kind != auth.KindAgent && grantee.Kind != auth.KindAPIKey {
		return &orgs.ValidationError{Field: "principalID", Code: "grantee.invalid", Message: "an issue is shared with the organization's members, agents and API keys"}
	}
	return recordFailure(span, "sharing the issue", s.store.Share(ctx, v.ID, issue, principalID, granted.id))
}

// Unshare takes the role a principal holds on one of the organization's issues itself; it takes what Share takes for
// that role. What the principal holds on the issue's repository or at the organization still reaches the issue.
func (s *Service) Unshare(ctx context.Context, v Viewer, orgID uuid.UUID, number int, principalID uuid.UUID) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Unshare")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.principal.id", principalID.String()))
	issue, err := s.shareable(ctx, v, orgID, number)
	if err != nil {
		return recordFailure(span, "unsharing the issue", err)
	}
	grants, err := s.store.Grants(ctx, orgID, issue.ID)
	if err != nil {
		return recordFailure(span, "unsharing the issue", err)
	}
	for _, g := range grants {
		if g.Principal.ID == principalID && !auth.Covers(issue.ViewerPermissions, roles[g.Role].permissions) {
			return fmt.Errorf("%w: unsharing an issue with its %s takes every permission the role gives", auth.ErrForbidden, g.Role)
		}
	}
	return recordFailure(span, "unsharing the issue", s.store.Unshare(ctx, v.ID, issue, principalID))
}

// shareable finds the issue of number for a v who may change whom it is shared with, with what v holds on it.
func (s *Service) shareable(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	issue, g, err := s.allowed(ctx, v, orgID, number, PermManage)
	if err != nil {
		return Issue{}, err
	}
	return g.of(issue), nil
}
