// Package orgstest holds a fake of the organizations domain's port, for the tests of its service and of the adapters
// that serve it: a Store in memory that also answers the authorizer's reads, with the built-in organization roles.
package orgstest

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
)

// The built-in organization roles, as migration 2 writes them.
var (
	Owner  = orgs.Role{ID: auth.RoleOwner, Name: "Owner", BuiltIn: true, Permissions: orgs.RolePermissions()}
	Member = orgs.Role{ID: auth.RoleMember, Name: "Member", BuiltIn: true, Permissions: []string{"org.view", "org.read", "repos.create", "agents.create", "agents.assign"}}
	Guest  = orgs.Role{ID: auth.RoleGuest, Name: "Guest", BuiltIn: true, Permissions: []string{"org.view", "org.read"}}
	// Manager is a custom role for tests: it manages members but holds no grants.
	Manager = orgs.Role{ID: uuid.MustParse("00000000-0000-7000-8000-000000000f01"), Name: "Manager", Permissions: []string{"org.view", "org.read", "org.members.manage"}}
	// The built-in repository roles, as migration 2 writes them.
	Reader     = orgs.Role{ID: auth.RoleReader, Name: "Reader", BuiltIn: true, Permissions: []string{"issues.read", "repo.read"}}
	Developer  = orgs.Role{ID: auth.RoleDeveloper, Name: "Developer", BuiltIn: true, Permissions: []string{"annotations.write", "artifacts.create", "delivery.run", "issues.read", "issues.write", "jobs.run", "messages.post", "repo.merge", "repo.push", "repo.read", "reviews.submit"}}
	Maintainer = orgs.Role{ID: auth.RoleMaintainer, Name: "Maintainer", BuiltIn: true, Permissions: auth.RepositoryPermissions}
	Automation = orgs.Role{ID: auth.RoleAutomation, Name: "Automation", BuiltIn: true, Permissions: []string{"annotations.write", "messages.post", "repo.read", "reviews.submit"}}
	// SecretReader is the built-in role migration 30 writes.
	SecretReader = orgs.Role{ID: auth.RoleSecretReader, Name: "Secret reader", BuiltIn: true, Permissions: []string{"secrets.read"}}
	// The built-in artifact roles migration 49 writes.
	ArtifactViewer = orgs.Role{ID: auth.RoleArtifactViewer, Name: "Artifact viewer", BuiltIn: true, Permissions: []string{"artifacts.read"}}
	ArtifactEditor = orgs.Role{ID: auth.RoleArtifactEditor, Name: "Artifact editor", BuiltIn: true, Permissions: []string{"artifacts.read", "artifacts.write"}}
	ArtifactOwner  = orgs.Role{ID: auth.RoleArtifactOwner, Name: "Artifact owner", BuiltIn: true, Permissions: []string{"artifacts.manage", "artifacts.read", "artifacts.write"}}
	// ArtifactLister is the built-in role migration 55 writes.
	ArtifactLister = orgs.Role{ID: auth.RoleArtifactLister, Name: "Artifact lister", BuiltIn: true, Permissions: []string{"artifacts.list"}}
	// The built-in issue roles migration 185 writes.
	IssueReader = orgs.Role{ID: auth.RoleIssueReader, Name: "Issue reader", BuiltIn: true, Permissions: []string{"issues.read"}}
	IssueEditor = orgs.Role{ID: auth.RoleIssueEditor, Name: "Issue editor", BuiltIn: true, Permissions: []string{"issues.read", "issues.write"}}
	// The roles Anonymous holds, which migration 94 writes: at a public organization and on a public repository.
	Visitor      = orgs.Role{ID: auth.RoleVisitor, Name: "Visitor", BuiltIn: true, Permissions: []string{"org.view"}}
	PublicReader = orgs.Role{ID: auth.RolePublicReader, Name: "Public reader", BuiltIn: true, Permissions: []string{"issues.read", "repo.read"}}
	// The installation's roles, which the authorizer reads too.
	installationAdmin = orgs.Role{ID: auth.RoleInstallationAdmin, Name: "Installation admin", BuiltIn: true, Permissions: auth.InstallationPermissions}
	installationUser  = orgs.Role{ID: auth.RoleInstallationUser, Name: "Installation user", BuiltIn: true, Permissions: []string{"orgs.create"}}
)

// Grant is a role a principal holds at a scope.
type Grant struct {
	Principal uuid.UUID
	Role      uuid.UUID
	Scope     auth.Scope
	ScopeID   uuid.UUID
}

// Store is an orgs.Store and auth.Grants in memory. Fail, when set, fails every write.
type Store struct {
	Orgs        map[uuid.UUID]orgs.Organization
	Slugs       map[string]uuid.UUID
	Memberships map[uuid.UUID][]uuid.UUID // org → users
	Names       map[uuid.UUID]string      // user → display name
	Usernames   map[uuid.UUID]string      // user or agent → username
	AgentOrgs   map[uuid.UUID]uuid.UUID   // agent → its organization
	Emails      map[uuid.UUID][]string    // user → verified emails
	Grants      []Grant
	Invites     map[uuid.UUID]orgs.Invitation
	Reqs        map[uuid.UUID]orgs.JoinRequest
	// StartProblems are what the controller can't start, oldest first: AllStartProblems' answer.
	StartProblems []admin.StartProblem
	// RoleList holds the organization roles, Roles' answer; installation holds the installation's, issue the roles held
	// on one issue, and anonymous the roles Anonymous holds, which no list names.
	RoleList     []orgs.Role
	installation []orgs.Role
	issue        []orgs.Role
	anonymous    []orgs.Role
	// RepositoryRoles holds the built-in repository roles; Repos maps each repository to its organization, so the
	// authorizer's reads at a repository see the roles at its organization too.
	RepositoryRoles []orgs.Role
	Repos           map[uuid.UUID]uuid.UUID
	// Secrets maps each secret to its organization and its repository (uuid.Nil for the organization's own), so the
	// authorizer's reads at a secret see the grants on both.
	Secrets map[uuid.UUID][2]uuid.UUID
	// Artifacts maps each artifact to where it lives, whose it is and its audiences, so the authorizer's reads at an
	// artifact see the grants on it, on its owner, on its repository and at its organization, and what its audiences
	// give.
	Artifacts map[uuid.UUID]ArtifactScope
	// OpenOn, when set, lists the issues an artifact is open on: whoever reads such an issue reads the artifact.
	OpenOn func(artifactID uuid.UUID) []uuid.UUID
	// IssueAt, when set, finds where an issue is, so the authorizer's reads at an issue see the grants on it, on its
	// repository and at its organization; false for one that isn't there.
	IssueAt func(issueID uuid.UUID) (IssueScope, bool)
	// Keys are the API keys by ID; Hashes the hash of each secret, by secret ID, so a test can tell what was kept.
	Keys   map[uuid.UUID]orgs.APIKey
	Hashes map[uuid.UUID][]byte
	// Apps are the apps that act in each organization, as ConnectedApps answers them.
	Apps   map[uuid.UUID][]orgs.ConnectedApp
	Events []string
	// Entered records each entry into an organization from the Back-office.
	Entered []Entry
	// Installation is the settings the Back-office changes, Version 1 at first.
	Installation admin.StoredSettings
	// Limits are each organization's own limits, and GitData the bytes it stores.
	Limits  map[uuid.UUID]admin.OwnLimits
	GitData map[uuid.UUID]int64
	// Providers are the identity providers the Back-office added, by ID.
	Providers map[string]auth.StoredProvider
	// CreatedBy maps each organization a user created for themselves to that user, against whom it counts.
	CreatedBy map[uuid.UUID]uuid.UUID
	// Deleting holds the organizations being deleted, out of Orgs, until Purge; TornDown the ones whose environments'
	// teardowns ended, which Purgeable answers whenever they were deleted.
	Deleting map[uuid.UUID]Deleting
	TornDown map[uuid.UUID]bool
	Fail     error
}

// Deleting is an organization being deleted: when, by whom, and how many of its environments live still.
type Deleting struct {
	Org              orgs.Organization
	By               uuid.UUID
	At               time.Time
	LiveEnvironments int64
}

// ArtifactScope is where an artifact lives, the repository it is attached to (uuid.Nil for none), whose it is, and how
// far its audiences reach it: "none", "view" or "edit", and its public one "none" or "view".
type ArtifactScope struct {
	OrgID, RepoID, OwnerID                             uuid.UUID
	RepositoryAccess, OrganizationAccess, PublicAccess string
}

// IssueScope is where an issue is: its organization and its repository, uuid.Nil for none.
type IssueScope struct {
	OrgID, RepoID uuid.UUID
}

// Entry is an administrator's entry into an organization, with its reason.
type Entry struct {
	Org, User uuid.UUID
	Reason    string
}

// NewStore returns an empty Store with the built-in roles and Manager.
func NewStore() *Store {
	return &Store{
		Orgs: map[uuid.UUID]orgs.Organization{}, Slugs: map[string]uuid.UUID{}, Memberships: map[uuid.UUID][]uuid.UUID{},
		Names: map[uuid.UUID]string{}, Usernames: map[uuid.UUID]string{}, AgentOrgs: map[uuid.UUID]uuid.UUID{}, Emails: map[uuid.UUID][]string{}, Invites: map[uuid.UUID]orgs.Invitation{},
		Reqs: map[uuid.UUID]orgs.JoinRequest{}, RoleList: []orgs.Role{Owner, Member, Guest, Manager},
		installation: []orgs.Role{installationAdmin, installationUser}, issue: []orgs.Role{IssueReader, IssueEditor}, anonymous: []orgs.Role{Visitor, PublicReader}, RepositoryRoles: []orgs.Role{Reader, Developer, Maintainer, Automation, SecretReader,
			ArtifactViewer, ArtifactEditor, ArtifactOwner, ArtifactLister},
		Repos: map[uuid.UUID]uuid.UUID{}, Secrets: map[uuid.UUID][2]uuid.UUID{}, Artifacts: map[uuid.UUID]ArtifactScope{},
		Keys: map[uuid.UUID]orgs.APIKey{}, Hashes: map[uuid.UUID][]byte{},
		Installation: admin.StoredSettings{InstallationSettings: auth.InstallationSettings{Version: 1}},
		Limits:       map[uuid.UUID]admin.OwnLimits{}, GitData: map[uuid.UUID]int64{}, Providers: map[string]auth.StoredProvider{},
		CreatedBy: map[uuid.UUID]uuid.UUID{}, Deleting: map[uuid.UUID]Deleting{}, TornDown: map[uuid.UUID]bool{},
	}
}

// AddUser registers a user's display name and verified emails, with the username sign-up suggests from the first
// email, if any.
func (s *Store) AddUser(id uuid.UUID, name string, emails ...string) {
	s.Names[id], s.Emails[id] = name, emails
	if len(emails) > 0 {
		local, _, _ := strings.Cut(emails[0], "@")
		s.Usernames[id] = auth.SuggestUsername(local, auth.MaxUsernameLength)
	}
}

// AddAgent registers an agent of organization orgID, with its display name and username.
func (s *Store) AddAgent(id, orgID uuid.UUID, name, username string) {
	s.Names[id], s.Usernames[id], s.AgentOrgs[id] = name, username, orgID
}

// PrincipalNamed finds the user or the agent that holds username, or orgs.ErrNotFound.
func (s *Store) PrincipalNamed(_ context.Context, username string) (auth.Principal, error) {
	if s.Fail != nil {
		return auth.Principal{}, s.Fail
	}
	for id, held := range s.Usernames {
		if held != username {
			continue
		}
		kind := auth.KindUser
		if _, isAgent := s.AgentOrgs[id]; isAgent {
			kind = auth.KindAgent
		}
		return auth.Principal{ID: id, Kind: kind, DisplayName: s.Names[id], Username: held}, nil
	}
	return auth.Principal{}, orgs.ErrNotFound
}

// Grant gives principal role at scope.
func (s *Store) Grant(principal, role uuid.UUID, scope auth.Scope, scopeID uuid.UUID) {
	g := Grant{Principal: principal, Role: role, Scope: scope, ScopeID: scopeID}
	if !slices.Contains(s.Grants, g) {
		s.Grants = append(s.Grants, g)
	}
}

// AddMember makes user a member of org holding role.
func (s *Store) AddMember(org, user, role uuid.UUID) {
	s.Memberships[org] = append(s.Memberships[org], user)
	s.Grant(user, role, auth.ScopeOrganization, org)
}

func (s *Store) role(id uuid.UUID) (orgs.Role, bool) {
	for _, r := range slices.Concat(s.RoleList, s.installation, s.issue, s.anonymous, s.RepositoryRoles) {
		if r.ID == id {
			return r, true
		}
	}
	return orgs.Role{}, false
}

// Permissions lists what principal's roles hold at the scope: at a repository, those of its grants there and of its
// roles at the repository's organization, kept to the repository's own.
func (s *Store) Permissions(ctx context.Context, principal uuid.UUID, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	out := s.heldPermissions(principal, scope, scopeID)
	switch scope {
	case auth.ScopeRepository:
		out = slices.DeleteFunc(append(out, s.heldPermissions(principal, auth.ScopeOrganization, s.Repos[scopeID])...), func(p string) bool {
			return !slices.Contains(auth.RepositoryPermissions, p)
		})
	case auth.ScopeSecret:
		at := s.Secrets[scopeID]
		out = append(out, s.heldPermissions(principal, auth.ScopeOrganization, at[0])...)
		if at[1] != uuid.Nil {
			out = append(out, s.heldPermissions(principal, auth.ScopeRepository, at[1])...)
		}
		out = slices.DeleteFunc(out, func(p string) bool { return !slices.Contains(auth.SecretPermissions, p) })
	case auth.ScopeArtifact:
		out = slices.DeleteFunc(append(append(out, s.artifactHeld(principal, s.Artifacts[scopeID])...), s.openHeld(ctx, principal, scopeID)...), func(p string) bool {
			return !slices.Contains(auth.ArtifactPermissions, p)
		})
	case auth.ScopeIssue:
		at, ok := s.issueAt(scopeID)
		if !ok {
			return nil, nil
		}
		out = append(out, s.heldPermissions(principal, auth.ScopeOrganization, at.OrgID)...)
		if at.RepoID != uuid.Nil {
			out = append(out, s.heldPermissions(principal, auth.ScopeRepository, at.RepoID)...)
		}
		out = slices.DeleteFunc(out, func(p string) bool { return !slices.Contains(auth.IssuePermissions, p) })
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// artifactHeld lists what principal holds on an artifact at a besides its grants on it: those of its grants on the
// repository it is attached to and at its organization, whose grants reach one of no repository only while it is
// shared with the organization; what the audiences give a principal reading the repository or the organization; and, for a principal reading the organization, artifacts.list and artifacts.read when it owns
// the artifact or holds them on its owner.
func (s *Store) artifactHeld(principal uuid.UUID, at ArtifactScope) []string {
	atOrg := s.heldPermissions(principal, auth.ScopeOrganization, at.OrgID)
	var out []string
	if at.RepoID != uuid.Nil {
		out = slices.Concat(s.heldPermissions(principal, auth.ScopeRepository, at.RepoID), atOrg)
		if slices.Contains(out, "repo.read") {
			out = append(out, reaches(at.RepositoryAccess)...)
		}
	} else if len(reaches(at.OrganizationAccess)) > 0 {
		out = slices.Clone(atOrg)
	}
	if !slices.Contains(atOrg, "org.read") {
		return out
	}
	out = append(out, reaches(at.OrganizationAccess)...)
	if at.OwnerID == uuid.Nil {
		return out
	}
	own := s.heldPermissions(principal, auth.ScopeUser, at.OwnerID)
	if at.OwnerID == principal {
		own = append(own, auth.PersonPermissions...)
	}
	return append(out, slices.DeleteFunc(own, func(p string) bool { return !slices.Contains(auth.PersonPermissions, p) })...)
}

// issueAt finds where the issue is, through IssueAt.
func (s *Store) issueAt(issueID uuid.UUID) (IssueScope, bool) {
	if s.IssueAt == nil {
		return IssueScope{}, false
	}
	return s.IssueAt(issueID)
}

// Issues lists the organization's issues where one of the principals holds permission by a grant on the issue itself,
// and every one of them holds it, in the order of the grants.
func (s *Store) Issues(ctx context.Context, principalIDs []uuid.UUID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, g := range s.Grants {
		at, ok := s.issueAt(g.ScopeID)
		if g.Scope != auth.ScopeIssue || !ok || at.OrgID != orgID || !slices.Contains(principalIDs, g.Principal) || slices.Contains(out, g.ScopeID) ||
			!slices.Contains(s.heldPermissions(g.Principal, auth.ScopeIssue, g.ScopeID), permission) {
			continue
		}
		lacking := slices.ContainsFunc(principalIDs, func(id uuid.UUID) bool {
			permissions, _ := s.Permissions(ctx, id, auth.ScopeIssue, g.ScopeID) // the fake's Permissions never fails
			return !slices.Contains(permissions, permission)
		})
		if !lacking {
			out = append(out, g.ScopeID)
		}
	}
	return out, nil
}

// openHeld is artifacts.read when the artifact is open on an issue principal reads, by any of its grants.
func (s *Store) openHeld(ctx context.Context, principal, artifactID uuid.UUID) []string {
	if s.OpenOn == nil {
		return nil
	}
	for _, issueID := range s.OpenOn(artifactID) {
		if permissions, _ := s.Permissions(ctx, principal, auth.ScopeIssue, issueID); slices.Contains(permissions, "issues.read") { // the fake's Permissions never fails
			return []string{"artifacts.read"}
		}
	}
	return nil
}

// reaches is what an audience that reaches access gives.
func reaches(access string) []string {
	switch access {
	case "edit":
		return []string{"artifacts.read", "artifacts.write"}
	case "view":
		return []string{"artifacts.read"}
	}
	return nil
}

// heldPermissions lists the permissions of principal's grants at exactly the scope.
func (s *Store) heldPermissions(principal uuid.UUID, scope auth.Scope, scopeID uuid.UUID) []string {
	var out []string
	for _, g := range s.Grants {
		if g.Principal == principal && g.Scope == scope && g.ScopeID == scopeID {
			if r, ok := s.role(g.Role); ok {
				out = append(out, r.Permissions...)
			}
		}
	}
	return out
}

// Repositories lists the organization's repositories where principal holds permission, in no particular order.
func (s *Store) Repositories(ctx context.Context, principal, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for repo, org := range s.Repos {
		if org != orgID {
			continue
		}
		if permissions, _ := s.Permissions(ctx, principal, auth.ScopeRepository, repo); slices.Contains(permissions, permission) {
			out = append(out, repo)
		}
	}
	return out, nil
}

// AllowPublicAccess sets the installation's setting to allowed or forbidden: while it is forbidden, Anonymous's grants
// give nobody anything.
func (s *Store) AllowPublicAccess(allowed bool) {
	s.Installation.PublicAccess = orgs.PublicAccessForbidden
	if allowed {
		s.Installation.PublicAccess = orgs.PublicAccessAllowed
	}
}

// PublicAccess reads what the installation allows of public access, forbidden unless a test allowed it.
func (s *Store) PublicAccess(context.Context) (orgs.PublicAccess, error) {
	if s.Installation.PublicAccess == orgs.PublicAccessAllowed {
		return orgs.PublicAccessAllowed, nil
	}
	return orgs.PublicAccessForbidden, nil
}

// Public lists what Anonymous's grants give everyone at an organization or a repository, while the installation allows
// public access: at a repository, its grants on the repository while Anonymous holds a grant at the repository's
// organization too; at an artifact, artifacts.list and artifacts.read while its public audience views it and its
// repository gives everyone repo.read.
func (s *Store) Public(ctx context.Context, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	if access, _ := s.PublicAccess(ctx); access != orgs.PublicAccessAllowed { // the fake's PublicAccess never fails
		return nil, nil
	}
	switch scope {
	case auth.ScopeOrganization:
		return s.heldPermissions(auth.AnonymousID, scope, scopeID), nil
	case auth.ScopeRepository:
		if len(s.heldPermissions(auth.AnonymousID, auth.ScopeOrganization, s.Repos[scopeID])) == 0 {
			return nil, nil
		}
		return s.heldPermissions(auth.AnonymousID, scope, scopeID), nil
	case auth.ScopeArtifact:
		at := s.Artifacts[scopeID]
		if s.openToEveryone(ctx, scopeID) {
			return []string{"artifacts.list", "artifacts.read"}, nil
		}
		if at.PublicAccess != "view" || at.RepoID == uuid.Nil {
			return nil, nil
		}
		if permissions, _ := s.Public(ctx, auth.ScopeRepository, at.RepoID); !slices.Contains(permissions, "repo.read") {
			return nil, nil
		}
		return []string{"artifacts.list", "artifacts.read"}, nil
	}
	return nil, nil
}

// openToEveryone reports whether the artifact is open on an issue everyone reads.
func (s *Store) openToEveryone(ctx context.Context, artifactID uuid.UUID) bool {
	return s.OpenOn != nil && slices.ContainsFunc(s.OpenOn(artifactID), func(issueID uuid.UUID) bool {
		at, _ := s.issueAt(issueID)                                      // an issue that isn't there is in no repository
		permissions, _ := s.Public(ctx, auth.ScopeRepository, at.RepoID) // the fake's Public never fails
		return slices.Contains(permissions, "issues.read")
	})
}

// OrganizationOf names the organization a repository, a secret, an artifact or an issue is in, as Repos, Secrets,
// Artifacts and IssueAt hold them.
func (s *Store) OrganizationOf(_ context.Context, scope auth.Scope, scopeID uuid.UUID) (uuid.UUID, error) {
	switch scope {
	case auth.ScopeRepository:
		if orgID, ok := s.Repos[scopeID]; ok {
			return orgID, nil
		}
	case auth.ScopeSecret:
		if at, ok := s.Secrets[scopeID]; ok {
			return at[0], nil
		}
	case auth.ScopeArtifact:
		if at, ok := s.Artifacts[scopeID]; ok {
			return at.OrgID, nil
		}
	case auth.ScopeIssue:
		if at, ok := s.issueAt(scopeID); ok {
			return at.OrgID, nil
		}
	}
	return uuid.Nil, auth.ErrNotFound
}

// PublicArtifacts lists the organization's artifacts, the repository's for a repoID, that everyone lists and reads, as
// Public answers, in no particular order.
func (s *Store) PublicArtifacts(ctx context.Context, orgID, repoID uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for id, at := range s.Artifacts {
		if at.OrgID != orgID || (repoID != uuid.Nil && at.RepoID != repoID) {
			continue
		}
		if permissions, _ := s.Public(ctx, auth.ScopeArtifact, id); len(permissions) > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

// PublicRepositories lists the organization's repositories where Anonymous's grants give permission to everyone, as
// Public answers, in no particular order.
func (s *Store) PublicRepositories(ctx context.Context, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for repo, org := range s.Repos {
		if org != orgID {
			continue
		}
		if permissions, _ := s.Public(ctx, auth.ScopeRepository, repo); slices.Contains(permissions, permission) {
			out = append(out, repo)
		}
	}
	return out, nil
}

// Create records the organization with its creator as Owner, counted against them, unless they created limit already.
func (s *Store) Create(ctx context.Context, actor uuid.UUID, org orgs.Organization, limit int64) error {
	createdCount, _ := s.CreatedCount(ctx, actor) // the fake's CreatedCount never fails
	if limits.Exceeds(limit, createdCount, 1) {
		return &limits.ExceededError{Kind: limits.KindOrganizations, Limit: limit, Used: createdCount, Adding: 1}
	}
	if err := s.create(ctx, actor, org); err != nil {
		return err
	}
	s.CreatedBy[org.ID] = actor
	return nil
}

// CreatedCount counts the organizations the user created for themselves.
func (s *Store) CreatedCount(_ context.Context, userID uuid.UUID) (int64, error) {
	createdCount := int64(0)
	for _, by := range s.CreatedBy {
		if by == userID {
			createdCount++
		}
	}
	return createdCount, nil
}

// create records the organization with owner its first Owner.
func (s *Store) create(_ context.Context, owner uuid.UUID, org orgs.Organization) error {
	if s.Fail != nil {
		return s.Fail
	}
	if _, taken := s.Slugs[org.Slug]; taken {
		return orgs.ErrSlugTaken
	}
	s.Orgs[org.ID], s.Slugs[org.Slug] = org, org.ID
	s.AddMember(org.ID, owner, auth.RoleOwner)
	s.Events = append(s.Events, "org.created", "member.joined")
	return nil
}

// BySlug finds an organization by any of its slugs.
func (s *Store) BySlug(_ context.Context, slug string) (orgs.Organization, error) {
	id, ok := s.Slugs[slug]
	if !ok {
		return orgs.Organization{}, orgs.ErrNotFound
	}
	return s.shown(s.Orgs[id]), nil
}

// ByID finds an organization.
func (s *Store) ByID(_ context.Context, id uuid.UUID) (orgs.Organization, error) {
	org, ok := s.Orgs[id]
	if !ok {
		return orgs.Organization{}, orgs.ErrNotFound
	}
	return s.shown(org), nil
}

// shown is org as the store answers it, public while Anonymous holds a role there.
func (s *Store) shown(org orgs.Organization) orgs.Organization {
	org.Visibility = orgs.VisibilityPrivate
	if slices.ContainsFunc(s.Grants, func(g Grant) bool {
		return g.Principal == auth.AnonymousID && g.Scope == auth.ScopeOrganization && g.ScopeID == org.ID
	}) {
		org.Visibility = orgs.VisibilityPublic
	}
	return org
}

// SetVisibility grants Anonymous Visitor at the organization, or takes every role Anonymous holds there and on its
// repositories, if it is at version, and answers its version since, bumped when its visibility changed.
func (s *Store) SetVisibility(_ context.Context, _, orgID uuid.UUID, visibility orgs.Visibility, version int64) (int64, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	org, ok := s.Orgs[orgID]
	if !ok {
		return 0, orgs.ErrNotFound
	}
	if version != orgs.AnyVersion && version != org.Version {
		return 0, orgs.ErrChanged
	}
	held := len(s.Grants)
	if visibility == orgs.VisibilityPublic {
		s.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, orgID)
	} else {
		s.Grants = slices.DeleteFunc(s.Grants, func(g Grant) bool {
			return g.Principal == auth.AnonymousID && ((g.Scope == auth.ScopeOrganization && g.ScopeID == orgID) || (g.Scope == auth.ScopeRepository && s.Repos[g.ScopeID] == orgID))
		})
	}
	if len(s.Grants) == held {
		return org.Version, nil
	}
	org.Version++
	s.Orgs[orgID] = org
	s.Events = append(s.Events, "org.visibility_changed")
	return org.Version, nil
}

// Update writes the organization, claiming a new slug, and answers its version since.
func (s *Store) Update(_ context.Context, _ uuid.UUID, org orgs.Organization, version int64) (int64, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	if version != orgs.AnyVersion && version != s.Orgs[org.ID].Version {
		return 0, orgs.ErrChanged
	}
	if owner, taken := s.Slugs[org.Slug]; taken && owner != org.ID {
		return 0, orgs.ErrSlugTaken
	}
	org.Version = s.Orgs[org.ID].Version + 1
	s.Slugs[org.Slug] = org.ID
	s.Orgs[org.ID] = org
	s.Events = append(s.Events, "org.updated")
	return org.Version, nil
}

// OrganizationsOf lists a principal's organizations: a user's memberships, and an API key's or an agent's own.
func (s *Store) OrganizationsOf(_ context.Context, principal uuid.UUID) ([]orgs.Organization, error) {
	var out []orgs.Organization
	for id, users := range s.Memberships {
		if slices.Contains(users, principal) {
			out = append(out, s.shown(s.Orgs[id]))
		}
	}
	if key, found := s.Keys[principal]; found {
		out = append(out, s.shown(s.Orgs[key.OrgID]))
	}
	if orgID, found := s.AgentOrgs[principal]; found {
		out = append(out, s.shown(s.Orgs[orgID]))
	}
	slices.SortFunc(out, func(a, b orgs.Organization) int { return cmpStrings(a.Name, b.Name) })
	return out, nil
}

func cmpStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Members lists an organization's members with their roles.
func (s *Store) Members(ctx context.Context, org uuid.UUID) ([]orgs.Member, error) {
	var out []orgs.Member
	for _, user := range s.Memberships[org] {
		m, _ := s.Member(ctx, org, user)
		out = append(out, m)
	}
	return out, nil
}

// Member finds one member with their roles.
func (s *Store) Member(_ context.Context, org, user uuid.UUID) (orgs.Member, error) {
	if !slices.Contains(s.Memberships[org], user) {
		return orgs.Member{}, orgs.ErrNotFound
	}
	m := orgs.Member{UserID: user, DisplayName: s.Names[user], Username: s.Usernames[user]}
	if emails := s.Emails[user]; len(emails) > 0 {
		m.Email = emails[0]
	}
	for _, g := range s.Grants {
		if g.Principal == user && g.Scope == auth.ScopeOrganization && g.ScopeID == org {
			if r, ok := s.role(g.Role); ok {
				m.Roles = append(m.Roles, r)
			}
		}
	}
	return m, nil
}

// MemberByEmail finds the member holding email.
func (s *Store) MemberByEmail(_ context.Context, org uuid.UUID, email string) (uuid.UUID, error) {
	for _, user := range s.Memberships[org] {
		if slices.Contains(s.Emails[user], email) {
			return user, nil
		}
	}
	return uuid.Nil, orgs.ErrNotFound
}

// Leave drops the member and their roles at the organization, on its repositories, on its artifacts and on its issues,
// and what waited for them there; the last Owner can't go.
func (s *Store) Leave(_ context.Context, actor, org, user uuid.UUID, _ time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.holds(user, auth.RoleOwner, org) && s.countRoleHolders(org, auth.RoleOwner) <= 1 {
		return orgs.ErrLastOwner
	}
	s.dropPending(org, user)
	s.Memberships[org] = slices.DeleteFunc(s.Memberships[org], func(u uuid.UUID) bool { return u == user })
	s.Grants = slices.DeleteFunc(s.Grants, func(g Grant) bool {
		if g.Principal == user && g.Scope == auth.ScopeIssue {
			at, _ := s.issueAt(g.ScopeID) // a grant on an issue that is gone is in no organization
			return at.OrgID == org
		}
		return g.Principal == user && ((g.Scope == auth.ScopeOrganization && g.ScopeID == org) || (g.Scope == auth.ScopeRepository && s.Repos[g.ScopeID] == org) ||
			(g.Scope == auth.ScopeArtifact && s.Artifacts[g.ScopeID].OrgID == org))
	})
	if actor == user {
		s.Events = append(s.Events, "member.left")
	} else {
		s.Events = append(s.Events, "member.removed")
	}
	return nil
}

// Invite records an invitation.
func (s *Store) Invite(_ context.Context, _ uuid.UUID, inv orgs.Invitation) error {
	if s.Fail != nil {
		return s.Fail
	}
	for id, other := range s.Invites {
		if other.OrgID == inv.OrgID && other.Email == inv.Email && other.State == orgs.StatePending {
			if other.ExpiresAt.After(inv.CreatedAt) {
				return orgs.ErrInvited
			}
			delete(s.Invites, id)
		}
	}
	s.Invites[inv.ID] = inv
	s.Events = append(s.Events, "invitation.made")
	return nil
}

// Invitation finds an invitation.
func (s *Store) Invitation(_ context.Context, id uuid.UUID) (orgs.Invitation, error) {
	inv, ok := s.Invites[id]
	if !ok {
		return orgs.Invitation{}, orgs.ErrNotFound
	}
	return inv, nil
}

// Invitations lists an organization's pending invitations.
func (s *Store) Invitations(_ context.Context, org uuid.UUID, now time.Time) ([]orgs.Invitation, error) {
	return s.pendingInvitations(func(i orgs.Invitation) bool { return i.OrgID == org }, now), nil
}

// InvitationsFor lists the pending invitations to the emails.
func (s *Store) InvitationsFor(_ context.Context, emails []string, now time.Time) ([]orgs.Invitation, error) {
	return s.pendingInvitations(func(i orgs.Invitation) bool { return slices.Contains(emails, i.Email) }, now), nil
}

func (s *Store) pendingInvitations(match func(orgs.Invitation) bool, now time.Time) []orgs.Invitation {
	var out []orgs.Invitation
	for _, i := range s.Invites {
		if match(i) && i.State == orgs.StatePending && now.Before(i.ExpiresAt) {
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b orgs.Invitation) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// Accept makes the invitee a member and closes the invitation.
func (s *Store) Accept(ctx context.Context, actor uuid.UUID, inv orgs.Invitation, user uuid.UUID, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	if err := s.CloseInvitation(ctx, actor, inv.ID, orgs.StateAccepted, at); err != nil {
		return err
	}
	s.AddMember(inv.OrgID, user, inv.RoleID)
	s.dropPending(inv.OrgID, user)
	s.Events = append(s.Events, "member.joined")
	return nil
}

// CloseInvitation ends a pending invitation.
func (s *Store) CloseInvitation(_ context.Context, _ uuid.UUID, id uuid.UUID, state orgs.State, _ time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	inv, ok := s.Invites[id]
	if !ok || inv.State != orgs.StatePending {
		return orgs.ErrNotFound
	}
	inv.State = state
	s.Invites[id] = inv
	s.Events = append(s.Events, "invitation."+string(state))
	return nil
}

// Request records a join request.
func (s *Store) Request(_ context.Context, _ uuid.UUID, req orgs.JoinRequest) error {
	if s.Fail != nil {
		return s.Fail
	}
	for id, other := range s.Reqs {
		if other.OrgID == req.OrgID && other.UserID == req.UserID && other.State == orgs.StatePending {
			if other.ExpiresAt.After(req.CreatedAt) {
				return orgs.ErrRequested
			}
			delete(s.Reqs, id)
		}
	}
	s.Reqs[req.ID] = req
	s.Events = append(s.Events, "join_request.made")
	return nil
}

// JoinRequest finds a request.
func (s *Store) JoinRequest(_ context.Context, id uuid.UUID) (orgs.JoinRequest, error) {
	req, ok := s.Reqs[id]
	if !ok {
		return orgs.JoinRequest{}, orgs.ErrNotFound
	}
	return req, nil
}

// JoinRequests lists an organization's pending requests.
func (s *Store) JoinRequests(_ context.Context, org uuid.UUID, now time.Time) ([]orgs.JoinRequest, error) {
	return s.pendingRequests(func(r orgs.JoinRequest) bool { return r.OrgID == org }, now), nil
}

// JoinRequestsOf lists a user's pending requests.
func (s *Store) JoinRequestsOf(_ context.Context, user uuid.UUID, now time.Time) ([]orgs.JoinRequest, error) {
	return s.pendingRequests(func(r orgs.JoinRequest) bool { return r.UserID == user }, now), nil
}

func (s *Store) pendingRequests(match func(orgs.JoinRequest) bool, now time.Time) []orgs.JoinRequest {
	var out []orgs.JoinRequest
	for _, r := range s.Reqs {
		if match(r) && r.State == orgs.StatePending && now.Before(r.ExpiresAt) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b orgs.JoinRequest) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// Approve makes the requester a member and closes the request.
func (s *Store) Approve(ctx context.Context, actor uuid.UUID, req orgs.JoinRequest, role uuid.UUID, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	if err := s.CloseJoinRequest(ctx, actor, req.ID, orgs.StateApproved, at); err != nil {
		return err
	}
	s.AddMember(req.OrgID, req.UserID, role)
	s.dropPending(req.OrgID, req.UserID)
	s.Events = append(s.Events, "member.joined")
	return nil
}

// CloseJoinRequest ends a pending request.
func (s *Store) CloseJoinRequest(_ context.Context, _ uuid.UUID, id uuid.UUID, state orgs.State, _ time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	req, ok := s.Reqs[id]
	if !ok || req.State != orgs.StatePending {
		return orgs.ErrNotFound
	}
	req.State = state
	s.Reqs[id] = req
	s.Events = append(s.Events, "join_request."+string(state))
	return nil
}

// Role finds a role.
func (s *Store) Role(_ context.Context, id uuid.UUID) (orgs.Role, error) {
	r, ok := s.role(id)
	if !ok {
		return orgs.Role{}, orgs.ErrNotFound
	}
	return r, nil
}

// Roles lists the roles granted at the organization: the built-in ones, Manager, and the organization's own.
func (s *Store) Roles(_ context.Context, org uuid.UUID) ([]orgs.Role, error) {
	var out []orgs.Role
	for _, r := range s.RoleList {
		if r.OrgID == uuid.Nil || r.OrgID == org {
			holders := map[uuid.UUID]bool{}
			for _, g := range s.Grants {
				if org != uuid.Nil && g.Role == r.ID && g.Scope == auth.ScopeOrganization && g.ScopeID == org {
					holders[g.Principal] = true
				}
			}
			r.HolderCount = len(holders)
			out = append(out, r)
		}
	}
	return out, nil
}

// CreateRole records a custom role.
func (s *Store) CreateRole(_ context.Context, _ uuid.UUID, role orgs.Role) error {
	if s.Fail != nil {
		return s.Fail
	}
	for _, r := range s.RoleList {
		if r.Name == role.Name && (r.OrgID == uuid.Nil || r.OrgID == role.OrgID) {
			return orgs.ErrRoleNameTaken
		}
	}
	s.RoleList = append(s.RoleList, role)
	s.Events = append(s.Events, "role.created")
	return nil
}

// UpdateRole rewrites one of the organization's own roles.
func (s *Store) UpdateRole(_ context.Context, _ uuid.UUID, role orgs.Role) error {
	if s.Fail != nil {
		return s.Fail
	}
	i := slices.IndexFunc(s.RoleList, func(r orgs.Role) bool { return r.ID == role.ID && r.OrgID == role.OrgID && !r.BuiltIn })
	if i < 0 {
		return orgs.ErrNotFound
	}
	s.RoleList[i] = role
	s.Events = append(s.Events, "role.updated")
	return nil
}

// DeleteRole deletes one of the organization's own roles that nobody holds, and cancels the invitations offering it.
func (s *Store) DeleteRole(_ context.Context, _ uuid.UUID, org, role uuid.UUID, _ time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	i := slices.IndexFunc(s.RoleList, func(r orgs.Role) bool { return r.ID == role && (r.OrgID == org || r.OrgID == uuid.Nil) && !r.BuiltIn })
	if i < 0 {
		return orgs.ErrNotFound
	}
	if slices.ContainsFunc(s.Grants, func(g Grant) bool { return g.Role == role }) {
		return orgs.ErrRoleInUse
	}
	for _, o := range s.Orgs {
		if o.MembershipRoleID == role {
			return orgs.ErrRoleInUse
		}
	}
	for id, inv := range s.Invites {
		if inv.OrgID == org && inv.RoleID == role && inv.State == orgs.StatePending {
			inv.State = orgs.StateCancelled
			s.Invites[id] = inv
			s.Events = append(s.Events, "invitation.cancelled")
		}
	}
	s.RoleList = slices.Delete(s.RoleList, i, i+1)
	s.Events = append(s.Events, "role.deleted")
	return nil
}

// GrantRole gives the member the role at the organization.
func (s *Store) GrantRole(_ context.Context, _ uuid.UUID, org, user, role uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.holds(user, role, org) {
		return orgs.ErrGranted
	}
	s.Grants = append(s.Grants, Grant{Principal: user, Role: role, Scope: auth.ScopeOrganization, ScopeID: org})
	s.Events = append(s.Events, "role.granted")
	return nil
}

// RevokeRole takes the role from the member at the organization; the Owner role stays with the last Owner.
func (s *Store) RevokeRole(_ context.Context, _ uuid.UUID, org, user, role uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	if role == auth.RoleOwner && s.holds(user, role, org) && s.countRoleHolders(org, role) <= 1 {
		return orgs.ErrLastOwner
	}
	g := Grant{Principal: user, Role: role, Scope: auth.ScopeOrganization, ScopeID: org}
	if !slices.Contains(s.Grants, g) {
		return orgs.ErrNotFound
	}
	s.Grants = slices.DeleteFunc(s.Grants, func(other Grant) bool { return other == g })
	s.Events = append(s.Events, "role.revoked")
	return nil
}

// countRoleHolders counts who holds role at the organization.
func (s *Store) countRoleHolders(org, role uuid.UUID) int {
	n := 0
	for _, g := range s.Grants {
		if g.Role == role && g.Scope == auth.ScopeOrganization && g.ScopeID == org {
			n++
		}
	}
	return n
}

// holds says whether the principal holds role at the organization.
func (s *Store) holds(principal, role, org uuid.UUID) bool {
	return slices.Contains(s.Grants, Grant{Principal: principal, Role: role, Scope: auth.ScopeOrganization, ScopeID: org})
}

// dropPending deletes the pending invitations to the user's emails and their pending requests at the organization.
func (s *Store) dropPending(org, user uuid.UUID) {
	for id, inv := range s.Invites {
		if inv.OrgID == org && inv.State == orgs.StatePending && slices.Contains(s.Emails[user], inv.Email) {
			delete(s.Invites, id)
		}
	}
	for id, req := range s.Reqs {
		if req.OrgID == org && req.State == orgs.StatePending && req.UserID == user {
			delete(s.Reqs, id)
		}
	}
}

// DeleteExpired drops what expired at `at`.
func (s *Store) DeleteExpired(_ context.Context, at time.Time) (int64, int64, error) {
	if s.Fail != nil {
		return 0, 0, s.Fail
	}
	var invitations, requests int64
	for id, i := range s.Invites {
		if i.State == orgs.StatePending && i.ExpiresAt.Before(at) {
			delete(s.Invites, id)
			invitations++
		}
	}
	for id, r := range s.Reqs {
		if r.State == orgs.StatePending && r.ExpiresAt.Before(at) {
			delete(s.Reqs, id)
			requests++
		}
	}
	return invitations, requests, nil
}

// AddKey registers an API key holding role at its organization, with one secret that never expires.
func (s *Store) AddKey(key orgs.APIKey, role uuid.UUID) orgs.APIKey {
	r, _ := s.role(role)
	key.Roles = append(key.Roles, r)
	if key.Secrets == nil {
		key.Secrets = []orgs.Secret{{ID: uuid.New(), Hint: "zzzz", CreatedAt: key.CreatedAt}}
	}
	s.Keys[key.ID] = key
	s.Grant(key.ID, role, auth.ScopeOrganization, key.OrgID)
	return key
}

// APIKeys lists the organization's keys by name.
func (s *Store) APIKeys(_ context.Context, org uuid.UUID) ([]orgs.APIKey, error) {
	var out []orgs.APIKey
	for _, k := range s.Keys {
		if k.OrgID == org {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(a, b orgs.APIKey) int { return cmpStrings(a.Name, b.Name) })
	return out, nil
}

// ConnectedApps lists the apps that act in the organization, as Apps holds them.
func (s *Store) ConnectedApps(_ context.Context, org uuid.UUID) ([]orgs.ConnectedApp, error) {
	return s.Apps[org], nil
}

// APIKey finds one of the organization's keys.
func (s *Store) APIKey(_ context.Context, org, id uuid.UUID) (orgs.APIKey, error) {
	k, ok := s.Keys[id]
	if !ok || k.OrgID != org {
		return orgs.APIKey{}, orgs.ErrNotFound
	}
	return k, nil
}

// CreateAPIKey records the key, its grants and its first secret.
func (s *Store) CreateAPIKey(_ context.Context, _ uuid.UUID, key orgs.APIKey, secret orgs.Secret, hash []byte) error {
	if s.Fail != nil {
		return s.Fail
	}
	key.Secrets = []orgs.Secret{secret}
	s.Keys[key.ID] = key
	for _, r := range key.Roles {
		s.Grant(key.ID, r.ID, auth.ScopeOrganization, key.OrgID)
	}
	s.Hashes[secret.ID] = hash
	s.Events = append(s.Events, "api_key.created")
	return nil
}

// AddSecret gives the key a secret, unless two act at `at`.
func (s *Store) AddSecret(ctx context.Context, _ uuid.UUID, org, keyID uuid.UUID, secret orgs.Secret, hash []byte, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	k, err := s.APIKey(ctx, org, keyID)
	if err != nil {
		return err
	}
	if k.LiveSecrets(at) >= 2 {
		return orgs.ErrTwoSecrets
	}
	k.Secrets = append(k.Secrets, secret)
	s.Keys[keyID] = k
	s.Hashes[secret.ID] = hash
	s.Events = append(s.Events, "api_key.rotated")
	return nil
}

// RevokeSecret revokes one of the key's live secrets.
func (s *Store) RevokeSecret(ctx context.Context, _ uuid.UUID, org, keyID, secretID uuid.UUID, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	k, err := s.APIKey(ctx, org, keyID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(k.Secrets, func(sec orgs.Secret) bool { return sec.ID == secretID && sec.RevokedAt.IsZero() })
	if i < 0 {
		return orgs.ErrNotFound
	}
	k.Secrets[i].RevokedAt = at
	s.Keys[keyID] = k
	s.Events = append(s.Events, "api_key.secret_revoked")
	return nil
}

// GrantKeyRole gives the key the role at its organization.
func (s *Store) GrantKeyRole(ctx context.Context, _ uuid.UUID, org, keyID, roleID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	k, err := s.APIKey(ctx, org, keyID)
	if err != nil {
		return err
	}
	if s.holds(keyID, roleID, org) {
		return orgs.ErrGranted
	}
	r, ok := s.role(roleID)
	if !ok {
		return orgs.ErrNotFound
	}
	k.Roles = append(slices.Clone(k.Roles), r)
	s.Keys[keyID] = k
	s.Grant(keyID, roleID, auth.ScopeOrganization, org)
	s.Events = append(s.Events, "api_key.role_granted")
	return nil
}

// RevokeKeyRole takes the role from the key at its organization; its last role stays.
func (s *Store) RevokeKeyRole(ctx context.Context, _ uuid.UUID, org, keyID, roleID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	k, err := s.APIKey(ctx, org, keyID)
	if err != nil {
		return err
	}
	if !s.holds(keyID, roleID, org) {
		return orgs.ErrNotFound
	}
	if len(k.Roles) <= 1 {
		return orgs.ErrLastKeyRole
	}
	k.Roles = slices.DeleteFunc(slices.Clone(k.Roles), func(r orgs.Role) bool { return r.ID == roleID })
	s.Keys[keyID] = k
	g := Grant{Principal: keyID, Role: roleID, Scope: auth.ScopeOrganization, ScopeID: org}
	s.Grants = slices.DeleteFunc(s.Grants, func(other Grant) bool { return other == g })
	s.Events = append(s.Events, "api_key.role_revoked")
	return nil
}

// DeleteAPIKey deletes the key with its grants and secrets.
func (s *Store) DeleteAPIKey(ctx context.Context, _ uuid.UUID, org, keyID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	k, err := s.APIKey(ctx, org, keyID)
	if err != nil {
		return err
	}
	for _, sec := range k.Secrets {
		delete(s.Hashes, sec.ID)
	}
	delete(s.Keys, keyID)
	s.Grants = slices.DeleteFunc(s.Grants, func(g Grant) bool { return g.Principal == keyID })
	s.Events = append(s.Events, "api_key.deleted")
	return nil
}

// Delete moves a live organization at version (any with orgs.AnyVersion) to Deleting: its slugs, memberships,
// invitations and join requests go, and the grants there of whoever isn't one of its API keys, whose secrets go.
func (s *Store) Delete(_ context.Context, actor, orgID uuid.UUID, version int64, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	org, ok := s.Orgs[orgID]
	switch {
	case !ok:
		return orgs.ErrNotFound
	case version != orgs.AnyVersion && version != org.Version:
		return orgs.ErrChanged
	}
	org.Version++
	delete(s.Orgs, orgID)
	delete(s.CreatedBy, orgID)
	s.Deleting[orgID] = Deleting{Org: org, By: actor, At: at}
	maps.DeleteFunc(s.Slugs, func(_ string, id uuid.UUID) bool { return id == orgID })
	delete(s.Memberships, orgID)
	maps.DeleteFunc(s.Invites, func(_ uuid.UUID, i orgs.Invitation) bool { return i.OrgID == orgID })
	maps.DeleteFunc(s.Reqs, func(_ uuid.UUID, r orgs.JoinRequest) bool { return r.OrgID == orgID })
	s.Grants = slices.DeleteFunc(s.Grants, func(g Grant) bool {
		key, own := s.Keys[g.Principal]
		return (!own || key.OrgID != orgID) && s.orgOf(g) == orgID
	})
	for id, key := range s.Keys {
		if key.OrgID == orgID {
			for _, sec := range key.Secrets {
				delete(s.Hashes, sec.ID)
			}
			key.Secrets = nil
			s.Keys[id] = key
		}
	}
	return nil
}

// orgOf is the organization a grant's scope is in: uuid.Nil at the installation or on a person.
func (s *Store) orgOf(g Grant) uuid.UUID {
	switch g.Scope {
	case auth.ScopeOrganization:
		return g.ScopeID
	case auth.ScopeRepository:
		return s.Repos[g.ScopeID]
	case auth.ScopeSecret:
		return s.Secrets[g.ScopeID][0]
	case auth.ScopeArtifact:
		return s.Artifacts[g.ScopeID].OrgID
	}
	return uuid.Nil
}

// Purgeable lists the organizations being deleted that TornDown names or that were deleted before `before`, the
// earliest first.
func (s *Store) Purgeable(_ context.Context, before time.Time) ([]orgs.Purgeable, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []orgs.Purgeable
	for id, d := range s.Deleting {
		if s.TornDown[id] || d.At.Before(before) {
			out = append(out, orgs.Purgeable{ID: id, DeletingAt: d.At, LiveEnvironments: d.LiveEnvironments})
		}
	}
	slices.SortFunc(out, func(a, b orgs.Purgeable) int { return a.DeletingAt.Compare(b.DeletingAt) })
	return out, nil
}

// Purge forgets an organization being deleted, with its API keys and repositories.
func (s *Store) Purge(_ context.Context, orgID uuid.UUID) (bool, error) {
	if s.Fail != nil {
		return false, s.Fail
	}
	if _, ok := s.Deleting[orgID]; !ok {
		return false, nil
	}
	delete(s.Deleting, orgID)
	maps.DeleteFunc(s.Keys, func(_ uuid.UUID, k orgs.APIKey) bool { return k.OrgID == orgID })
	maps.DeleteFunc(s.Repos, func(_ uuid.UUID, org uuid.UUID) bool { return org == orgID })
	return true, nil
}

// Notifier is an orgs.Notifier that the test wakes.
type Notifier struct {
	mu       sync.Mutex
	watchers map[uuid.UUID][]chan struct{}
}

var _ orgs.Notifier = (*Notifier)(nil)

// Watch returns a channel that Wake wakes for any of ids.
func (n *Notifier) Watch(ids ...uuid.UUID) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.watchers == nil {
		n.watchers = map[uuid.UUID][]chan struct{}{}
	}
	for _, id := range ids {
		n.watchers[id] = append(n.watchers[id], ch)
	}
	return ch, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		for _, id := range ids {
			n.watchers[id] = slices.DeleteFunc(n.watchers[id], func(c chan struct{}) bool { return c == ch })
		}
	}
}

// Wake wakes those who watch id.
func (n *Notifier) Wake(id uuid.UUID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ch := range n.watchers[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Watching counts those who watch id.
func (n *Notifier) Watching(id uuid.UUID) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.watchers[id])
}
