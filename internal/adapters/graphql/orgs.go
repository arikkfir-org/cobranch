package graphql

import (
	"context"
	"errors"
	"log/slog"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// Organizations is what the API needs of the organizations' service.
type Organizations interface {
	Permissions(ctx context.Context, v orgs.Viewer) ([]string, error)
	Create(ctx context.Context, v orgs.Viewer, slug, name string) (orgs.Organization, error)
	Memberships(ctx context.Context, v orgs.Viewer) ([]orgs.Membership, error)
	Principal(ctx context.Context, v orgs.Viewer, username string) (orgs.Profile, error)
	FollowMemberships(ctx context.Context, v orgs.Viewer) (<-chan []orgs.Membership, error)
	CreationQuota(ctx context.Context, v orgs.Viewer) (limits.Quota, error)
	Get(ctx context.Context, v orgs.Viewer, slug string) (orgs.Organization, error)
	Visitor(ctx context.Context, v orgs.Viewer, slug string) (bool, error)
	VisitorByID(ctx context.Context, v orgs.Viewer, id uuid.UUID) (bool, error)
	Visits(ctx context.Context, v orgs.Viewer, org orgs.Organization) (bool, error)
	ViewerPermissions(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]string, error)
	Update(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64, settings orgs.Settings) (orgs.Organization, error)
	SetVisibility(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64, visibility orgs.Visibility) (orgs.Organization, error)
	Preview(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (auth.Preview, error)
	Installation(ctx context.Context) (orgs.Installation, error)
	Delete(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64) error
	Roles(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Role, error)
	BuiltInRoles(ctx context.Context) ([]orgs.Role, error)
	CreateRole(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, in orgs.RoleInput) (orgs.Role, error)
	UpdateRole(ctx context.Context, v orgs.Viewer, orgID, roleID uuid.UUID, in orgs.RoleInput) (orgs.Role, error)
	DeleteRole(ctx context.Context, v orgs.Viewer, orgID, roleID uuid.UUID) error
	GrantRole(ctx context.Context, v orgs.Viewer, orgID, userID, roleID uuid.UUID) error
	RevokeRole(ctx context.Context, v orgs.Viewer, orgID, userID, roleID uuid.UUID) error
	Members(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Member, error)
	Invite(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, email string, roleID uuid.UUID) (orgs.Invitation, error)
	Invitations(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Invitation, error)
	CancelInvitation(ctx context.Context, v orgs.Viewer, orgID, id uuid.UUID) error
	MyInvitations(ctx context.Context, v orgs.Viewer) ([]orgs.Invitation, error)
	AcceptInvitation(ctx context.Context, v orgs.Viewer, id uuid.UUID) (orgs.Organization, error)
	DeclineInvitation(ctx context.Context, v orgs.Viewer, id uuid.UUID) error
	RequestToJoin(ctx context.Context, v orgs.Viewer, slug, note string) (orgs.JoinRequest, error)
	MyJoinRequests(ctx context.Context, v orgs.Viewer) ([]orgs.JoinRequest, error)
	JoinRequests(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.JoinRequest, error)
	ApproveJoinRequest(ctx context.Context, v orgs.Viewer, orgID, id, roleID uuid.UUID) error
	DeclineJoinRequest(ctx context.Context, v orgs.Viewer, orgID, id uuid.UUID) error
	Leave(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) error
	RemoveMember(ctx context.Context, v orgs.Viewer, orgID, userID uuid.UUID) error
	APIKeys(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.APIKey, error)
	ConnectedApps(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.ConnectedApp, error)
	CreateAPIKey(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, in orgs.APIKeyInput) (orgs.APIKey, string, error)
	RotateAPIKey(ctx context.Context, v orgs.Viewer, orgID, keyID uuid.UUID, expiry orgs.Expiry) (orgs.APIKey, string, error)
	RevokeSecret(ctx context.Context, v orgs.Viewer, orgID, keyID, secretID uuid.UUID) error
	DeleteAPIKey(ctx context.Context, v orgs.Viewer, orgID, keyID uuid.UUID) error
	GrantKeyRole(ctx context.Context, v orgs.Viewer, orgID, keyID, roleID uuid.UUID) error
	RevokeKeyRole(ctx context.Context, v orgs.Viewer, orgID, keyID, roleID uuid.UUID) error
}

// The error codes a field's error carries in its extensions, beside unauthenticated.
const (
	forbidden    = "FORBIDDEN"
	notFound     = "NOT_FOUND"
	conflict     = "CONFLICT"
	badUserInput = "BAD_USER_INPUT"
	internal     = "INTERNAL"
)

// conflicts maps the domain's conflicts to their reasons.
var conflicts = map[error]string{
	orgs.ErrSlugTaken:            "slug.taken",
	auth.ErrUsernameTaken:        "username.taken",
	orgs.ErrInvited:              "invitation.exists",
	orgs.ErrRequested:            "join_request.exists",
	orgs.ErrAlreadyMember:        "member.exists",
	orgs.ErrLastOwner:            "org.last_owner",
	orgs.ErrInviterGone:          "invitation.inviter_gone",
	orgs.ErrRoleNameTaken:        "role.name_taken",
	orgs.ErrRoleInUse:            "role.in_use",
	orgs.ErrBuiltInRole:          "role.built_in",
	orgs.ErrGranted:              "grant.exists",
	orgs.ErrTwoSecrets:           "api_key.two_secrets",
	orgs.ErrLastKeyRole:          "api_key.last_role",
	repos.ErrSlugTaken:           "slug.taken",
	repos.ErrGranted:             "grant.exists",
	repos.ErrOrganizationPrivate: "visibility.organization_private",
	chats.ErrIDTaken:             "chat.id_taken",
	chats.ErrDeleted:             "message.deleted",
	chats.ErrBranchArchived:      "branch.archived",
	code.ErrRunEnded:             "run.ended",
	code.ErrRunNotWaiting:        "run.not_waiting",
	code.ErrReviewOff:            "review.off",
	artifacts.ErrFileVersion:     "artifact.file_version",
	agents.ErrNameTaken:          "agent.name_taken",
	agents.ErrBuiltIn:            "agent.built_in",
	agents.ErrDeclared:           "agent.declared",
	agents.ErrSeesOrganization:   "agent.sees_organization",
	agents.ErrEnded:              "task.ended",
	agents.ErrTransition:         "task.transition_invalid",
	agents.ErrProviderInUse:      "model_provider.in_use",

	code.ErrEnvironmentPaused:    "environment.paused",
	code.ErrEnvironmentNotPaused: "environment.not_paused",
	code.ErrDeliveryNotWaiting:   "delivery.not_waiting",
	code.ErrRunActive:            "run.active",
	code.ErrNotManual:            "job.not_manual",

	repos.ErrTerraformEnvironments: "repository.terraform_environments",
}

// refuse is a field's error with a code and, when reason is set, a stable reason beside it.
func refuse(ctx context.Context, code, reason, message string) error {
	ext := map[string]any{"code": code}
	if reason != "" {
		ext["reason"] = reason
	}
	return &gqlerror.Error{Path: graphql.GetPath(ctx), Message: message, Extensions: ext}
}

// fail maps the domain's errors to a field's: kind names what wasn't found. Any other error is logged and answered as
// internal, with what failed and nothing of why.
func fail(ctx context.Context, err error, kind, what string) error {
	var verr *orgs.ValidationError
	var takenErr *code.TakenError
	var exceeded *limits.ExceededError
	switch {
	case errors.As(err, &verr):
		return refuse(ctx, badUserInput, verr.Code, verr.Message)
	case errors.As(err, &takenErr):
		return refuse(ctx, conflict, "annotation.taken", takenErr.Error())
	case errors.As(err, &exceeded):
		return refuse(ctx, conflict, "limit."+string(exceeded.Kind), exceeded.Error())
	case errors.Is(err, code.ErrAnnotationChanged):
		return refuse(ctx, conflict, "precondition.failed", "the annotation changed since you read it: read it again")
	case errors.Is(err, chats.ErrChanged), errors.Is(err, agents.ErrChanged), errors.Is(err, orgs.ErrChanged), errors.Is(err, auth.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "it changed since you read it: read it again")
	case errors.Is(err, auth.ErrForbidden):
		return refuse(ctx, forbidden, "", "you lack the permission this takes")
	case errors.Is(err, orgs.ErrPublicAccessForbidden):
		return refuse(ctx, forbidden, "public_access.forbidden", "this installation forbids public access: its administrator allows it in the Back-office")
	case errors.Is(err, orgs.ErrNotCleared):
		return refuse(ctx, conflict, "visibility.check_required",
			"making it public waits for a clean and current check of what it would publish: start one, and fix or dismiss what it finds")
	case errors.Is(err, orgs.ErrNotFound), errors.Is(err, repos.ErrNotFound):
		return refuse(ctx, notFound, kind+".not_found", "there is no such "+kind+", or you may not see it")
	case errors.Is(err, orgs.ErrNotMember):
		return refuse(ctx, notFound, "member.not_found", "you don't belong to this organization")
	}
	for domain, reason := range conflicts {
		if errors.Is(err, domain) {
			return refuse(ctx, conflict, reason, domain.Error())
		}
	}
	slog.ErrorContext(ctx, what+" failed", "error", err)
	return refuse(ctx, internal, "", what+" failed")
}

// parseID is id as a UUID, or a NOT_FOUND error for anything else: no object has such an ID.
func parseID(ctx context.Context, id, kind string) (uuid.UUID, error) {
	parsedID, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, refuse(ctx, notFound, kind+".not_found", "there is no such "+kind)
	}
	return parsedID, nil
}

// organization is o as the API shows it, its settings null where the service withheld them; its lazy fields resolve on
// their own.
func organization(o orgs.Organization) *Organization {
	out := &Organization{ID: o.ID.String(), Slug: o.Slug, Name: o.Name, CreatedAt: o.CreatedAt, Visibility: OrganizationVisibilityPrivate,
		Version: int(o.Version)}
	if o.Visibility == orgs.VisibilityPublic {
		out.Visibility = OrganizationVisibilityPublic
	}
	if !o.SettingsWithheld {
		roleID := o.MembershipRoleID.String()
		out.MembershipRoleID, out.AcceptsJoinRequests, out.Providers, out.IssueKey = &roleID, &o.AcceptsJoinRequests, o.Providers, &o.IssueKey
	}
	return out
}

// membership is the organization of m as the API shows it; its viewerPermissions field reads the viewer's own.
func membership(m orgs.Membership) *Organization {
	return organization(m.Organization)
}

// organizationVersion is the version of an organization a mutation expects, orgs.AnyVersion without one.
func organizationVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return orgs.AnyVersion, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the organization, from 1")
	}
	return int64(*expectedVersion), nil
}

func role(r orgs.Role) *Role {
	out := &Role{ID: r.ID.String(), Name: r.Name, Description: r.Description, Permissions: nonNil(r.Permissions), BuiltIn: r.BuiltIn}
	if r.OrgID != uuid.Nil {
		id := r.OrgID.String()
		out.OrganizationID = &id
	}
	return out
}

// roleInput is input as the domain takes it.
func roleInput(input RoleInput) orgs.RoleInput {
	in := orgs.RoleInput{Name: input.Name, Permissions: input.Permissions}
	if input.Description != nil {
		in.Description = *input.Description
	}
	return in
}

// changeGrant grants or revokes a role at the organization of a principal of kind, through change, and answers true
// when it did.
func (r *mutationResolver) changeGrant(ctx context.Context, organizationID, principalID, kind, roleID string,
	change func(ctx context.Context, v orgs.Viewer, orgID, principalID, roleID uuid.UUID) error, what string) (bool, error) {
	v, err := viewer(ctx)
	if err != nil {
		return false, err
	}
	role, err := parseID(ctx, roleID, "role")
	if err != nil {
		return false, err
	}
	return act(ctx, organizationID, principalID, kind, func(orgID, id uuid.UUID) error {
		return change(ctx, v.User, orgID, id, role)
	}, what)
}

func member(m orgs.Member) *Member {
	return &Member{UserID: m.UserID.String(), DisplayName: m.DisplayName, Username: optional(m.Username), JoinedAt: m.JoinedAt, Roles: mapAll(m.Roles, role)}
}

func invitation(i orgs.Invitation) *Invitation {
	return &Invitation{ID: i.ID.String(), OrganizationID: i.OrgID.String(), OrganizationSlug: i.OrgSlug, OrganizationName: i.OrgName,
		Email: i.Email, RoleID: i.RoleID.String(), RoleName: i.RoleName, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
}

func joinRequest(r orgs.JoinRequest) *JoinRequest {
	return &JoinRequest{ID: r.ID.String(), OrganizationID: r.OrgID.String(), OrganizationSlug: r.OrgSlug, OrganizationName: r.OrgName,
		UserID: r.UserID.String(), UserName: r.UserName, UserUsername: optional(r.UserUsername), Note: r.Note, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
}

// nonNil is s, or an empty slice for nil, so the API shows [] rather than null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// mapAll applies f to each of in.
func mapAll[In, Out any](in []In, f func(In) Out) []Out {
	out := make([]Out, 0, len(in))
	for _, each := range in {
		out = append(out, f(each))
	}
	return out
}

// settings is input as the domain takes it, or a NOT_FOUND error for a membership role no role has.
func settings(ctx context.Context, input OrganizationSettings) (orgs.Settings, error) {
	roleID, err := parseID(ctx, input.MembershipRoleID, "role")
	if err != nil {
		return orgs.Settings{}, err
	}
	out := orgs.Settings{Slug: input.Slug, Name: input.Name, MembershipRoleID: roleID,
		AcceptsJoinRequests: input.AcceptsJoinRequests, Providers: input.Providers}
	if input.IssueKey != nil {
		out.IssueKey = *input.IssueKey
	}
	return out, nil
}

// act runs an operation on an organization and one of its objects, both named by ID, and answers true when it did.
func act(ctx context.Context, orgID, id, kind string, op func(orgID, id uuid.UUID) error, what string) (bool, error) {
	org, err := parseID(ctx, orgID, "organization")
	if err != nil {
		return false, err
	}
	target, err := parseID(ctx, id, kind)
	if err != nil {
		return false, err
	}
	if err := op(org, target); err != nil {
		return false, fail(ctx, err, kind, what)
	}
	return true, nil
}

// resolveUser answers a viewer's field through read, for the signed-in viewer alone: User is only ever the viewer.
func resolveUser[T any](ctx context.Context, read func(context.Context, orgs.Viewer) (T, error), what string) (T, error) {
	var zero T
	v, err := viewer(ctx)
	if err != nil {
		return zero, err
	}
	out, err := read(ctx, v.User)
	if err != nil {
		return zero, fail(ctx, err, "organization", what)
	}
	return out, nil
}

// resolveOrg answers an organization's field through read, for the viewer.
func resolveOrg[T any](ctx context.Context, obj *Organization, read func(context.Context, orgs.Viewer, uuid.UUID) (T, error), what string) (T, error) {
	var zero T
	v, err := viewer(ctx)
	if err != nil {
		return zero, err
	}
	orgID, err := parseID(ctx, obj.ID, "organization")
	if err != nil {
		return zero, err
	}
	out, err := read(ctx, v.User, orgID)
	if err != nil {
		return zero, fail(ctx, err, "organization", what)
	}
	return out, nil
}

// followOrganizations sends each list of the viewer's organizations that lists sends, as the API shows it, until
// lists closes or ctx ends.
func followOrganizations(ctx context.Context, lists <-chan []orgs.Membership) <-chan []*Organization {
	out := make(chan []*Organization)
	go func() {
		defer close(out)
		for list := range lists {
			select {
			case out <- mapAll(list, membership):
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}
