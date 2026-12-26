package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// RepoStore keeps repositories' rows (db/migrations/00010_repositories.sql): repos.Store on PostgreSQL, through the
// queries sqlc generates from db/queries.
type RepoStore struct {
	db *DB
}

// NewRepoStore returns repositories' store on pool's database.
func NewRepoStore(pool *pgxpool.Pool) *RepoStore {
	return &RepoStore{db: newDB(pool)}
}

var _ repos.Store = (*RepoStore)(nil)

// repoConflicts maps the constraints a unique violation names to the domain's errors.
var repoConflicts = map[string]error{
	"repositories_live_slug": repos.ErrSlugTaken,
}

// transact runs fn in a transaction that acts for actor (transact), mapping a conflict to the domain's error.
func (s *RepoStore) transact(ctx context.Context, scope Scope, what string, actor uuid.UUID, fn func(ctx context.Context, q *queries.Queries) error) error {
	err := scope.Transact(ctx, what, actor, fn)
	var conflict *ConflictError
	if errors.As(err, &conflict) {
		if domain, ok := repoConflicts[conflict.Constraint]; ok {
			return domain
		}
	}
	return err
}

// wrapRepo returns repos.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapRepo(what string, err error) error {
	if errors.Is(wrap(what, err), auth.ErrNotFound) {
		return repos.ErrNotFound
	}
	return wrap(what, err)
}

// repository is the domain's view of a repositories row, with the visibility visibilities gives it: Public where it
// says true, Internal where it says false, and Private where it says nothing.
func repository(r queries.Repository, visibilities map[uuid.UUID]bool) repos.Repository {
	out := repos.Repository{ID: r.ID, OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, Description: r.Description,
		ObjectFormat: r.ObjectFormat, CreatedAt: r.CreatedAt, Visibility: repos.VisibilityPrivate}
	if r.CreatedBy != nil {
		out.CreatedBy = *r.CreatedBy
	}
	if public, ok := visibilities[r.ID]; ok {
		out.Visibility = repos.VisibilityInternal
		if public {
			out.Visibility = repos.VisibilityPublic
		}
	}
	return out
}

// visibilities says which of the organization's repositories aren't Private, each true when it is Public.
func (s *RepoStore) visibilities(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := s.db.In(orgID).RepositoryVisibilities(ctx, auth.RoleOwner, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories' visibilities: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Public
	}
	return out, nil
}

// Create makes the repository, claims its slug, makes its creator its Maintainer, and records it: under a lock of its
// organization's, an organization that holds limit repositories already is refused with a *limits.ExceededError; 0
// caps nothing.
func (s *RepoStore) Create(ctx context.Context, actor uuid.UUID, repo repos.Repository, limit int64) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "creating the repository", actor, func(ctx context.Context, q *queries.Queries) error {
		if limit > 0 {
			if err := lockLimit(ctx, q, limits.KindRepositories, repo.OrgID); err != nil {
				return err
			}
			repositoryCount, err := q.CountRepositories(ctx, repo.OrgID)
			if err != nil {
				return fmt.Errorf("counting the organization's repositories: %w", err)
			}
			if limits.Exceeds(limit, repositoryCount, 1) {
				return &limits.ExceededError{Kind: limits.KindRepositories, Limit: limit, Used: repositoryCount, Adding: 1}
			}
		}
		if err := q.InsertRepository(ctx, queries.InsertRepositoryParams{
			ID: repo.ID, OrgID: repo.OrgID, Slug: repo.Slug, Name: repo.Name, Description: repo.Description,
			ObjectFormat: repo.ObjectFormat, CreatedBy: &repo.CreatedBy, CreatedAt: repo.CreatedAt,
		}); err != nil {
			return fmt.Errorf("inserting the repository: %w", err)
		}
		if err := q.ClaimRepositorySlug(ctx, repo.OrgID, repo.Slug, repo.ID); err != nil {
			return fmt.Errorf("claiming the slug: %w", err)
		}
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{
			PrincipalID: repo.CreatedBy, RoleID: auth.RoleMaintainer, Scope: string(auth.ScopeRepository), ScopeID: &repo.ID, Source: string(auth.SourceGrant),
		}); err != nil {
			return fmt.Errorf("granting its creator Maintainer: %w", err)
		}
		return orgEvent(ctx, q, &repo.OrgID, actor, "repo.created", repo.ID, map[string]any{"slug": repo.Slug, "name": repo.Name})
	})
}

// BySlug finds one of the organization's repositories by any slug it has had there.
func (s *RepoStore) BySlug(ctx context.Context, orgID uuid.UUID, slug string) (repos.Repository, error) {
	row, err := s.db.In(orgID).RepositoryBySlug(ctx, orgID, slug)
	if err != nil {
		return repos.Repository{}, wrapRepo("finding the repository", err)
	}
	visibilities, err := s.visibilities(ctx, orgID)
	if err != nil {
		return repos.Repository{}, err
	}
	return repository(row.Repository, visibilities), nil
}

// ByPath finds a repository by its organization's slug and its own, each one it has or had.
func (s *RepoStore) ByPath(ctx context.Context, orgSlug, slug string) (repos.Repository, error) {
	row, err := s.db.Everywhere("finding a repository by its path, before its organization is known").RepositoryByPath(ctx, orgSlug, slug)
	if err != nil {
		return repos.Repository{}, wrapRepo("finding the repository", err)
	}
	visibilities, err := s.visibilities(ctx, row.Repository.OrgID)
	if err != nil {
		return repos.Repository{}, err
	}
	return repository(row.Repository, visibilities), nil
}

// ByID finds a repository, unless it is being deleted.
func (s *RepoStore) ByID(ctx context.Context, id uuid.UUID) (repos.Repository, error) {
	row, err := s.db.Of(Repositories, id).RepositoryByID(ctx, id)
	if err != nil {
		return repos.Repository{}, wrapRepo("finding the repository", err)
	}
	if row.DeletingAt != nil {
		return repos.Repository{}, repos.ErrNotFound
	}
	visibilities, err := s.visibilities(ctx, row.OrgID)
	if err != nil {
		return repos.Repository{}, err
	}
	return repository(row, visibilities), nil
}

// Among lists those of ids that are the organization's repositories, by slug.
func (s *RepoStore) Among(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]repos.Repository, error) {
	rows, err := s.db.In(orgID).RepositoriesAmong(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories: %w", err)
	}
	visibilities, err := s.visibilities(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make([]repos.Repository, 0, len(rows))
	for _, r := range rows {
		out = append(out, repository(r, visibilities))
	}
	return out, nil
}

// Summaries sums up those of ids that are the organization's repositories, by ID.
func (s *RepoStore) Summaries(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]repos.Summary, error) {
	rows, err := s.db.In(orgID).RepositorySummaries(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("summing up the repositories: %w", err)
	}
	out := make(map[uuid.UUID]repos.Summary, len(rows))
	for _, r := range rows {
		summary := repos.Summary{OpenBranches: int(r.OpenBranches), ReadyBranches: int(r.ReadyBranches), Main: repos.MainStatus(r.MainStatus), Working: r.Working,
			Icon: r.Icon}
		if r.LastPushAt != nil {
			summary.LastPushAt = *r.LastPushAt
		}
		out[r.RepoID] = summary
	}
	return out, nil
}

// Usage counts the organization's repositories and sums the bytes of their active packs and of its runs' artifacts, and lists those of ids that
// are its repositories, by slug, each with the bytes of its own.
func (s *RepoStore) Usage(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (limits.Usage, []repos.RepositoryUsage, error) {
	usage, err := s.db.In(orgID).OrganizationUsage(ctx, orgID)
	if err != nil {
		return limits.Usage{}, nil, fmt.Errorf("counting the organization's usage: %w", err)
	}
	among, err := s.Among(ctx, orgID, ids)
	if err != nil {
		return limits.Usage{}, nil, err
	}
	rows, err := s.db.In(orgID).RepositoriesGitData(ctx, orgID, ids)
	if err != nil {
		return limits.Usage{}, nil, fmt.Errorf("summing the repositories' Git data: %w", err)
	}
	sizes := make(map[uuid.UUID]int64, len(rows))
	for _, r := range rows {
		sizes[r.RepoID] = r.GitData
	}
	byRepository := make([]repos.RepositoryUsage, 0, len(among))
	for _, r := range among {
		byRepository = append(byRepository, repos.RepositoryUsage{Repository: r, GitData: sizes[r.ID]})
	}
	return limits.Usage{Repositories: usage.Repositories, GitData: usage.GitData, Artifacts: usage.Artifacts, RunArtifacts: usage.RunArtifacts}, byRepository, nil
}

// Update writes the repository's settings and claims its slug, keeping the old one as a redirect.
func (s *RepoStore) Update(ctx context.Context, actor uuid.UUID, repo repos.Repository) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "updating the repository", actor, func(ctx context.Context, q *queries.Queries) error {
		n, err := q.UpdateRepository(ctx, queries.UpdateRepositoryParams{
			ID: repo.ID, Slug: repo.Slug, Name: repo.Name, Description: repo.Description,
		})
		if err != nil {
			return fmt.Errorf("updating the repository: %w", err)
		}
		if n == 0 {
			return repos.ErrNotFound
		}
		if err := q.ClaimRepositorySlug(ctx, repo.OrgID, repo.Slug, repo.ID); err != nil {
			return fmt.Errorf("claiming the slug: %w", err)
		}
		return orgEvent(ctx, q, &repo.OrgID, actor, "repo.updated", repo.ID, map[string]any{"slug": repo.Slug, "name": repo.Name})
	})
}

// Access lists the principals holding roles on the repository, by display name, each with its grants on it, then
// its roles at its organization.
func (s *RepoStore) Access(ctx context.Context, repoID uuid.UUID) ([]repos.Access, error) {
	rows, err := s.db.Of(Repositories, repoID).RepositoryGrants(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the repository's grants: %w", err)
	}
	var out []repos.Access
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Principal.ID != r.PrincipalID {
			out = append(out, repos.Access{Principal: repos.Principal{ID: r.PrincipalID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName,
				Username: orEmpty(r.Username)}})
		}
		last := &out[len(out)-1]
		through := repos.ThroughRepository
		if r.Scope == string(auth.ScopeOrganization) {
			through = repos.ThroughOrganization
		}
		last.Grants = append(last.Grants, repos.Grant{Role: role(r.Role), Through: through, Since: r.CreatedAt})
	}
	return out, nil
}

// Roles lists the built-in repository roles, then the organization's own; never Public reader, which Anonymous alone
// holds and nobody grants.
func (s *RepoStore) Roles(ctx context.Context, orgID uuid.UUID) ([]orgs.Role, error) {
	rows, err := s.db.In(orgID).RepositoryRoles(ctx, orgID, auth.AnonymousRoles)
	if err != nil {
		return nil, fmt.Errorf("listing the roles: %w", err)
	}
	out := make([]orgs.Role, 0, len(rows))
	for _, r := range rows {
		out = append(out, role(r))
	}
	return out, nil
}

// Principal finds one of the organization's members or API keys.
func (s *RepoStore) Principal(ctx context.Context, orgID, principalID uuid.UUID) (repos.Principal, error) {
	row, err := s.db.In(orgID).Grantee(ctx, principalID, orgID)
	if err != nil {
		return repos.Principal{}, wrapRepo("finding the principal", err)
	}
	return repos.Principal{ID: row.ID, Kind: auth.Kind(row.Kind), DisplayName: row.DisplayName, Username: orEmpty(row.Username),
		Declared: row.Declared}, nil
}

// Grant gives the principal the role on the repository. It holds the organization's lock, as every grant does, so
// the role can't be deleted meanwhile: one deleted first is not found.
func (s *RepoStore) Grant(ctx context.Context, actor uuid.UUID, repo repos.Repository, principalID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "granting the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, repo.OrgID); err != nil {
			return wrapRepo("locking the organization", err)
		}
		if _, err := q.Role(ctx, roleID); err != nil {
			return wrapRepo("reading the role", err)
		}
		grantedCount, err := q.InsertGrant(ctx, queries.InsertGrantParams{
			PrincipalID: principalID, RoleID: roleID, Scope: string(auth.ScopeRepository), ScopeID: &repo.ID, Source: string(auth.SourceGrant),
		})
		if err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		if grantedCount == 0 {
			return repos.ErrGranted
		}
		return orgEvent(ctx, q, &repo.OrgID, actor, "repo.role_granted", principalID, map[string]any{"repo": repo.ID, "role": roleID})
	})
}

// SetVisibility makes the repository public, granting Anonymous Public reader on it, or takes Public reader from
// Anonymous there, and records it unless it had that visibility already. It holds its organization's row, as its
// organization going private does, and refuses with repos.ErrOrganizationPrivate a repository turned public while
// Anonymous holds no Visitor at its organization.
func (s *RepoStore) SetVisibility(ctx context.Context, actor uuid.UUID, repo repos.Repository, visibility repos.Visibility) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "setting the repository's visibility", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, repo.OrgID); err != nil {
			return wrapRepo("locking the organization", err)
		}
		changedCount, err := changePublicReader(ctx, q, repo, visibility)
		if err != nil || changedCount == 0 {
			return err
		}
		return orgEvent(ctx, q, &repo.OrgID, actor, "repo.visibility_changed", repo.ID, map[string]any{"visibility": visibility})
	})
}

// changePublicReader grants Anonymous Public reader on the repository for VisibilityPublic, once Anonymous holds Visitor
// at its organization (repos.ErrOrganizationPrivate before), or takes it for any other, and counts the grants it
// changed.
func changePublicReader(ctx context.Context, q *queries.Queries, repo repos.Repository, visibility repos.Visibility) (int64, error) {
	if visibility != repos.VisibilityPublic {
		revokedCount, err := q.DeleteRepositoryGrant(ctx, auth.AnonymousID, auth.RolePublicReader, repo.ID)
		if err != nil {
			return 0, fmt.Errorf("revoking Anonymous's Public reader: %w", err)
		}
		return revokedCount, nil
	}
	organizationPublic, err := q.HoldsRole(ctx, auth.AnonymousID, auth.RoleVisitor, repo.OrgID)
	if err != nil {
		return 0, fmt.Errorf("reading whether the organization is public: %w", err)
	}
	if !organizationPublic {
		return 0, repos.ErrOrganizationPrivate
	}
	grantedCount, err := q.InsertGrant(ctx, queries.InsertGrantParams{
		PrincipalID: auth.AnonymousID, RoleID: auth.RolePublicReader, Scope: string(auth.ScopeRepository), ScopeID: &repo.ID, Source: string(auth.SourceGrant),
	})
	if err != nil {
		return 0, fmt.Errorf("granting Anonymous Public reader: %w", err)
	}
	return grantedCount, nil
}

// PublicAccess reads what the installation allows of public access.
func (s *RepoStore) PublicAccess(ctx context.Context) (orgs.PublicAccess, error) {
	return readPublicAccess(ctx, s.db.Everywhere(installation).Queries)
}

// homeReads is why the home's public group spans organizations.
const homeReads = "the home lists the public repositories of every public organization, and reads only what a visitor reads of each"

// OrganizationsOf lists the live organizations the user belongs to.
func (s *RepoStore) OrganizationsOf(ctx context.Context, userID uuid.UUID) ([]orgs.Organization, error) {
	rows, err := s.db.Everywhere(personal).OrganizationsOf(ctx, auth.AnonymousID, userID)
	if err != nil {
		return nil, fmt.Errorf("listing the organizations of user %s: %w", userID, err)
	}
	out := make([]orgs.Organization, 0, len(rows))
	for _, r := range rows {
		out = append(out, organization(r.Organization, r.Public))
	}
	return out, nil
}

// PublicEntries lists at most limit of the public repositories of public organizations that were pushed to, without those of withoutIDs,
// after the cursor after when there is one, in the home's order. It is the one read of repositories that spans
// organizations: its query keeps to rows whose repository and organization are both public, and to the home's columns.
func (s *RepoStore) PublicEntries(ctx context.Context, withoutIDs []uuid.UUID, after *repos.HomeCursor, limit int) ([]repos.HomeEntry, error) {
	arg := queries.HomePublicRepositoriesParams{WithoutIds: withoutIDs, RowLimit: int32(limit)} //nolint:gosec // a page's size
	if arg.WithoutIds == nil {
		arg.WithoutIds = []uuid.UUID{}
	}
	if after != nil && after.PushedAt != nil {
		arg.Paged, arg.AfterPushedAt, arg.AfterOrgSlug, arg.AfterSlug = true, *after.PushedAt, after.OrganizationSlug, after.Slug
	} else if after != nil {
		return nil, nil // the page after a repository never pushed to, which the public group never lists
	}
	rows, err := s.db.Everywhere(homeReads).HomePublicRepositories(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("listing the public repositories: %w", err)
	}
	out := make([]repos.HomeEntry, 0, len(rows))
	for _, r := range rows {
		e := repos.HomeEntry{RepoID: r.ID, OrganizationSlug: r.OrgSlug, OrganizationName: r.OrgName, Slug: r.Slug, Name: r.Name,
			Description: r.Description, Visibility: repos.VisibilityPublic, PushedAt: r.PushedAt}
		out = append(out, e)
	}
	return out, nil
}

// Revoke takes the role from the principal on the repository.
func (s *RepoStore) Revoke(ctx context.Context, actor uuid.UUID, repo repos.Repository, principalID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "revoking the role", actor, func(ctx context.Context, q *queries.Queries) error {
		n, err := q.DeleteRepositoryGrant(ctx, principalID, roleID, repo.ID)
		if err != nil {
			return fmt.Errorf("deleting the grant: %w", err)
		}
		if n == 0 {
			return repos.ErrNotFound
		}
		return orgEvent(ctx, q, &repo.OrgID, actor, "repo.role_revoked", principalID, map[string]any{"repo": repo.ID, "role": roleID})
	})
}
