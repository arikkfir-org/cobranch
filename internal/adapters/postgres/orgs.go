package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
)

// OrgStore keeps organizations' rows (db/migrations/00004_organizations.sql): orgs.Store on PostgreSQL, and the
// grants the authorizer reads (auth.Grants), through the queries sqlc generates from db/queries.
type OrgStore struct {
	db *DB
}

// NewOrgStore returns organizations' store on pool's database.
func NewOrgStore(pool *pgxpool.Pool) *OrgStore {
	return &OrgStore{db: newDB(pool)}
}

var (
	_ orgs.Store  = (*OrgStore)(nil)
	_ auth.Grants = (*OrgStore)(nil)
)

// conflicts maps the constraints a unique violation names to the domain's errors.
var conflicts = map[string]error{
	"organization_slugs_pkey": orgs.ErrSlugTaken,
	"organizations_live_slug": orgs.ErrSlugTaken,
	"invitations_pending":     orgs.ErrInvited,
	"join_requests_pending":   orgs.ErrRequested,
	"memberships_pkey":        orgs.ErrAlreadyMember,
	"roles_name":              orgs.ErrRoleNameTaken,
	"identity_providers_pkey": admin.ErrProviderTaken,
}

// transact runs fn in a transaction that acts for actor (transact), mapping a conflict to the domain's error.
func (s *OrgStore) transact(ctx context.Context, scope Scope, what string, actor uuid.UUID, fn func(ctx context.Context, q *queries.Queries) error) error {
	err := scope.Transact(ctx, what, actor, fn)
	var conflict *ConflictError
	if errors.As(err, &conflict) {
		if domain, ok := conflicts[conflict.Constraint]; ok {
			return domain
		}
	}
	return err
}

// grantsScope is where the grants at a scope are read: in the organization for its own, and everywhere for the
// installation's and a person's, which belong to none.
func (s *OrgStore) grantsScope(scope auth.Scope, scopeID uuid.UUID) Scope {
	if scope == auth.ScopeOrganization {
		return s.db.In(scopeID)
	}
	return s.db.Everywhere("grants at the " + string(scope) + " belong to no organization")
}

// wrapOrg returns orgs.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapOrg(what string, err error) error {
	if errors.Is(wrap(what, err), auth.ErrNotFound) {
		return orgs.ErrNotFound
	}
	return wrap(what, err)
}

// organization is the domain's view of an organizations row, public when Anonymous holds a role there.
func organization(o queries.Organization, public bool) orgs.Organization {
	out := orgs.Organization{ID: o.ID, Slug: o.Slug, Name: o.Name, MembershipRoleID: o.MembershipRoleID,
		AcceptsJoinRequests: o.AcceptsJoinRequests, Providers: o.Providers, IssueKey: o.IssueKey, CreatedAt: o.CreatedAt,
		Visibility: orgs.VisibilityPrivate, Version: o.Version}
	if public {
		out.Visibility = orgs.VisibilityPublic
	}
	return out
}

// issueKey is the organization's issue key, or its slug's default when it names none.
func issueKey(org orgs.Organization) string {
	if org.IssueKey == "" {
		return orgs.DefaultIssueKey(org.Slug)
	}
	return org.IssueKey
}

// Permissions lists what principalID's roles hold at the scope, through every grant it has there: at a repository,
// also the repository permissions of its roles at the repository's organization.
func (s *OrgStore) Permissions(ctx context.Context, principalID uuid.UUID, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	switch scope {
	case auth.ScopeRepository:
		permissions, err := s.db.Of(Repositories, scopeID).Checking().RepositoryPermissions(ctx, principalID, scopeID, auth.RepositoryPermissions)
		if err != nil {
			return nil, fmt.Errorf("reading the permissions at the repository: %w", err)
		}
		return permissions, nil
	case auth.ScopeSecret:
		permissions, err := s.db.Of(Secrets, scopeID).Checking().SecretPermissions(ctx, principalID, scopeID, auth.SecretPermissions)
		if err != nil {
			return nil, fmt.Errorf("reading the permissions on the secret: %w", err)
		}
		return permissions, nil
	case auth.ScopeArtifact:
		permissions, err := s.db.Of(Artifacts, scopeID).Checking().ArtifactPermissions(ctx, principalID, scopeID, auth.ArtifactPermissions)
		if err != nil {
			return nil, fmt.Errorf("reading the permissions on the artifact: %w", err)
		}
		return permissions, nil
	case auth.ScopeIssue:
		permissions, err := s.db.Of(Issues, scopeID).Checking().IssuePermissions(ctx, principalID, scopeID, auth.IssuePermissions)
		if err != nil {
			return nil, fmt.Errorf("reading the permissions on the issue: %w", err)
		}
		return permissions, nil
	}
	var id *uuid.UUID
	if scopeID != uuid.Nil {
		id = &scopeID
	}
	permissions, err := s.grantsScope(scope, scopeID).Checking().Permissions(ctx, principalID, string(scope), id)
	if err != nil {
		return nil, fmt.Errorf("reading the permissions: %w", err)
	}
	return permissions, nil
}

// Repositories lists the IDs of the organization's repositories where principalID holds permission, through a grant
// on the repository or a role at the organization.
func (s *OrgStore) Repositories(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := s.db.In(orgID).Checking().RepositoriesWith(ctx, orgID, principalID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories with %s: %w", permission, err)
	}
	return ids, nil
}

// Issues lists the IDs of the organization's issues where one of the principals holds permission through a grant on the
// issue itself, and every one of them holds it there through any grant.
func (s *OrgStore) Issues(ctx context.Context, principalIDs []uuid.UUID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := s.db.In(orgID).Checking().IssuesWith(ctx, orgID, principalIDs, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the single issues with %s: %w", permission, err)
	}
	return ids, nil
}

// Public lists what Anonymous's grants give everyone at an organization or a repository, while the installation allows
// public access: at a repository, those of its grants on the repository while the repository's organization is public
// too. Anonymous holds grants nowhere else. At an artifact, what its public audience gives while its repository is
// public.
func (s *OrgStore) Public(ctx context.Context, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	var (
		permissions []string
		err         error
	)
	switch scope {
	case auth.ScopeOrganization:
		permissions, err = s.db.In(scopeID).Checking().PublicOrganizationPermissions(ctx, scopeID)
	case auth.ScopeRepository:
		permissions, err = s.db.Of(Repositories, scopeID).Checking().PublicRepositoryPermissions(ctx, scopeID)
	case auth.ScopeArtifact:
		permissions, err = s.db.Of(Artifacts, scopeID).Checking().PublicArtifactPermissions(ctx, scopeID)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading what is public at the %s: %w", scope, err)
	}
	return permissions, nil
}

// PublicRepositories lists the IDs of the organization's repositories where Anonymous's grants give permission to
// everyone, as Public answers at each.
func (s *OrgStore) PublicRepositories(ctx context.Context, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := s.db.In(orgID).Checking().PublicRepositoriesWith(ctx, orgID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the public repositories with %s: %w", permission, err)
	}
	return ids, nil
}

// OrganizationOf names the organization a repository, a secret, an artifact or an issue is in.
func (s *OrgStore) OrganizationOf(ctx context.Context, scope auth.Scope, scopeID uuid.UUID) (uuid.UUID, error) {
	var (
		orgID uuid.UUID
		err   error
	)
	switch scope {
	case auth.ScopeRepository:
		orgID, err = s.db.Of(Repositories, scopeID).Checking().RepositoryOrganization(ctx, scopeID)
	case auth.ScopeSecret:
		orgID, err = s.db.Of(Secrets, scopeID).Checking().SecretOrganization(ctx, scopeID)
	case auth.ScopeArtifact:
		orgID, err = s.db.Of(Artifacts, scopeID).Checking().ArtifactOrganization(ctx, scopeID)
	case auth.ScopeIssue:
		orgID, err = s.db.Of(Issues, scopeID).Checking().IssueOrganization(ctx, scopeID)
	default:
		return uuid.Nil, auth.ErrNotFound
	}
	if err != nil {
		return uuid.Nil, wrap("finding the organization of the "+string(scope), err)
	}
	return orgID, nil
}

// PublicArtifacts lists the IDs of the organization's artifacts, those attached to the repository for a repoID, that
// everyone lists and reads, as Public answers at each.
func (s *OrgStore) PublicArtifacts(ctx context.Context, orgID, repoID uuid.UUID) ([]uuid.UUID, error) {
	ids, err := s.db.In(orgID).Checking().PublicArtifactsWith(ctx, orgID, nullable(repoID))
	if err != nil {
		return nil, fmt.Errorf("listing the public artifacts: %w", err)
	}
	return ids, nil
}

// Create makes the organization, claims its slug, makes its creator a member and its first Owner, records both, and
// counts it against its creator: under a lock of theirs, a creator who created limit organizations already is refused
// with a *limits.ExceededError; 0 caps nothing.
func (s *OrgStore) Create(ctx context.Context, actor uuid.UUID, org orgs.Organization, limit int64) error {
	return s.transact(ctx, s.db.Everywhere("creating an organization counts its creator's others"), "creating the organization", actor, func(ctx context.Context, q *queries.Queries) error {
		if limit > 0 {
			if err := lockLimit(ctx, q, limits.KindOrganizations, actor); err != nil {
				return err
			}
			createdCount, err := q.CountCreatedOrganizations(ctx, actor)
			if err != nil {
				return fmt.Errorf("counting the creator's organizations: %w", err)
			}
			if limits.Exceeds(limit, createdCount, 1) {
				return &limits.ExceededError{Kind: limits.KindOrganizations, Limit: limit, Used: createdCount, Adding: 1}
			}
		}
		return create(ctx, q, actor, actor, &actor, org)
	})
}

// CreateFor makes the organization as Create does, with owner its first Owner: an administrator who creates one for a
// user is the actor, and the user its Owner, whom the event names when it isn't the actor. It counts against nobody.
func (s *OrgStore) CreateFor(ctx context.Context, actor, owner uuid.UUID, org orgs.Organization) error {
	return s.transact(ctx, s.db.In(org.ID), "creating the organization", actor, func(ctx context.Context, q *queries.Queries) error {
		return create(ctx, q, actor, owner, nil, org)
	})
}

// create makes the organization with owner its first Owner, by actor, counted against createdBy unless it is nil.
func create(ctx context.Context, q *queries.Queries, actor, owner uuid.UUID, createdBy *uuid.UUID, org orgs.Organization) error {
	if err := q.InsertOrganization(ctx, queries.InsertOrganizationParams{
		ID: org.ID, Slug: org.Slug, Name: org.Name, MembershipRoleID: org.MembershipRoleID,
		AcceptsJoinRequests: org.AcceptsJoinRequests, Providers: org.Providers, IssueKey: issueKey(org), CreatedAt: org.CreatedAt,
		CreatedBy: createdBy,
	}); err != nil {
		return fmt.Errorf("inserting the organization: %w", err)
	}
	if err := q.InsertSlug(ctx, org.Slug, org.ID); err != nil {
		return fmt.Errorf("claiming the slug: %w", err)
	}
	details := map[string]any{"slug": org.Slug, "name": org.Name}
	if owner != actor {
		details["owner"] = owner
	}
	if err := orgEvent(ctx, q, &org.ID, actor, "org.created", org.ID, details); err != nil {
		return err
	}
	return join(ctx, q, org.ID, actor, owner, auth.RoleOwner, org.CreatedAt, "created")
}

// join makes userID a member of orgID holding roleID, and records it: how says what made them one. It holds the
// organization's lock, as every grant does, so a role being deleted can't be granted meanwhile.
func join(ctx context.Context, q *queries.Queries, orgID, actor, userID, roleID uuid.UUID, at time.Time, how string) error {
	if _, err := q.LockOrganization(ctx, orgID); err != nil {
		return wrapOrg("locking the organization", err)
	}
	if err := q.InsertMembership(ctx, orgID, userID, at); err != nil {
		return fmt.Errorf("inserting the membership: %w", err)
	}
	if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{
		PrincipalID: userID, RoleID: roleID, Scope: string(auth.ScopeOrganization), ScopeID: &orgID, Source: string(auth.SourceGrant),
	}); err != nil {
		return fmt.Errorf("inserting the grant: %w", err)
	}
	if err := dropPending(ctx, q, orgID, userID); err != nil {
		return err
	}
	return orgEvent(ctx, q, &orgID, actor, "member.joined", userID, map[string]any{"role": roleID, "how": how})
}

// dropPending deletes the pending invitations to the user's verified emails and their pending requests at the
// organization: moot once they are a member, and no way back in once they aren't.
func dropPending(ctx context.Context, q *queries.Queries, orgID, userID uuid.UUID) error {
	if _, err := q.DeleteUserInvitations(ctx, orgID, userID); err != nil {
		return fmt.Errorf("dropping the user's invitations: %w", err)
	}
	if _, err := q.DeleteUserJoinRequests(ctx, orgID, userID); err != nil {
		return fmt.Errorf("dropping the user's requests: %w", err)
	}
	return nil
}

// BySlug finds an organization by any slug it has had. A preview of it reads it again in its own scope, which alone
// pins the preview (pin_preview), so that it reads as public there as it does by its ID.
func (s *OrgStore) BySlug(ctx context.Context, slug string) (orgs.Organization, error) {
	row, err := s.db.Everywhere("finding an organization by its slug, before it is known").OrganizationBySlug(ctx, slug)
	if err != nil {
		return orgs.Organization{}, wrapOrg("reading the organization", err)
	}
	if p, previewing := auth.PreviewOf(ctx); previewing && p.OrgID == row.Organization.ID {
		return s.ByID(ctx, p.OrgID)
	}
	return organization(row.Organization, row.Public), nil
}

// ByID finds an organization.
func (s *OrgStore) ByID(ctx context.Context, id uuid.UUID) (orgs.Organization, error) {
	row, err := s.db.In(id).OrganizationByID(ctx, id)
	if err != nil {
		return orgs.Organization{}, wrapOrg("reading the organization", err)
	}
	return organization(row.Organization, row.Public), nil
}

// Update writes the organization's settings, claiming its slug when it changed: one of its own former slugs comes back
// to it, another organization's is taken. It holds the organization's row, so it never claims a slug for one being
// deleted, and answers its version since.
func (s *OrgStore) Update(ctx context.Context, actor uuid.UUID, org orgs.Organization, expected int64) (int64, error) {
	var version int64
	err := s.transact(ctx, s.db.In(org.ID), "updating the organization", actor, func(ctx context.Context, q *queries.Queries) error {
		current, err := q.LockOrganizationVersion(ctx, org.ID)
		if err != nil {
			return wrapOrg("locking the organization", err)
		}
		if expected != orgs.AnyVersion && expected != current {
			return orgs.ErrChanged
		}
		before, err := q.OrganizationByID(ctx, org.ID)
		if err != nil {
			return wrapOrg("reading the organization", err)
		}
		if before.Organization.Slug != org.Slug {
			claimedCount, err := q.ClaimSlug(ctx, org.Slug, org.ID)
			if err != nil {
				return fmt.Errorf("claiming the slug: %w", err)
			}
			if claimedCount == 0 {
				return orgs.ErrSlugTaken
			}
		}
		version, err = q.UpdateOrganization(ctx, queries.UpdateOrganizationParams{
			ID: org.ID, Slug: org.Slug, Name: org.Name, MembershipRoleID: org.MembershipRoleID,
			AcceptsJoinRequests: org.AcceptsJoinRequests, Providers: org.Providers, IssueKey: issueKey(org),
		})
		if err != nil {
			return fmt.Errorf("updating the organization: %w", err)
		}
		return orgEvent(ctx, q, &org.ID, actor, "org.updated", org.ID, map[string]any{"slug": org.Slug, "name": org.Name, "issueKey": issueKey(org)})
	})
	return version, err
}

// SetVisibility makes the organization public, granting Anonymous Visitor there, or private, taking every role
// Anonymous holds there and on its repositories, so they all go private together, if it is at expected (any with
// orgs.AnyVersion). It holds the organization's row, as a repository turned public does, so none turns public while
// its organization goes private, records the change, and answers the organization's version since: the same when it
// had that visibility already.
func (s *OrgStore) SetVisibility(ctx context.Context, actor, orgID uuid.UUID, visibility orgs.Visibility, expected int64) (int64, error) {
	var version int64
	err := s.transact(ctx, s.db.In(orgID), "setting the organization's visibility", actor, func(ctx context.Context, q *queries.Queries) error {
		current, err := q.LockOrganizationVersion(ctx, orgID)
		if err != nil {
			return wrapOrg("locking the organization", err)
		}
		if expected != orgs.AnyVersion && expected != current {
			return orgs.ErrChanged
		}
		var changed bool
		if visibility == orgs.VisibilityPublic {
			changed, err = publish(ctx, q, actor, orgID)
		} else {
			changed, err = unpublish(ctx, q, actor, orgID)
		}
		if err != nil || !changed {
			version = current
			return err
		}
		if version, err = q.BumpOrganizationVersion(ctx, orgID); err != nil {
			return wrapOrg("counting the change in the organization's version", err)
		}
		return nil
	})
	return version, err
}

// publish grants Anonymous Visitor at the organization and records it, and answers whether it did: not when Anonymous
// held it already.
func publish(ctx context.Context, q *queries.Queries, actor, orgID uuid.UUID) (bool, error) {
	grantedCount, err := q.InsertGrant(ctx, queries.InsertGrantParams{
		PrincipalID: auth.AnonymousID, RoleID: auth.RoleVisitor, Scope: string(auth.ScopeOrganization), ScopeID: &orgID, Source: string(auth.SourceGrant),
	})
	if err != nil {
		return false, fmt.Errorf("granting Anonymous Visitor: %w", err)
	}
	if grantedCount == 0 {
		return false, nil
	}
	return true, orgEvent(ctx, q, &orgID, actor, "org.visibility_changed", orgID, map[string]any{"visibility": orgs.VisibilityPublic})
}

// unpublish takes every role Anonymous holds at the organization and on its repositories, records each that was
// public, the organization first, then each repository, which went private because its organization did, and answers
// whether any was.
func unpublish(ctx context.Context, q *queries.Queries, actor, orgID uuid.UUID) (bool, error) {
	revoked, err := q.DeleteAnonymousGrants(ctx, auth.AnonymousID, orgID)
	if err != nil {
		return false, fmt.Errorf("revoking Anonymous's roles: %w", err)
	}
	slices.SortFunc(revoked, func(a, b queries.DeleteAnonymousGrantsRow) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.ScopeID.String(), b.ScopeID.String()))
	})
	for _, g := range revoked {
		kind, details := "org.visibility_changed", map[string]any{"visibility": orgs.VisibilityPrivate}
		if g.Scope == string(auth.ScopeRepository) {
			kind, details["because"] = "repo.visibility_changed", "organization"
		}
		if err := orgEvent(ctx, q, &orgID, actor, kind, *g.ScopeID, details); err != nil {
			return false, err
		}
	}
	return len(revoked) > 0, nil
}

// PublicAccess reads what the installation allows of public access.
func (s *OrgStore) PublicAccess(ctx context.Context) (orgs.PublicAccess, error) {
	return readPublicAccess(ctx, s.db.Everywhere(installation).Queries)
}

// OrganizationsOf lists the organizations a principal belongs to, by name: a user's memberships, and the one that
// owns a principal of an organization's, such as an API key.
func (s *OrgStore) OrganizationsOf(ctx context.Context, principalID uuid.UUID) ([]orgs.Organization, error) {
	rows, err := s.db.Everywhere(personal).OrganizationsOf(ctx, auth.AnonymousID, principalID)
	if err != nil {
		return nil, fmt.Errorf("listing the organizations: %w", err)
	}
	out := make([]orgs.Organization, 0, len(rows))
	for _, r := range rows {
		out = append(out, organization(r.Organization, r.Public))
	}
	return out, nil
}

// PrincipalNamed finds the person or the agent that holds username, wherever it belongs, or orgs.ErrNotFound.
func (s *OrgStore) PrincipalNamed(ctx context.Context, username string) (auth.Principal, error) {
	row, err := s.db.Everywhere(addresses).PrincipalNamed(ctx, username)
	if err != nil {
		return auth.Principal{}, wrapOrg("finding who holds the username", err)
	}
	return userOf(row).Principal, nil
}

// CreatedCount counts the organizations the user created for themselves that still exist.
func (s *OrgStore) CreatedCount(ctx context.Context, userID uuid.UUID) (int64, error) {
	createdCount, err := s.db.Everywhere(personal).CountCreatedOrganizations(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("counting the organizations the user created: %w", err)
	}
	return createdCount, nil
}

// role is the domain's view of a roles row.
func role(r queries.Role) orgs.Role {
	out := orgs.Role{ID: r.ID, Name: r.Name, Description: r.Description, Permissions: r.Permissions, BuiltIn: r.BuiltIn}
	if r.OrgID != nil {
		out.OrgID = *r.OrgID
	}
	return out
}

// rolesHeld lists the roles each principal holds at the organization.
func (s *OrgStore) rolesHeld(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID][]orgs.Role, error) {
	rows, err := s.db.In(orgID).OrganizationGrants(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the organization's grants: %w", err)
	}
	rolesByPrincipal := map[uuid.UUID][]orgs.Role{}
	for _, r := range rows {
		rolesByPrincipal[r.PrincipalID] = append(rolesByPrincipal[r.PrincipalID], role(r.Role))
	}
	return rolesByPrincipal, nil
}

// Members lists the organization's members with the roles they hold there, by display name.
func (s *OrgStore) Members(ctx context.Context, orgID uuid.UUID) ([]orgs.Member, error) {
	rows, err := s.db.In(orgID).Members(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the members: %w", err)
	}
	rolesByPrincipal, err := s.rolesHeld(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]orgs.Member, 0, len(rows))
	for _, r := range rows {
		out = append(out, orgs.Member{UserID: r.UserID, DisplayName: r.DisplayName, Username: orEmpty(r.Username), Email: r.Email, JoinedAt: r.JoinedAt, Roles: rolesByPrincipal[r.UserID]})
	}
	return out, nil
}

// Member finds one member with their roles.
func (s *OrgStore) Member(ctx context.Context, orgID, userID uuid.UUID) (orgs.Member, error) {
	members, err := s.Members(ctx, orgID)
	if err != nil {
		return orgs.Member{}, err
	}
	for _, m := range members {
		if m.UserID == userID {
			return m, nil
		}
	}
	return orgs.Member{}, orgs.ErrNotFound
}

// MemberByEmail finds the member who holds email, verified.
func (s *OrgStore) MemberByEmail(ctx context.Context, orgID uuid.UUID, email string) (uuid.UUID, error) {
	id, err := s.db.In(orgID).MemberByEmail(ctx, orgID, email)
	if err != nil {
		return uuid.Nil, wrapOrg("finding the member", err)
	}
	return id, nil
}

// Leave drops the member and every role they hold at the organization, on its repositories and on its secrets; actor is
// who did it.
// The organization's row is locked first, so two Owners leaving at once can't both go: the last one gets ErrLastOwner.
func (s *OrgStore) Leave(ctx context.Context, actor uuid.UUID, orgID, userID uuid.UUID, _ time.Time) error {
	return s.transact(ctx, s.db.In(orgID), "dropping the member", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		if err := notLastOwner(ctx, q, orgID, userID); err != nil {
			return err
		}
		deletedCount, err := q.DeleteMembership(ctx, orgID, userID)
		if err != nil {
			return fmt.Errorf("deleting the membership: %w", err)
		}
		if deletedCount == 0 {
			return orgs.ErrNotFound
		}
		if err := dropGrants(ctx, q, orgID, userID); err != nil {
			return err
		}
		if err := dropPending(ctx, q, orgID, userID); err != nil {
			return err
		}
		kind := "member.removed"
		if actor == userID {
			kind = "member.left"
		}
		return orgEvent(ctx, q, &orgID, actor, kind, userID, nil)
	})
}

// dropGrants takes every role userID holds at the organization, on its repositories, secrets, artifacts and issues.
func dropGrants(ctx context.Context, q *queries.Queries, orgID, userID uuid.UUID) error {
	if _, err := q.DeleteScopeGrants(ctx, userID, string(auth.ScopeOrganization), orgID); err != nil {
		return fmt.Errorf("deleting the grants: %w", err)
	}
	if _, err := q.DeleteRepositoryGrantsAt(ctx, userID, orgID); err != nil {
		return fmt.Errorf("deleting the grants on the organization's repositories: %w", err)
	}
	if _, err := q.DeleteSecretGrantsAt(ctx, userID, orgID); err != nil {
		return fmt.Errorf("deleting the grants on the organization's secrets: %w", err)
	}
	if _, err := q.DeleteArtifactGrantsAt(ctx, userID, orgID); err != nil {
		return fmt.Errorf("deleting the grants on the organization's artifacts: %w", err)
	}
	if _, err := q.DeleteIssueGrantsAt(ctx, userID, orgID); err != nil {
		return fmt.Errorf("deleting the grants on the organization's issues: %w", err)
	}
	return nil
}

// notLastOwner refuses to drop userID when they are the one Owner the organization has.
func notLastOwner(ctx context.Context, q *queries.Queries, orgID, userID uuid.UUID) error {
	owner, err := q.HoldsRole(ctx, userID, auth.RoleOwner, orgID)
	if err != nil {
		return fmt.Errorf("reading the member's roles: %w", err)
	}
	if !owner {
		return nil
	}
	owners, err := q.CountRoleHolders(ctx, auth.RoleOwner, orgID)
	if err != nil {
		return fmt.Errorf("counting the Owners: %w", err)
	}
	if owners <= 1 {
		return orgs.ErrLastOwner
	}
	return nil
}

// invitation is the domain's view of an invitations row with its organization's slug and name and its role's name.
func invitation(i queries.Invitation, slug, name, roleName string) orgs.Invitation {
	out := orgs.Invitation{ID: i.ID, OrgID: i.OrgID, OrgSlug: slug, OrgName: name, Email: i.Email, RoleID: i.RoleID, RoleName: roleName,
		State: orgs.State(i.State), CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
	if i.InvitedBy != nil { // gone with the API key that invited
		out.InvitedBy = *i.InvitedBy
	}
	return out
}

// Invite records the invitation. It holds the organization's lock and reads the role under it, as every grant does,
// so a role being deleted isn't offered meanwhile.
func (s *OrgStore) Invite(ctx context.Context, actor uuid.UUID, inv orgs.Invitation) error {
	return s.transact(ctx, s.db.In(inv.OrgID), "recording the invitation", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, inv.OrgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		if _, err := q.Role(ctx, inv.RoleID); err != nil {
			return wrapOrg("reading the role", err)
		}
		if _, err := q.DeleteExpiredInvitationTo(ctx, inv.OrgID, inv.Email, inv.CreatedAt); err != nil {
			return fmt.Errorf("dropping an expired invitation: %w", err)
		}
		if err := q.InsertInvitation(ctx, queries.InsertInvitationParams{
			ID: inv.ID, OrgID: inv.OrgID, Email: inv.Email, RoleID: inv.RoleID, InvitedBy: &inv.InvitedBy,
			CreatedAt: inv.CreatedAt, ExpiresAt: inv.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("inserting the invitation: %w", err)
		}
		return orgEvent(ctx, q, &inv.OrgID, actor, "invitation.made", inv.ID, map[string]any{"email": inv.Email, "role": inv.RoleID})
	})
}

// Invitation finds an invitation.
func (s *OrgStore) Invitation(ctx context.Context, id uuid.UUID) (orgs.Invitation, error) {
	row, err := s.db.Of(Invitations, id).Invitation(ctx, id)
	if err != nil {
		return orgs.Invitation{}, wrapOrg("reading the invitation", err)
	}
	return invitation(row.Invitation, row.Slug, row.Name, row.RoleName), nil
}

// Invitations lists the organization's pending invitations at now, oldest first.
func (s *OrgStore) Invitations(ctx context.Context, orgID uuid.UUID, now time.Time) ([]orgs.Invitation, error) {
	rows, err := s.db.In(orgID).PendingInvitations(ctx, orgID, now)
	if err != nil {
		return nil, fmt.Errorf("listing the invitations: %w", err)
	}
	out := make([]orgs.Invitation, 0, len(rows))
	for _, r := range rows {
		out = append(out, invitation(r.Invitation, r.Slug, r.Name, r.RoleName))
	}
	return out, nil
}

// InvitationsFor lists the pending invitations to any of emails at now, oldest first.
func (s *OrgStore) InvitationsFor(ctx context.Context, emails []string, now time.Time) ([]orgs.Invitation, error) {
	rows, err := s.db.Everywhere(personal).InvitationsFor(ctx, emails, now)
	if err != nil {
		return nil, fmt.Errorf("listing the invitations: %w", err)
	}
	out := make([]orgs.Invitation, 0, len(rows))
	for _, r := range rows {
		out = append(out, invitation(r.Invitation, r.Slug, r.Name, r.RoleName))
	}
	return out, nil
}

// closeInvitation ends a pending invitation as state, at `at` by actor.
func closeInvitation(ctx context.Context, q *queries.Queries, actor uuid.UUID, inv orgs.Invitation, state orgs.State, at time.Time) error {
	closedCount, err := q.CloseInvitation(ctx, queries.CloseInvitationParams{ID: inv.ID, State: string(state), DecidedAt: &at, DecidedBy: &actor})
	if err != nil {
		return fmt.Errorf("closing the invitation: %w", err)
	}
	if closedCount == 0 {
		return orgs.ErrNotFound
	}
	return orgEvent(ctx, q, &inv.OrgID, actor, "invitation."+string(state), inv.ID, map[string]any{"email": inv.Email})
}

// Accept makes the invitee a member with the invitation's role, closes the invitation, and records both. It takes
// the organization's lock before touching the invitation, the order DeleteRole uses, so the two can't deadlock.
func (s *OrgStore) Accept(ctx context.Context, actor uuid.UUID, inv orgs.Invitation, userID uuid.UUID, at time.Time) error {
	return s.transact(ctx, s.db.In(inv.OrgID), "accepting the invitation", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, inv.OrgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		if err := closeInvitation(ctx, q, actor, inv, orgs.StateAccepted, at); err != nil {
			return err
		}
		return join(ctx, q, inv.OrgID, actor, userID, inv.RoleID, at, "invitation")
	})
}

// CloseInvitation ends a pending invitation as state.
func (s *OrgStore) CloseInvitation(ctx context.Context, actor uuid.UUID, id uuid.UUID, state orgs.State, at time.Time) error {
	inv, err := s.Invitation(ctx, id)
	if err != nil {
		return err
	}
	return s.transact(ctx, s.db.Of(Invitations, id), "closing the invitation", actor, func(ctx context.Context, q *queries.Queries) error {
		return closeInvitation(ctx, q, actor, inv, state, at)
	})
}

// joinRequest is the domain's view of a join_requests row with its organization's and user's names and the user's
// username.
func joinRequest(j queries.JoinRequest, slug, name, userName string, userUsername *string) orgs.JoinRequest {
	return orgs.JoinRequest{ID: j.ID, OrgID: j.OrgID, OrgSlug: slug, OrgName: name, UserID: j.UserID, UserName: userName,
		UserUsername: orEmpty(userUsername), Note: j.Note, State: orgs.State(j.State), CreatedAt: j.CreatedAt, ExpiresAt: j.ExpiresAt}
}

// Request records the join request.
func (s *OrgStore) Request(ctx context.Context, actor uuid.UUID, req orgs.JoinRequest) error {
	return s.transact(ctx, s.db.In(req.OrgID), "recording the request", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.DeleteExpiredJoinRequestOf(ctx, req.OrgID, req.UserID, req.CreatedAt); err != nil {
			return fmt.Errorf("dropping an expired request: %w", err)
		}
		if err := q.InsertJoinRequest(ctx, queries.InsertJoinRequestParams{
			ID: req.ID, OrgID: req.OrgID, UserID: req.UserID, Note: req.Note, CreatedAt: req.CreatedAt, ExpiresAt: req.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("inserting the request: %w", err)
		}
		return orgEvent(ctx, q, &req.OrgID, actor, "join_request.made", req.ID, nil)
	})
}

// JoinRequest finds a join request.
func (s *OrgStore) JoinRequest(ctx context.Context, id uuid.UUID) (orgs.JoinRequest, error) {
	row, err := s.db.Of(JoinRequests, id).JoinRequest(ctx, id)
	if err != nil {
		return orgs.JoinRequest{}, wrapOrg("reading the request", err)
	}
	return joinRequest(row.JoinRequest, row.Slug, row.Name, row.DisplayName, row.Username), nil
}

// JoinRequests lists the organization's pending requests at now, oldest first.
func (s *OrgStore) JoinRequests(ctx context.Context, orgID uuid.UUID, now time.Time) ([]orgs.JoinRequest, error) {
	rows, err := s.db.In(orgID).PendingJoinRequests(ctx, orgID, now)
	if err != nil {
		return nil, fmt.Errorf("listing the requests: %w", err)
	}
	out := make([]orgs.JoinRequest, 0, len(rows))
	for _, r := range rows {
		out = append(out, joinRequest(r.JoinRequest, r.Slug, r.Name, r.DisplayName, r.Username))
	}
	return out, nil
}

// JoinRequestsOf lists the user's pending requests at now, oldest first.
func (s *OrgStore) JoinRequestsOf(ctx context.Context, userID uuid.UUID, now time.Time) ([]orgs.JoinRequest, error) {
	rows, err := s.db.Everywhere(personal).JoinRequestsOf(ctx, userID, now)
	if err != nil {
		return nil, fmt.Errorf("listing the requests: %w", err)
	}
	out := make([]orgs.JoinRequest, 0, len(rows))
	for _, r := range rows {
		out = append(out, joinRequest(r.JoinRequest, r.Slug, r.Name, r.DisplayName, r.Username))
	}
	return out, nil
}

// closeJoinRequest ends a pending request as state, at `at` by actor.
func closeJoinRequest(ctx context.Context, q *queries.Queries, actor uuid.UUID, req orgs.JoinRequest, state orgs.State, at time.Time) error {
	closedCount, err := q.CloseJoinRequest(ctx, queries.CloseJoinRequestParams{ID: req.ID, State: string(state), DecidedAt: &at, DecidedBy: &actor})
	if err != nil {
		return fmt.Errorf("closing the request: %w", err)
	}
	if closedCount == 0 {
		return orgs.ErrNotFound
	}
	return orgEvent(ctx, q, &req.OrgID, actor, "join_request."+string(state), req.ID, map[string]any{"user": req.UserID})
}

// Approve makes the requester a member with roleID, closes the request, and records both.
func (s *OrgStore) Approve(ctx context.Context, actor uuid.UUID, req orgs.JoinRequest, roleID uuid.UUID, at time.Time) error {
	return s.transact(ctx, s.db.In(req.OrgID), "approving the request", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := closeJoinRequest(ctx, q, actor, req, orgs.StateApproved, at); err != nil {
			return err
		}
		return join(ctx, q, req.OrgID, actor, req.UserID, roleID, at, "request")
	})
}

// CloseJoinRequest ends a pending request as state.
func (s *OrgStore) CloseJoinRequest(ctx context.Context, actor uuid.UUID, id uuid.UUID, state orgs.State, at time.Time) error {
	req, err := s.JoinRequest(ctx, id)
	if err != nil {
		return err
	}
	return s.transact(ctx, s.db.Of(JoinRequests, id), "closing the request", actor, func(ctx context.Context, q *queries.Queries) error {
		return closeJoinRequest(ctx, q, actor, req, state, at)
	})
}

// Role finds a role.
func (s *OrgStore) Role(ctx context.Context, id uuid.UUID) (orgs.Role, error) {
	r, err := s.db.Of(Roles, id).Role(ctx, id)
	if err != nil {
		return orgs.Role{}, wrapOrg("reading the role", err)
	}
	return role(r), nil
}

// Roles lists the roles granted at the organization: the built-in organization roles first, then its own, each with
// how many principals hold it there; for uuid.Nil, the built-in ones alone. Visitor, which Anonymous alone holds and
// nobody grants, isn't among them.
func (s *OrgStore) Roles(ctx context.Context, orgID uuid.UUID) ([]orgs.Role, error) {
	rows, err := s.db.In(orgID).OrganizationRoles(ctx, orgID, auth.AnonymousRoles)
	if err != nil {
		return nil, fmt.Errorf("listing the roles: %w", err)
	}
	holders, err := s.db.In(orgID).RoleHolders(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("counting the roles' holders: %w", err)
	}
	holderCounts := make(map[uuid.UUID]int, len(holders))
	for _, h := range holders {
		holderCounts[h.RoleID] = int(h.Holders)
	}
	out := make([]orgs.Role, 0, len(rows))
	for _, r := range rows {
		each := role(r)
		each.HolderCount = holderCounts[r.ID]
		out = append(out, each)
	}
	return out, nil
}

// CreateRole records a custom role of its organization.
func (s *OrgStore) CreateRole(ctx context.Context, actor uuid.UUID, r orgs.Role) error {
	return s.transact(ctx, s.db.In(r.OrgID), "creating the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.InsertRole(ctx, queries.InsertRoleParams{ID: r.ID, Name: r.Name, Description: r.Description, Permissions: r.Permissions, OrgID: &r.OrgID}); err != nil {
			return fmt.Errorf("inserting the role: %w", err)
		}
		return orgEvent(ctx, q, &r.OrgID, actor, "role.created", r.ID, map[string]any{"name": r.Name, "permissions": r.Permissions})
	})
}

// UpdateRole rewrites one of its organization's own roles; a built-in or another organization's is not found. It
// holds the organization's lock, as every grant does, and refuses an edit that leaves an agent of the organization
// without a role there that reads it.
func (s *OrgStore) UpdateRole(ctx context.Context, actor uuid.UUID, r orgs.Role) error {
	return s.transact(ctx, s.db.In(r.OrgID), "updating the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, r.OrgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		updatedCount, err := q.UpdateRole(ctx, queries.UpdateRoleParams{ID: r.ID, OrgID: r.OrgID, Name: r.Name, Description: r.Description, Permissions: r.Permissions})
		if err != nil {
			return fmt.Errorf("updating the role: %w", err)
		}
		if updatedCount == 0 {
			return orgs.ErrNotFound
		}
		missing, err := q.AgentMissesOrganization(ctx, r.OrgID)
		if err != nil {
			return fmt.Errorf("checking the agents still see the organization: %w", err)
		}
		if missing {
			return orgs.ErrAgentSeesOrganization
		}
		return orgEvent(ctx, q, &r.OrgID, actor, "role.updated", r.ID, map[string]any{"name": r.Name, "permissions": r.Permissions})
	})
}

// DeleteRole deletes one of the organization's own roles that nobody holds, cancelling the invitations that offered
// it. The organization's row is locked first, and every grant takes that lock too, so no grant of the role lands
// between the check and the deletion.
func (s *OrgStore) DeleteRole(ctx context.Context, actor uuid.UUID, orgID, roleID uuid.UUID, at time.Time) error {
	return s.transact(ctx, s.db.In(orgID), "deleting the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		inUse, err := q.RoleInUse(ctx, roleID)
		if err != nil {
			return fmt.Errorf("checking the role's grants: %w", err)
		}
		if inUse {
			return orgs.ErrRoleInUse
		}
		deletedCount, err := q.DeleteRole(ctx, roleID, orgID)
		if err != nil {
			return fmt.Errorf("deleting the role: %w", err)
		}
		if deletedCount == 0 {
			return orgs.ErrNotFound
		}
		cancelled, err := q.CancelInvitationsOfRole(ctx, queries.CancelInvitationsOfRoleParams{OrgID: orgID, RoleID: roleID, DecidedAt: &at, DecidedBy: &actor})
		if err != nil {
			return fmt.Errorf("cancelling the role's invitations: %w", err)
		}
		for _, inv := range cancelled {
			if err := orgEvent(ctx, q, &orgID, actor, "invitation.cancelled", inv.ID, map[string]any{"email": inv.Email, "role": roleID}); err != nil {
				return err
			}
		}
		return orgEvent(ctx, q, &orgID, actor, "role.deleted", roleID, map[string]any{"invitationsCancelled": len(cancelled)})
	})
}

// GrantRole gives the member the role at the organization. It holds the organization's lock, so the role can't be
// deleted meanwhile: one deleted first is not found.
func (s *OrgStore) GrantRole(ctx context.Context, actor uuid.UUID, orgID, userID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.In(orgID), "granting the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		if _, err := q.Role(ctx, roleID); err != nil {
			return wrapOrg("reading the role", err)
		}
		grantedCount, err := q.InsertGrant(ctx, queries.InsertGrantParams{
			PrincipalID: userID, RoleID: roleID, Scope: string(auth.ScopeOrganization), ScopeID: &orgID, Source: string(auth.SourceGrant),
		})
		if err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		if grantedCount == 0 {
			return orgs.ErrGranted
		}
		return orgEvent(ctx, q, &orgID, actor, "role.granted", userID, map[string]any{"role": roleID})
	})
}

// RevokeRole takes the role from the member at the organization. The organization's row is locked first, so the Owner
// role can't be taken from two Owners at once and leave none.
func (s *OrgStore) RevokeRole(ctx context.Context, actor uuid.UUID, orgID, userID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.In(orgID), "revoking the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return wrapOrg("locking the organization", err)
		}
		if roleID == auth.RoleOwner {
			if err := notLastOwner(ctx, q, orgID, userID); err != nil {
				return err
			}
		}
		revokedCount, err := q.DeleteOrganizationGrant(ctx, userID, roleID, orgID)
		if err != nil {
			return fmt.Errorf("deleting the grant: %w", err)
		}
		if revokedCount == 0 {
			return orgs.ErrNotFound
		}
		return orgEvent(ctx, q, &orgID, actor, "role.revoked", userID, map[string]any{"role": roleID})
	})
}

// DeleteExpired deletes the invitations and join requests that expired before now.
func (s *OrgStore) DeleteExpired(ctx context.Context, now time.Time) (invitations, requests int64, err error) {
	if invitations, err = s.db.Everywhere(maintenance).DeleteExpiredInvitations(ctx, now); err != nil {
		return 0, 0, fmt.Errorf("deleting expired invitations: %w", err)
	}
	if requests, err = s.db.Everywhere(maintenance).DeleteExpiredJoinRequests(ctx, now); err != nil {
		return 0, 0, fmt.Errorf("deleting expired join requests: %w", err)
	}
	return invitations, requests, nil
}
