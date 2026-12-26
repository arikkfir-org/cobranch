package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"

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
	ViewerPermissions(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]string, error)
	Update(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64, settings orgs.Settings) (orgs.Organization, error)
	SetVisibility(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64, visibility orgs.Visibility) (orgs.Organization, error)
	Preview(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (auth.Preview, error)
	Installation(ctx context.Context) (orgs.Installation, error)
	Delete(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, version int64) error
	Roles(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Role, error)
	FollowRoles(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.Role, error)
	BuiltInRoles(ctx context.Context) ([]orgs.Role, error)
	CreateRole(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, in orgs.RoleInput) (orgs.Role, error)
	UpdateRole(ctx context.Context, v orgs.Viewer, orgID, roleID uuid.UUID, in orgs.RoleInput) (orgs.Role, error)
	DeleteRole(ctx context.Context, v orgs.Viewer, orgID, roleID uuid.UUID) error
	GrantRole(ctx context.Context, v orgs.Viewer, orgID, userID, roleID uuid.UUID) error
	RevokeRole(ctx context.Context, v orgs.Viewer, orgID, userID, roleID uuid.UUID) error
	Members(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Member, error)
	FollowMembers(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.Member, error)
	Invite(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, email string, roleID uuid.UUID) (orgs.Invitation, error)
	Invitations(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.Invitation, error)
	FollowInvitations(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.Invitation, error)
	CancelInvitation(ctx context.Context, v orgs.Viewer, orgID, id uuid.UUID) error
	MyInvitations(ctx context.Context, v orgs.Viewer) ([]orgs.Invitation, error)
	AcceptInvitation(ctx context.Context, v orgs.Viewer, id uuid.UUID) (orgs.Organization, error)
	DeclineInvitation(ctx context.Context, v orgs.Viewer, id uuid.UUID) error
	RequestToJoin(ctx context.Context, v orgs.Viewer, slug, note string) (orgs.JoinRequest, error)
	MyJoinRequests(ctx context.Context, v orgs.Viewer) ([]orgs.JoinRequest, error)
	JoinRequests(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.JoinRequest, error)
	FollowJoinRequests(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.JoinRequest, error)
	ApproveJoinRequest(ctx context.Context, v orgs.Viewer, orgID, id, roleID uuid.UUID) error
	DeclineJoinRequest(ctx context.Context, v orgs.Viewer, orgID, id uuid.UUID) error
	Leave(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) error
	RemoveMember(ctx context.Context, v orgs.Viewer, orgID, userID uuid.UUID) error
	APIKeys(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.APIKey, error)
	FollowAPIKeys(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.APIKey, error)
	ConnectedApps(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) ([]orgs.ConnectedApp, error)
	FollowConnectedApps(ctx context.Context, v orgs.Viewer, orgID uuid.UUID) (<-chan []orgs.ConnectedApp, error)
	CreateAPIKey(ctx context.Context, v orgs.Viewer, orgID uuid.UUID, in orgs.APIKeyInput) (orgs.APIKey, string, error)
	RotateAPIKey(ctx context.Context, v orgs.Viewer, orgID, keyID uuid.UUID, expiry orgs.Expiry) (orgs.APIKey, string, error)
	RevokeSecret(ctx context.Context, v orgs.Viewer, orgID, keyID, secretID uuid.UUID) error
	DeleteAPIKey(ctx context.Context, v orgs.Viewer, orgID, keyID uuid.UUID) error
	GrantKeyRole(ctx context.Context, v orgs.Viewer, orgID, keyID, roleID uuid.UUID) error
	RevokeKeyRole(ctx context.Context, v orgs.Viewer, orgID, keyID, roleID uuid.UUID) error
}

// apiError is an operation's refusal: the problem the response error handler writes, with its status, stable code
// and detail. An operation returns one instead of a typed response, so every refusal takes the same path.
type apiError struct {
	status       int
	code, detail string
	// retryAfterSeconds is when to try again, 0 when nothing says so.
	retryAfterSeconds int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.status, e.code, e.detail)
}

// refuse is an apiError.
func refuse(status int, code, detail string) error {
	return &apiError{status: status, code: code, detail: detail}
}

// errUnauthenticated refuses an operation that needs a signed-in viewer and has Anonymous.
var errUnauthenticated = refuse(http.StatusUnauthorized, "auth.unauthenticated", "Sign in first.")

// viewer returns who the request reads or acts for: who its credential signs in, or Anonymous when it has none and
// admit let it through as a visitor's, to an operation marked for visitors; errUnauthenticated for any other request
// with no credential.
func viewer(ctx context.Context) (orgs.Viewer, error) {
	v, ok := auth.Viewer(ctx)
	switch {
	case ok:
		return v.User, nil
	case auth.Visiting(ctx):
		return auth.User{Principal: auth.Anonymous}, nil
	}
	return orgs.Viewer{}, errUnauthenticated
}

// conflicts maps the domain's conflicts to their codes.
var conflicts = map[error]string{
	code.ErrArtifactKept:         "artifact.kept",
	code.ErrArtifactSize:         "artifact.size_mismatch",
	orgs.ErrSlugTaken:            "slug.taken",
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
	artifacts.ErrFileVersion:     "artifact.file_version",
	agents.ErrNameTaken:          "agent.name_taken",
	auth.ErrUsernameTaken:        "username.taken",
	agents.ErrBuiltIn:            "agent.built_in",
	agents.ErrDeclared:           "agent.declared",
	agents.ErrSeesOrganization:   "agent.sees_organization",
	agents.ErrEnded:              "task.ended",
	agents.ErrTransition:         "task.transition_invalid",
	agents.ErrProviderInUse:      "model_provider.in_use",
	code.ErrRunNotWaiting:        "run.not_waiting",
	code.ErrReviewOff:            "review.off",

	code.ErrEnvironmentPaused:    "environment.paused",
	code.ErrEnvironmentNotPaused: "environment.not_paused",
	code.ErrDeliveryNotWaiting:   "delivery.not_waiting",
	code.ErrDeliveryNotRendering: "delivery.not_rendering",
	code.ErrNotRunningTerraform:  "delivery.not_running_terraform",
	code.ErrNotCopyingImage:      "delivery.not_copying_image",
	code.ErrNotPublishingBucket:  "delivery.not_publishing_bucket",
	code.ErrNotRunningRelease:    "delivery.not_running_release",
	code.ErrRunActive:            "run.active",
	code.ErrNotManual:            "job.not_manual",

	repos.ErrTerraformEnvironments: "repository.terraform_environments",
}

// fail maps the domain's errors to problems: kind names what wasn't found. Any other error stays one, which the
// response error handler logs and answers as internal.
func fail(err error, kind string) error {
	var verr *orgs.ValidationError
	var takenErr *code.TakenError
	var exceeded *limits.ExceededError
	switch {
	case errors.As(err, &verr):
		return refuse(http.StatusBadRequest, verr.Code, verr.Message)
	case errors.As(err, &takenErr):
		return refuse(http.StatusConflict, "annotation.taken", takenErr.Error())
	case errors.As(err, &exceeded) && exceeded.Kind == limits.KindArtifactFile:
		return refuse(http.StatusRequestEntityTooLarge, "limit."+string(exceeded.Kind), exceeded.Error())
	case errors.As(err, &exceeded):
		return refuse(http.StatusConflict, "limit."+string(exceeded.Kind), exceeded.Error())
	case errors.Is(err, artifacts.ErrUploadInterrupted):
		return refuse(http.StatusRequestTimeout, "artifact.upload_interrupted", "The file stopped before its end: send it again, within 10 minutes.")
	case errors.Is(err, artifacts.ErrFilesBusy):
		return &apiError{status: http.StatusServiceUnavailable, code: "artifact.uploads_busy", detail: "The server takes no more files right now: try again in a few seconds.",
			retryAfterSeconds: 5}
	case errors.Is(err, code.ErrRenderTooLarge):
		return refuse(http.StatusRequestEntityTooLarge, "render.too_large", "A render is at most 16 MiB.")
	case errors.Is(err, code.ErrAnnotationChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The annotation changed since you read it: read it again.")
	case errors.Is(err, chats.ErrChanged), errors.Is(err, agents.ErrChanged), errors.Is(err, orgs.ErrChanged), errors.Is(err, auth.ErrChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "It changed since you read it: read it again.")
	case errors.Is(err, auth.ErrForbidden):
		return refuse(http.StatusForbidden, "auth.forbidden", "You lack the permission this takes.")
	case errors.Is(err, orgs.ErrPublicAccessForbidden):
		return refuse(http.StatusForbidden, "public_access.forbidden", "This installation forbids public access: its administrator allows it in the Back-office.")
	case errors.Is(err, orgs.ErrNotCleared):
		return refuse(http.StatusConflict, "visibility.check_required",
			"Making it public waits for a clean and current check of what it would publish: start one, and fix or dismiss what it finds.")
	case errors.Is(err, orgs.ErrNotFound), errors.Is(err, repos.ErrNotFound):
		return notFound(kind)
	case errors.Is(err, orgs.ErrNotMember):
		return refuse(http.StatusNotFound, "member.not_found", "You don't belong to this organization.")
	}
	for domain, code := range conflicts {
		if errors.Is(err, domain) {
			return refuse(http.StatusConflict, code, domain.Error())
		}
	}
	return err
}

// notFound refuses a request for what kind names as if it weren't there, as the authorizer answers whoever may not see
// it.
func notFound(kind string) error {
	return refuse(http.StatusNotFound, kind+".not_found", "There is no such "+kind+", or you may not see it.")
}

// organization is o as the API shows it, with what the viewer holds there, and without the settings the service
// withheld.
func organization(o orgs.Organization, permissions []string) Organization {
	out := Organization{Id: o.ID, Slug: o.Slug, Name: o.Name, CreatedAt: o.CreatedAt, Visibility: OrganizationVisibilityPrivate, Version: o.Version,
		ViewerPermissions: nonNil(permissions)}
	if o.Visibility == orgs.VisibilityPublic {
		out.Visibility = OrganizationVisibilityPublic
	}
	if o.SettingsWithheld {
		return out
	}
	out.MembershipRoleID, out.AcceptsJoinRequests, out.IssueKey = &o.MembershipRoleID, &o.AcceptsJoinRequests, &o.IssueKey
	if o.Providers != nil {
		out.Providers = &o.Providers
	}
	return out
}

// nonNil is s, or an empty slice for nil, so the API shows [] rather than null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func role(r orgs.Role) Role {
	out := Role{Id: r.ID, Name: r.Name, Description: r.Description, Permissions: nonNil(r.Permissions), BuiltIn: r.BuiltIn}
	if r.OrgID != uuid.Nil {
		out.OrgID = &r.OrgID
	}
	return out
}

func invitation(i orgs.Invitation) Invitation {
	return Invitation{Id: i.ID, OrgID: i.OrgID, OrgSlug: i.OrgSlug, OrgName: i.OrgName, Email: i.Email, RoleID: i.RoleID, RoleName: i.RoleName,
		CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
}

func joinRequest(r orgs.JoinRequest) JoinRequest {
	return JoinRequest{Id: r.ID, OrgID: r.OrgID, OrgSlug: r.OrgSlug, OrgName: r.OrgName, UserID: r.UserID, UserName: r.UserName,
		UserUsername: optional(r.UserUsername), Note: r.Note, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
}

// mapAll applies f to each of in.
func mapAll[In, Out any](in []In, f func(In) Out) []Out {
	out := make([]Out, 0, len(in))
	for _, each := range in {
		out = append(out, f(each))
	}
	return out
}

// withPermissions is org as the API shows it, with the viewer's permissions read.
func (a api) withPermissions(ctx context.Context, v orgs.Viewer, org orgs.Organization) (Organization, error) {
	permissions, err := a.orgs.ViewerPermissions(ctx, v, org.ID)
	if err != nil {
		return Organization{}, fail(err, "organization")
	}
	issuePermissions, err := a.issues.ViewerPermissions(ctx, v, org.ID)
	if err != nil {
		return Organization{}, fail(err, "organization")
	}
	apiOrganization := organization(org, permissions)
	apiOrganization.ViewerIssuePermissions = &issuePermissions
	return apiOrganization, nil
}

// org finds the organization the path names, for a viewer with org.view.
func (a api) org(ctx context.Context, v orgs.Viewer, slug string) (orgs.Organization, error) {
	org, err := a.orgs.Get(ctx, v, slug)
	if err != nil {
		return orgs.Organization{}, fail(err, "organization")
	}
	return org, nil
}

// ListMyOrganizations lists the viewer's organizations, each with the permissions they hold there; with If-None-Match
// and wait, it waits up to wait seconds for the list to change before it answers 304.
func (a api) ListMyOrganizations(ctx context.Context, req ListMyOrganizationsRequestObject) (ListMyOrganizationsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.Membership, error) {
		list, err := a.orgs.Memberships(ctx, v)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.Membership, error) {
		lists, err := a.orgs.FollowMemberships(ctx, v)
		return lists, fail(err, "organization")
	}, func(list []orgs.Membership) (ListMyOrganizationsResponseObject, bool, error) {
		return myOrganizations(list, req.Params.IfNoneMatch)
	})
}

// myOrganizations is list as ListMyOrganizations answers it: 304 while it is the one tag names, which it says.
func myOrganizations(list []orgs.Membership, tag *IfNoneMatch) (ListMyOrganizationsResponseObject, bool, error) {
	out := ListMyOrganizations200JSONResponse{}
	out.Body.Organizations = make([]Organization, 0, len(list))
	for _, m := range list {
		out.Body.Organizations = append(out.Body.Organizations, organization(m.Organization, m.Permissions))
	}
	return listAnswer("organizations", out.Body, tag,
		func(etag string) ListMyOrganizationsResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListMyOrganizationsResponseObject {
			return ListMyOrganizations304Response{Headers: ListMyOrganizations304ResponseHeaders{ETag: etag}}
		})
}

// CreateOrganization makes an organization with the viewer its first Owner.
func (a api) CreateOrganization(ctx context.Context, req CreateOrganizationRequestObject) (CreateOrganizationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.orgs.Create(ctx, v, req.Body.Slug, req.Body.Name)
	if err != nil {
		return nil, fail(err, "organization")
	}
	apiOrganization, err := a.withPermissions(ctx, v, org)
	if err != nil {
		return nil, err
	}
	return CreateOrganization201JSONResponse(apiOrganization), nil
}

// GetOrganization answers the organization the slug names.
func (a api) GetOrganization(ctx context.Context, req GetOrganizationRequestObject) (GetOrganizationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	apiOrganization, err := a.withPermissions(ctx, v, org)
	if err != nil {
		return nil, err
	}
	tag, err := versionTag(org.Version, apiOrganization)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetOrganization304Response{Headers: GetOrganization304ResponseHeaders{ETag: tag}}, nil
	}
	return GetOrganization200JSONResponse{Body: apiOrganization, Headers: GetOrganization200ResponseHeaders{ETag: tag}}, nil
}

// UpdateOrganization changes what the body names and keeps the rest.
func (a api) UpdateOrganization(ctx context.Context, req UpdateOrganizationRequestObject) (UpdateOrganizationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	settings := orgs.Settings{Slug: org.Slug, Name: org.Name, MembershipRoleID: org.MembershipRoleID, AcceptsJoinRequests: org.AcceptsJoinRequests, Providers: org.Providers}
	b := req.Body
	if b.Slug != nil {
		settings.Slug = *b.Slug
	}
	if b.Name != nil {
		settings.Name = *b.Name
	}
	if b.MembershipRoleID != nil {
		settings.MembershipRoleID = *b.MembershipRoleID
	}
	if b.AcceptsJoinRequests != nil {
		settings.AcceptsJoinRequests = *b.AcceptsJoinRequests
	}
	if b.Providers != nil {
		settings.Providers = *b.Providers
		if len(settings.Providers) == 0 {
			settings.Providers = nil
		}
	}
	if b.IssueKey != nil {
		settings.IssueKey = *b.IssueKey
	}
	match, err := versionMatch(req.Params.IfMatch, orgs.AnyVersion)
	if err != nil {
		return nil, err
	}
	updatedOrganization, err := a.orgs.Update(ctx, v, org.ID, match, settings)
	if err != nil {
		return nil, fail(err, "organization")
	}
	apiOrganization, err := a.withPermissions(ctx, v, updatedOrganization)
	if err != nil {
		return nil, err
	}
	tag, err := versionTag(updatedOrganization.Version, apiOrganization)
	if err != nil {
		return nil, err
	}
	return UpdateOrganization200JSONResponse{Body: apiOrganization, Headers: UpdateOrganization200ResponseHeaders{ETag: tag}}, nil
}

// DeleteOrganization deletes the organization, at the version If-Match names, with everything it holds.
func (a api) DeleteOrganization(ctx context.Context, req DeleteOrganizationRequestObject) (DeleteOrganizationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, orgs.AnyVersion)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.Delete(ctx, v, org.ID, match); err != nil {
		return nil, fail(err, "organization")
	}
	return DeleteOrganization204Response{}, nil
}

// Deprecated routes announce their end with these headers (RFC 9745 and RFC 8594): /roles went when roles became
// an organization's, and goes two minor releases later.
const (
	rolesDeprecation = "@1793404800" // 2026-10-31
	rolesSunset      = "Sun, 31 Jan 2027 00:00:00 GMT"
)

// ListBuiltInRoles lists the built-in organization roles: deprecated, the organization's roles list them all.
func (a api) ListBuiltInRoles(ctx context.Context, req ListBuiltInRolesRequestObject) (ListBuiltInRolesResponseObject, error) {
	if _, err := viewer(ctx); err != nil {
		return nil, err
	}
	if !req.Params.Scope.Valid() {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "Roles are listed at scope organization.")
	}
	roles, err := a.orgs.BuiltInRoles(ctx)
	if err != nil {
		return nil, fail(err, "role")
	}
	deprecation, sunset := rolesDeprecation, rolesSunset
	out := ListBuiltInRoles200JSONResponse{Headers: ListBuiltInRoles200ResponseHeaders{Deprecation: &deprecation, Sunset: &sunset}}
	out.Body.Roles = mapAll(roles, role)
	return out, nil
}

// ListPermissions lists the permissions a role at a scope may hold.
func (a api) ListPermissions(ctx context.Context, req ListPermissionsRequestObject) (ListPermissionsResponseObject, error) {
	if _, err := viewer(ctx); err != nil {
		return nil, err
	}
	if !req.Params.Scope.Valid() {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "Permissions are listed at scope organization.")
	}
	return ListPermissions200JSONResponse{Permissions: orgs.RolePermissions(), Labels: mapAll(orgs.RolePermissionLabels, func(p orgs.PermissionLabel) PermissionLabel {
		return PermissionLabel{Id: p.ID, Group: p.Group, Label: p.Label}
	})}, nil
}

// ListRoles lists the roles the organization grants, each with how many hold it; with If-None-Match and wait, it waits
// up to wait seconds for the list to change before it answers 304.
func (a api) ListRoles(ctx context.Context, req ListRolesRequestObject) (ListRolesResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.Role, error) {
		list, err := a.orgs.Roles(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.Role, error) {
		lists, err := a.orgs.FollowRoles(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []orgs.Role) (ListRolesResponseObject, bool, error) {
		out := ListRoles200JSONResponse{}
		out.Body.Roles = mapAll(list, func(r orgs.Role) Role {
			apiRole := role(r)
			apiRole.HolderCount = &r.HolderCount
			return apiRole
		})
		return listAnswer("roles", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListRolesResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListRolesResponseObject {
				return ListRoles304Response{Headers: ListRoles304ResponseHeaders{ETag: etag}}
			})
	})
}

// CreateRole defines a custom role.
func (a api) CreateRole(ctx context.Context, req CreateRoleRequestObject) (CreateRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	in := orgs.RoleInput{Name: req.Body.Name, Permissions: req.Body.Permissions}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	r, err := a.orgs.CreateRole(ctx, v, org.ID, in)
	if err != nil {
		return nil, fail(err, "role")
	}
	return CreateRole201JSONResponse(role(r)), nil
}

// UpdateRole changes what the body names about a custom role and keeps the rest.
func (a api) UpdateRole(ctx context.Context, req UpdateRoleRequestObject) (UpdateRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	roles, err := a.orgs.Roles(ctx, v, org.ID)
	if err != nil {
		return nil, fail(err, "organization")
	}
	i := slices.IndexFunc(roles, func(r orgs.Role) bool { return r.ID == req.RoleID })
	if i < 0 {
		return nil, fail(orgs.ErrNotFound, "role")
	}
	in := orgs.RoleInput{Name: roles[i].Name, Description: roles[i].Description, Permissions: roles[i].Permissions}
	if req.Body.Name != nil {
		in.Name = *req.Body.Name
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	if req.Body.Permissions != nil {
		in.Permissions = *req.Body.Permissions
	}
	r, err := a.orgs.UpdateRole(ctx, v, org.ID, req.RoleID, in)
	if err != nil {
		return nil, fail(err, "role")
	}
	return UpdateRole200JSONResponse(role(r)), nil
}

// DeleteRole deletes a custom role nobody holds.
func (a api) DeleteRole(ctx context.Context, req DeleteRoleRequestObject) (DeleteRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.DeleteRole(ctx, v, org.ID, req.RoleID); err != nil {
		return nil, fail(err, "role")
	}
	return DeleteRole204Response{}, nil
}

// GrantRole gives a member a role.
func (a api) GrantRole(ctx context.Context, req GrantRoleRequestObject) (GrantRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.GrantRole(ctx, v, org.ID, req.UserID, req.Body.RoleID); err != nil {
		return nil, fail(err, "member")
	}
	return GrantRole204Response{}, nil
}

// RevokeRole takes a role from a member.
func (a api) RevokeRole(ctx context.Context, req RevokeRoleRequestObject) (RevokeRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.RevokeRole(ctx, v, org.ID, req.UserID, req.RoleID); err != nil {
		return nil, fail(err, "grant")
	}
	return RevokeRole204Response{}, nil
}

// ListMembers lists the organization's members with their roles; with If-None-Match and wait, it waits up to wait
// seconds for the list to change before it answers 304.
func (a api) ListMembers(ctx context.Context, req ListMembersRequestObject) (ListMembersResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.Member, error) {
		list, err := a.orgs.Members(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.Member, error) {
		lists, err := a.orgs.FollowMembers(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []orgs.Member) (ListMembersResponseObject, bool, error) {
		out := ListMembers200JSONResponse{}
		out.Body.Members = mapAll(list, func(m orgs.Member) Member {
			apiMember := Member{UserID: m.UserID, DisplayName: m.DisplayName, Username: optional(m.Username), JoinedAt: m.JoinedAt, Roles: mapAll(m.Roles, role)}
			if m.Email != "" {
				apiMember.Email = &m.Email
			}
			return apiMember
		})
		return listAnswer("members", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListMembersResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListMembersResponseObject {
				return ListMembers304Response{Headers: ListMembers304ResponseHeaders{ETag: etag}}
			})
	})
}

// RemoveMember drops a member.
func (a api) RemoveMember(ctx context.Context, req RemoveMemberRequestObject) (RemoveMemberResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.RemoveMember(ctx, v, org.ID, req.UserID); err != nil {
		return nil, fail(err, "member")
	}
	return RemoveMember204Response{}, nil
}

// LeaveOrganization drops the viewer from the organization.
func (a api) LeaveOrganization(ctx context.Context, req LeaveOrganizationRequestObject) (LeaveOrganizationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.Leave(ctx, v, org.ID); err != nil {
		return nil, fail(err, "organization")
	}
	return LeaveOrganization204Response{}, nil
}

// ListInvitations lists the organization's pending invitations; with If-None-Match and wait, it waits up to wait
// seconds for the list to change before it answers 304.
func (a api) ListInvitations(ctx context.Context, req ListInvitationsRequestObject) (ListInvitationsResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.Invitation, error) {
		list, err := a.orgs.Invitations(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.Invitation, error) {
		lists, err := a.orgs.FollowInvitations(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []orgs.Invitation) (ListInvitationsResponseObject, bool, error) {
		out := ListInvitations200JSONResponse{}
		out.Body.Invitations = mapAll(list, invitation)
		return listAnswer("invitations", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListInvitationsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListInvitationsResponseObject {
				return ListInvitations304Response{Headers: ListInvitations304ResponseHeaders{ETag: etag}}
			})
	})
}

// Invite invites an email to the organization.
func (a api) Invite(ctx context.Context, req InviteRequestObject) (InviteResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	inv, err := a.orgs.Invite(ctx, v, org.ID, req.Body.Email, deref(req.Body.RoleID))
	if err != nil {
		return nil, fail(err, "organization")
	}
	return Invite201JSONResponse(invitation(inv)), nil
}

// deref is *p, or T's zero value (uuid.Nil, 0) for nil.
func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// CancelInvitation ends an invitation that waits.
func (a api) CancelInvitation(ctx context.Context, req CancelInvitationRequestObject) (CancelInvitationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.CancelInvitation(ctx, v, org.ID, req.Id); err != nil {
		return nil, fail(err, "invitation")
	}
	return CancelInvitation204Response{}, nil
}

// ListMyInvitations lists the invitations waiting for the viewer.
func (a api) ListMyInvitations(ctx context.Context, _ ListMyInvitationsRequestObject) (ListMyInvitationsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	list, err := a.orgs.MyInvitations(ctx, v)
	if err != nil {
		return nil, fail(err, "invitation")
	}
	return ListMyInvitations200JSONResponse{Invitations: mapAll(list, invitation)}, nil
}

// AcceptInvitation joins an organization through an invitation.
func (a api) AcceptInvitation(ctx context.Context, req AcceptInvitationRequestObject) (AcceptInvitationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.orgs.AcceptInvitation(ctx, v, req.Id)
	if err != nil {
		return nil, fail(err, "invitation")
	}
	apiOrganization, err := a.withPermissions(ctx, v, org)
	if err != nil {
		return nil, err
	}
	return AcceptInvitation200JSONResponse(apiOrganization), nil
}

// DeclineInvitation declines an invitation.
func (a api) DeclineInvitation(ctx context.Context, req DeclineInvitationRequestObject) (DeclineInvitationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.DeclineInvitation(ctx, v, req.Id); err != nil {
		return nil, fail(err, "invitation")
	}
	return DeclineInvitation204Response{}, nil
}

// ListMyJoinRequests lists the viewer's requests that wait.
func (a api) ListMyJoinRequests(ctx context.Context, _ ListMyJoinRequestsRequestObject) (ListMyJoinRequestsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	list, err := a.orgs.MyJoinRequests(ctx, v)
	if err != nil {
		return nil, fail(err, "join_request")
	}
	return ListMyJoinRequests200JSONResponse{JoinRequests: mapAll(list, joinRequest)}, nil
}

// RequestToJoin asks to join the organization the slug names.
func (a api) RequestToJoin(ctx context.Context, req RequestToJoinRequestObject) (RequestToJoinResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	note := ""
	if req.Body != nil && req.Body.Note != nil {
		note = *req.Body.Note
	}
	r, err := a.orgs.RequestToJoin(ctx, v, req.Org, note)
	if err != nil {
		return nil, fail(err, "organization")
	}
	return RequestToJoin201JSONResponse(joinRequest(r)), nil
}

// ListJoinRequests lists the organization's pending requests to join; with If-None-Match and wait, it waits up to wait
// seconds for the list to change before it answers 304.
func (a api) ListJoinRequests(ctx context.Context, req ListJoinRequestsRequestObject) (ListJoinRequestsResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.JoinRequest, error) {
		list, err := a.orgs.JoinRequests(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.JoinRequest, error) {
		lists, err := a.orgs.FollowJoinRequests(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []orgs.JoinRequest) (ListJoinRequestsResponseObject, bool, error) {
		out := ListJoinRequests200JSONResponse{}
		out.Body.JoinRequests = mapAll(list, joinRequest)
		return listAnswer("join_requests", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListJoinRequestsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListJoinRequestsResponseObject {
				return ListJoinRequests304Response{Headers: ListJoinRequests304ResponseHeaders{ETag: etag}}
			})
	})
}

// ApproveJoinRequest makes the requester a member.
func (a api) ApproveJoinRequest(ctx context.Context, req ApproveJoinRequestRequestObject) (ApproveJoinRequestResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	var roleID uuid.UUID
	if req.Body != nil {
		roleID = deref(req.Body.RoleID)
	}
	if err := a.orgs.ApproveJoinRequest(ctx, v, org.ID, req.Id, roleID); err != nil {
		return nil, fail(err, "join_request")
	}
	return ApproveJoinRequest204Response{}, nil
}

// DeclineJoinRequest declines a request that waits.
func (a api) DeclineJoinRequest(ctx context.Context, req DeclineJoinRequestRequestObject) (DeclineJoinRequestResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.orgs.DeclineJoinRequest(ctx, v, org.ID, req.Id); err != nil {
		return nil, fail(err, "join_request")
	}
	return DeclineJoinRequest204Response{}, nil
}
