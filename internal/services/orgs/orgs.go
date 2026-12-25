// Package orgs is the domain of organizations: creating one, its settings, its members, and the invitations and join
// requests that make members. It knows nothing of HTTP or PostgreSQL: adapters bring those through its port, Store,
// and every permission check goes through sign-in's authorizer
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/sign-in-and-organizations.mdx, "Organizations").
package orgs

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Lifetimes, the principals design's defaults.
const (
	// InvitationLifetime is how long an invitation waits for its invitee.
	InvitationLifetime = 7 * 24 * time.Hour
	// JoinRequestLifetime is how long a join request waits for a member manager.
	JoinRequestLifetime = 7 * 24 * time.Hour
)

// Organization is an organization: a slug for its URLs, a name, and its settings.
type Organization struct {
	ID   uuid.UUID
	Slug string
	Name string
	// MembershipRoleID is the role everyone who joins gets: Member by default.
	MembershipRoleID uuid.UUID
	// AcceptsJoinRequests lets users ask to join by slug; off, the organization answers like one that doesn't exist.
	AcceptsJoinRequests bool
	// Providers lists the identity providers its members may sign in with, or nil for all of the installation's;
	// an empty list is nil too.
	Providers []string
	// IssueKey starts its issues' identifiers, such as ACME in ACME-42.
	IssueKey  string
	CreatedAt time.Time
	// Visibility is whether anyone sees it, as Anonymous's grants say: VisibilityPublic while Anonymous holds Visitor
	// there, whatever the installation allows.
	Visibility Visibility
	// Version counts its changes, its visibility's among them: its ETag, which a deletion names.
	Version int64
	// SettingsWithheld says the viewer holds org.view there but not org.read, so Get left out the settings that only
	// org.read shows: MembershipRoleID, AcceptsJoinRequests, Providers and IssueKey.
	SettingsWithheld bool
}

// withoutSettings is o as a viewer with org.view alone sees it: its name, slug and visibility, without its settings.
func (o Organization) withoutSettings() Organization {
	return Organization{ID: o.ID, Slug: o.Slug, Name: o.Name, CreatedAt: o.CreatedAt, Visibility: o.Visibility, Version: o.Version,
		SettingsWithheld: true}
}

// Settings is what a manager changes about an organization.
type Settings struct {
	Slug                string
	Name                string
	MembershipRoleID    uuid.UUID
	AcceptsJoinRequests bool
	Providers           []string
	// IssueKey is the key its issues' identifiers start with; "" keeps it.
	IssueKey string
}

// Role is a role granted at an organization: one of the built-in ones, or a custom role the organization defined.
type Role struct {
	ID          uuid.UUID
	Name        string
	Description string
	Permissions []string
	BuiltIn     bool
	// OrgID is the organization a custom role belongs to; uuid.Nil for a built-in role, which every organization grants.
	OrgID uuid.UUID
	// HolderCount is how many principals (members, API keys, agents) hold it at the organization, as Roles lists it; 0
	// wherever else a role is read.
	HolderCount int
}

// RoleInput is what defines a custom role: a name, a description, and the permissions it holds, from
// RolePermissions.
type RoleInput struct {
	Name        string
	Description string
	Permissions []string
}

// RolePermissions lists the permissions a role granted at an organization may hold: the catalog's organization and
// repository permissions, as the built-in Owner holds both, each once.
func RolePermissions() []string {
	permissions := slices.Clone(auth.OrganizationPermissions)
	for _, p := range auth.RepositoryPermissions {
		if !slices.Contains(permissions, p) {
			permissions = append(permissions, p)
		}
	}
	return permissions
}

// PermissionLabel is a permission as people read it: the area of Cobranch it is about and what it lets its holder do.
type PermissionLabel struct {
	ID    string
	Group string
	Label string
}

// RolePermissionLabels labels every permission of RolePermissions, by area in the order the Console's role editor lists
// them, so a person ticks what a role may do rather than reading permission names. A test holds it to RolePermissions.
var RolePermissionLabels = []PermissionLabel{
	{ID: "org.view", Group: "Organization", Label: "See the organization"},
	{ID: "org.read", Group: "Organization", Label: "Read the organization"},
	{ID: "org.manage", Group: "Organization", Label: "Manage settings"},
	{ID: "org.members.manage", Group: "Organization", Label: "Manage members"},
	{ID: "org.grants.manage", Group: "Organization", Label: "Manage roles and who holds them"},
	{ID: "org.principals.manage", Group: "Organization", Label: "Manage API keys, agents and models"},
	{ID: "org.audit.read", Group: "Organization", Label: "Read the audit log"},
	{ID: "repos.create", Group: "Repositories", Label: "Create repositories"},
	{ID: "repo.read", Group: "Repositories", Label: "Read code"},
	{ID: "repo.push", Group: "Repositories", Label: "Push and create branches"},
	{ID: "repo.merge", Group: "Repositories", Label: "Merge"},
	{ID: "repo.bypass", Group: "Repositories", Label: "Bypass a branch's rules"},
	{ID: "repo.manage", Group: "Repositories", Label: "Manage repository settings"},
	{ID: "repo.mirrors.manage", Group: "Repositories", Label: "Manage mirrors"},
	{ID: "jobs.run", Group: "Repositories", Label: "Run jobs"},
	{ID: "delivery.run", Group: "Repositories", Label: "Deliver to environments"},
	{ID: "reviews.submit", Group: "Reviews", Label: "Review and approve"},
	{ID: "annotations.write", Group: "Reviews", Label: "Annotate commits"},
	{ID: "annotations.delete_any", Group: "Reviews", Label: "Delete anyone's annotations"},
	{ID: "messages.post", Group: "Reviews", Label: "Post in chats"},
	{ID: "messages.moderate", Group: "Reviews", Label: "Moderate chats"},
	{ID: "issues.read", Group: "Issues", Label: "Read issues"},
	{ID: "issues.write", Group: "Issues", Label: "Create and edit issues"},
	{ID: "issues.manage", Group: "Issues", Label: "Manage labels and delete issues"},
	{ID: "issues.import", Group: "Issues", Label: "Import issues in others' names"},
	{ID: "agents.assign", Group: "Agents", Label: "Ask agents"},
	{ID: "agents.create", Group: "Agents", Label: "Create agents"},
	{ID: "secrets.read", Group: "Secrets", Label: "Read secrets"},
	{ID: "secrets.manage", Group: "Secrets", Label: "Manage secrets"},
	{ID: "webhooks.manage", Group: "Webhooks", Label: "Manage webhooks"},
	{ID: "artifacts.create", Group: "Artifacts", Label: "Create artifacts"},
	{ID: "artifacts.list", Group: "Artifacts", Label: "List artifacts"},
	{ID: "artifacts.read", Group: "Artifacts", Label: "Read artifacts"},
	{ID: "artifacts.write", Group: "Artifacts", Label: "Edit artifacts"},
	{ID: "artifacts.manage", Group: "Artifacts", Label: "Share and delete artifacts"},
}

// ValidateRole checks a custom role's definition and returns it normalized: the name and description trimmed, the
// permissions sorted and deduplicated, and org.view among them when org.read is, since whoever reads the organization
// sees it.
func ValidateRole(in RoleInput) (RoleInput, error) {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	switch {
	case in.Name == "" || len(in.Name) > 50:
		return in, &ValidationError{Field: "name", Code: "role.name_invalid", Message: "a role's name is 1 to 50 characters"}
	case len(in.Description) > 500:
		return in, &ValidationError{Field: "description", Code: "role.description_invalid", Message: "a role's description is at most 500 characters"}
	case len(in.Permissions) == 0:
		return in, &ValidationError{Field: "permissions", Code: "role.permissions_invalid", Message: "a role holds at least one permission"}
	}
	rolePermissions := RolePermissions()
	for _, p := range in.Permissions {
		if !slices.Contains(rolePermissions, p) {
			return in, &ValidationError{Field: "permissions", Code: "role.permissions_invalid", Message: p + " is not a permission a role holds at an organization"}
		}
	}
	if slices.Contains(in.Permissions, PermRead) {
		in.Permissions = append(slices.Clone(in.Permissions), PermView)
	}
	in.Permissions = slices.Compact(slices.Sorted(slices.Values(in.Permissions)))
	return in, nil
}

// APIKeyLifetime is how long an API key's secret lasts unless its manager sets an end, or none.
const APIKeyLifetime = 365 * 24 * time.Hour

// APIKey is a principal of the organization that a script acts as, with the roles it holds there and the secrets
// that act as it: at most two live at once, so a rotation overlaps them.
type APIKey struct {
	ID        uuid.UUID
	OrgID     uuid.UUID
	Name      string
	CreatedBy uuid.UUID
	CreatedAt time.Time
	Roles     []Role
	Secrets   []Secret
}

// ConnectedApp is an app that acts in the organization as one of its members, who let it: their grant, whose OrgIDs
// name the organization alone when they picked organizations, and the member.
type ConnectedApp struct {
	Grant  auth.OAuthGrant
	Person auth.Principal
}

// LiveSecrets counts the key's secrets that act at now.
func (k APIKey) LiveSecrets(now time.Time) int {
	n := 0
	for _, s := range k.Secrets {
		if s.Live(now) {
			n++
		}
	}
	return n
}

// Secret is one of an API key's secrets, as the key's manager sees it: never the secret itself, which is shown once.
type Secret struct {
	ID uuid.UUID
	// Hint is the secret's last four characters.
	Hint      string
	CreatedAt time.Time
	// ExpiresAt is when the secret stops working; zero for one that never expires.
	ExpiresAt  time.Time
	LastUsedAt time.Time
	RevokedAt  time.Time
}

// Live reports whether the secret acts at now: not revoked and not expired.
func (s Secret) Live(now time.Time) bool {
	return s.RevokedAt.IsZero() && (s.ExpiresAt.IsZero() || now.Before(s.ExpiresAt))
}

// Expiry is when a secret should stop working: At, or never when Never; neither for the default, APIKeyLifetime.
type Expiry struct {
	At    time.Time
	Never bool
}

// Resolve gives the secret's end from now: zero for never; a ValidationError for an end that passed, or for never
// with an end.
func (e Expiry) Resolve(now time.Time) (time.Time, error) {
	switch {
	case e.Never && !e.At.IsZero():
		return time.Time{}, &ValidationError{Field: "expiresAt", Code: "api_key.expiry_invalid", Message: "a secret that never expires has no end"}
	case e.Never:
		return time.Time{}, nil
	case e.At.IsZero():
		return now.Add(APIKeyLifetime), nil
	case !e.At.After(now):
		return time.Time{}, &ValidationError{Field: "expiresAt", Code: "api_key.expiry_invalid", Message: "the end must be in the future"}
	}
	return e.At, nil
}

// APIKeyInput is what makes an API key: its name, the roles it holds at the organization, and its first secret's
// expiry.
type APIKeyInput struct {
	Name    string
	RoleIDs []uuid.UUID
	Expiry  Expiry
}

// ValidateAPIKey normalizes in, or refuses it: a name of 1 to 100 characters and at least one role.
func ValidateAPIKey(in APIKeyInput) (APIKeyInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return in, &ValidationError{Field: "name", Code: "api_key.name_invalid", Message: "a name is 1 to 100 characters"}
	}
	roles := slices.Clone(in.RoleIDs)
	slices.SortFunc(roles, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	in.RoleIDs = slices.Compact(roles)
	if len(in.RoleIDs) == 0 {
		return in, &ValidationError{Field: "roleIDs", Code: "api_key.roles_invalid", Message: "a key holds at least one role"}
	}
	return in, nil
}

// Member is a user who belongs to an organization, with the roles they hold there.
type Member struct {
	UserID      uuid.UUID
	DisplayName string
	// Username is their username.
	Username string
	// Email is an email of theirs, a verified one first, for a viewer who manages the organization's members; empty
	// for anyone else, and for a member who holds none.
	Email    string
	JoinedAt time.Time
	Roles    []Role
}

// State is where an invitation or a join request stands.
type State string

// The states. An invitation ends accepted, declined (by its invitee) or cancelled (by a manager); a join request
// approved or declined. Expired rows are deleted.
const (
	StatePending   State = "pending"
	StateAccepted  State = "accepted"
	StateDeclined  State = "declined"
	StateCancelled State = "cancelled"
	StateApproved  State = "approved"
)

// Invitation names an email; only a user who holds it, verified, accepts it.
type Invitation struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// OrgSlug and OrgName name the organization, for the invitee.
	OrgSlug, OrgName string
	Email            string
	RoleID           uuid.UUID
	// RoleName names the role, for whoever reads the invitation; empty once a custom role is gone.
	RoleName  string
	InvitedBy uuid.UUID
	State     State
	CreatedAt time.Time
	ExpiresAt time.Time
}

// JoinRequest is a user's request to join an organization, waiting for one of its member managers.
type JoinRequest struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// OrgSlug and OrgName name the organization, for the requester.
	OrgSlug, OrgName string
	UserID           uuid.UUID
	// UserName is the requester's display name, and UserUsername their username, for the managers.
	UserName     string
	UserUsername string
	Note         string
	State        State
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is an organization, member, invitation or request that isn't there, or one the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrSlugTaken is a slug another organization has or had.
	ErrSlugTaken = errors.New("another organization has this slug")
	// ErrChanged is an organization that changed since the version a deletion names.
	ErrChanged = errors.New("the organization changed since it was read")
	// ErrAlreadyMember is a user who already belongs to the organization.
	ErrAlreadyMember = errors.New("already a member")
	// ErrNotMember is a user who doesn't belong to the organization.
	ErrNotMember = errors.New("not a member")
	// ErrInvited is an email that already has a pending invitation to the organization.
	ErrInvited = errors.New("this email is already invited")
	// ErrRequested is a user who already asked to join the organization.
	ErrRequested = errors.New("already asked to join")
	// ErrLastOwner is the one Owner an organization has, who can't leave or be removed.
	ErrLastOwner = errors.New("the organization's last Owner can't leave")
	// ErrInviterGone is an invitation whose inviter no longer may add members, so it adds nobody.
	ErrInviterGone = errors.New("whoever invited you may no longer add members")
	// ErrNotOrganizationRole is a role that isn't granted at the organization: not built in, and not its own.
	ErrNotOrganizationRole = errors.New("not a role of this organization")
	// ErrRoleNameTaken is a name another role granted at the organization has.
	ErrRoleNameTaken = errors.New("another role here has this name")
	// ErrBuiltInRole is a built-in role, which nobody changes or deletes.
	ErrBuiltInRole = errors.New("a built-in role can't be changed")
	// ErrRoleInUse is a custom role somebody still holds, or that the organization gives everyone who joins.
	ErrRoleInUse = errors.New("the role is still granted, or is the membership role")
	// ErrAgentSeesOrganization is a change that would leave an agent without a role at its organization that reads it:
	// every agent sees its organization, so the conversations it is asked in stay readable to it.
	ErrAgentSeesOrganization = errors.New("an agent keeps a role that reads its organization")
	// ErrGranted is a role the member already holds.
	ErrGranted = errors.New("the member already holds this role")
	// ErrTwoSecrets is an API key that already holds two live secrets, the most a rotation overlaps.
	ErrTwoSecrets = errors.New("the key already holds two live secrets; revoke one first")
	// ErrLastKeyRole is the one role an API key holds at its organization, which stays: a key holds at least one.
	ErrLastKeyRole = errors.New("a key holds at least one role; grant another first, or delete the key")
)

// ValidationError is input the domain refuses, as sign-in's domain names it: the organizations', the repositories'
// and personal tokens' refusals are one type for the APIs to map.
type ValidationError = auth.ValidationError

// slugPattern is 2 to 39 lowercase letters, digits and single hyphens, neither first nor last.
var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ReservedSlugs are the Console's own paths, which no organization may take.
var ReservedSlugs = []string{
	"api", "auth", "graphql", "new", "settings", "sign-in", "sign-out", "sign-up", "join", "invitations", "me", "admin", "back-office",
	"about", "help", "docs", "static", "assets", "healthz", "readyz", "connect", "mcp", "authorize",
}

// ValidateSlug reports whether slug may name an organization.
func ValidateSlug(slug string) error {
	switch {
	case len(slug) < 2 || len(slug) > 39 || !slugPattern.MatchString(slug):
		return &ValidationError{Field: "slug", Code: "slug.invalid", Message: "a slug is 2 to 39 lowercase letters, digits and single hyphens"}
	case slices.Contains(ReservedSlugs, slug):
		return &ValidationError{Field: "slug", Code: "slug.reserved", Message: "this slug is one of the Console's own paths"}
	}
	return nil
}

// ValidateName reports whether name may name an organization.
func ValidateName(name string) error {
	if n := strings.TrimSpace(name); n == "" || len(n) > 100 {
		return &ValidationError{Field: "name", Code: "name.invalid", Message: "a name is 1 to 100 characters"}
	}
	return nil
}

// NewOrganization makes a new organization with slug and name, created at `at`, with the defaults every new one
// starts from: Member for everyone who joins, and join requests accepted. It refuses a slug or name the rules refuse.
func NewOrganization(slug, name string, at time.Time) (Organization, error) {
	name = strings.TrimSpace(name)
	if err := errors.Join(ValidateSlug(slug), ValidateName(name)); err != nil {
		return Organization{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Organization{}, fmt.Errorf("making an ID: %w", err)
	}
	return Organization{ID: id, Slug: slug, Name: name, MembershipRoleID: auth.RoleMember, AcceptsJoinRequests: true,
		IssueKey: DefaultIssueKey(slug), CreatedAt: at, Version: 1}, nil
}

// issueKeyPattern is 1 to 10 uppercase letters and digits, starting with a letter.
var issueKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}$`)

// ValidateIssueKey reports whether key may start an organization's issue identifiers.
func ValidateIssueKey(key string) error {
	if !issueKeyPattern.MatchString(key) {
		return &ValidationError{Field: "issueKey", Code: "issue_key.invalid", Message: "an issue key is 1 to 10 uppercase letters and digits, starting with a letter"}
	}
	return nil
}

// DefaultIssueKey is the issue key an organization of slug starts with: the letters of its slug's first word, at most
// five, uppercased, or ISSUE when it has none. The database's default_issue_key() is the same, for the organizations
// the database makes without one.
func DefaultIssueKey(slug string) string {
	word, _, _ := strings.Cut(slug, "-")
	key := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return -1
	}, word)
	if len(key) > 5 {
		key = key[:5]
	}
	if key == "" {
		return "ISSUE"
	}
	return key
}

// ValidateEmail reports whether email can be invited: something@somewhere, lowercase.
func ValidateEmail(email string) error {
	at := strings.LastIndex(email, "@")
	if at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n") || len(email) > 254 || email != strings.ToLower(email) {
		return &ValidationError{Field: "email", Code: "email.invalid", Message: "not an email address"}
	}
	return nil
}
