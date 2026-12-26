// Package repostest holds a fake of the repositories domain's port, for the tests of its service and of the adapters
// that serve it: a Store in memory over an orgstest.Store, which keeps the grants the authorizer reads.
package repostest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
)

// Store is a repos.Store in memory. Its grants and organizations are Orgs', so one authorizer over Orgs reads both.
// Fail, when set, fails every write.
type Store struct {
	Orgs  *orgstest.Store
	Repos map[uuid.UUID]repos.Repository
	// Slugs maps an organization and a slug, old or current, to its repository.
	Slugs map[[2]string]uuid.UUID
	// GitData is the bytes of each repository's active packs.
	GitData map[uuid.UUID]int64
	// ArtifactBytes is the bytes of every version of each organization's artifacts.
	ArtifactBytes map[uuid.UUID]int64
	// RunArtifacts is the bytes of the archives each organization's runs registered.
	RunArtifacts map[uuid.UUID]int64
	// RepoSummaries sum up the repositories; one missing sums up as none.
	RepoSummaries map[uuid.UUID]repos.Summary
	// Jobs are the job principals, the delivery targets and repositories' agents, by ID, each with its organization.
	Jobs map[uuid.UUID]Job
	// Deleting are the repositories being deleted, gone from Repos and Slugs, each with when it was deleted.
	Deleting map[uuid.UUID]repos.Purgeable
	// TerraformEnvironments counts each repository's live environments that hold Terraform roots.
	TerraformEnvironments map[uuid.UUID]int
	Events                []string
	Fail                  error
}

// Job is a job principal of an organization, or with Kind auth.KindTarget a delivery target.
type Job struct {
	OrgID    uuid.UUID
	Name     string
	Kind     auth.Kind
	Declared bool
}

var _ repos.Store = (*Store)(nil)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Repos: map[uuid.UUID]repos.Repository{}, Slugs: map[[2]string]uuid.UUID{}, GitData: map[uuid.UUID]int64{}, RepoSummaries: map[uuid.UUID]repos.Summary{}, Jobs: map[uuid.UUID]Job{},
		Deleting: map[uuid.UUID]repos.Purgeable{}, TerraformEnvironments: map[uuid.UUID]int{}}
}

func slugKey(orgID uuid.UUID, slug string) [2]string {
	return [2]string{orgID.String(), slug}
}

// shown is repo as the store answers it: Public while Anonymous holds a role on it and at its organization, Internal
// once someone besides its creator and the Owners reads it.
func (s *Store) shown(ctx context.Context, repo repos.Repository) repos.Repository {
	repo.Visibility = repos.VisibilityPrivate
	if s.anonymousHolds(auth.ScopeRepository, repo.ID) && s.anonymousHolds(auth.ScopeOrganization, repo.OrgID) {
		repo.Visibility = repos.VisibilityPublic
		return repo
	}
	for _, g := range s.Orgs.Grants {
		reaches := (g.Scope == auth.ScopeRepository && g.ScopeID == repo.ID) || (g.Scope == auth.ScopeOrganization && g.ScopeID == repo.OrgID)
		if !reaches || g.Principal == repo.CreatedBy || g.Principal == auth.AnonymousID ||
			slices.Contains(s.Orgs.Grants, orgstest.Grant{Principal: g.Principal, Role: auth.RoleOwner, Scope: auth.ScopeOrganization, ScopeID: repo.OrgID}) {
			continue
		}
		permissions, _ := s.Orgs.Permissions(ctx, g.Principal, auth.ScopeRepository, repo.ID) // the fake's Permissions never fails
		if slices.Contains(permissions, repos.PermRead) {
			repo.Visibility = repos.VisibilityInternal
		}
	}
	return repo
}

// Create records the repository with its creator as Maintainer, unless its organization holds limit repositories.
func (s *Store) Create(_ context.Context, _ uuid.UUID, repo repos.Repository, limit int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	repoCount := int64(0)
	for _, r := range s.Repos {
		if r.OrgID == repo.OrgID {
			repoCount++
		}
	}
	if limits.Exceeds(limit, repoCount, 1) {
		return &limits.ExceededError{Kind: limits.KindRepositories, Limit: limit, Used: repoCount, Adding: 1}
	}
	for _, r := range s.Repos {
		if r.OrgID == repo.OrgID && r.Slug == repo.Slug {
			return repos.ErrSlugTaken
		}
	}
	s.Repos[repo.ID], s.Slugs[slugKey(repo.OrgID, repo.Slug)] = repo, repo.ID
	s.Orgs.Repos[repo.ID] = repo.OrgID
	s.Orgs.Grant(repo.CreatedBy, auth.RoleMaintainer, auth.ScopeRepository, repo.ID)
	s.Events = append(s.Events, "repo.created")
	return nil
}

// BySlug finds one of the organization's repositories by any of its slugs.
func (s *Store) BySlug(ctx context.Context, orgID uuid.UUID, slug string) (repos.Repository, error) {
	id, ok := s.Slugs[slugKey(orgID, slug)]
	if !ok {
		return repos.Repository{}, repos.ErrNotFound
	}
	return s.shown(ctx, s.Repos[id]), nil
}

// ByPath finds a repository by any slug of its organization's and any of its own.
func (s *Store) ByPath(ctx context.Context, orgSlug, slug string) (repos.Repository, error) {
	orgID, ok := s.Orgs.Slugs[orgSlug]
	if !ok {
		return repos.Repository{}, repos.ErrNotFound
	}
	return s.BySlug(ctx, orgID, slug)
}

// ByID finds a repository.
func (s *Store) ByID(ctx context.Context, id uuid.UUID) (repos.Repository, error) {
	repo, ok := s.Repos[id]
	if !ok {
		return repos.Repository{}, repos.ErrNotFound
	}
	return s.shown(ctx, repo), nil
}

// Among lists those of ids that are the organization's repositories, by slug.
func (s *Store) Among(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]repos.Repository, error) {
	var out []repos.Repository
	for _, id := range ids {
		if r, ok := s.Repos[id]; ok && r.OrgID == orgID {
			out = append(out, s.shown(ctx, r))
		}
	}
	slices.SortFunc(out, func(a, b repos.Repository) int { return strings.Compare(a.Slug, b.Slug) })
	return out, nil
}

// Summaries sums up those of ids that are the organization's repositories, by ID, as RepoSummaries holds them.
func (s *Store) Summaries(_ context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]repos.Summary, error) {
	out := map[uuid.UUID]repos.Summary{}
	for _, id := range ids {
		if r, ok := s.Repos[id]; ok && r.OrgID == orgID {
			summary, ok := s.RepoSummaries[id]
			if !ok {
				summary.Main = repos.MainNone
			}
			out[id] = summary
		}
	}
	return out, nil
}

// Usage counts the organization's repositories and sums their Git data, and lists those of ids among them, by slug,
// each with its Git data.
func (s *Store) Usage(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (limits.Usage, []repos.RepositoryUsage, error) {
	usage := limits.Usage{Artifacts: s.ArtifactBytes[orgID], RunArtifacts: s.RunArtifacts[orgID]}
	for id, r := range s.Repos {
		if r.OrgID == orgID {
			usage.Repositories++
			usage.GitData += s.GitData[id]
		}
	}
	among, _ := s.Among(ctx, orgID, ids) // the fake's Among never fails
	byRepository := make([]repos.RepositoryUsage, 0, len(among))
	for _, r := range among {
		byRepository = append(byRepository, repos.RepositoryUsage{Repository: r, GitData: s.GitData[r.ID]})
	}
	return usage, byRepository, nil
}

// Update writes the repository and claims its slug.
func (s *Store) Update(_ context.Context, _ uuid.UUID, repo repos.Repository) error {
	if s.Fail != nil {
		return s.Fail
	}
	for _, r := range s.Repos {
		if r.ID != repo.ID && r.OrgID == repo.OrgID && r.Slug == repo.Slug {
			return repos.ErrSlugTaken
		}
	}
	s.Repos[repo.ID], s.Slugs[slugKey(repo.OrgID, repo.Slug)] = repo, repo.ID
	s.Events = append(s.Events, "repo.updated")
	return nil
}

// Access lists the principals holding roles on the repository, by display name, each with its grants on it, then
// its roles at its organization; a grant is Since the zero time.
func (s *Store) Access(_ context.Context, repoID uuid.UUID) ([]repos.Access, error) {
	var out []repos.Access
	orgID := s.Repos[repoID].OrgID
	for _, through := range []repos.Through{repos.ThroughRepository, repos.ThroughOrganization} {
		scope, scopeID := auth.ScopeRepository, repoID
		if through == repos.ThroughOrganization {
			scope, scopeID = auth.ScopeOrganization, orgID
		}
		for _, g := range s.Orgs.Grants {
			if g.Scope != scope || g.ScopeID != scopeID {
				continue
			}
			role, _ := s.role(g.Role)
			i := slices.IndexFunc(out, func(a repos.Access) bool { return a.Principal.ID == g.Principal })
			if i < 0 {
				out = append(out, repos.Access{Principal: repos.Principal{ID: g.Principal, Kind: auth.KindUser, DisplayName: s.Orgs.Names[g.Principal]}})
				i = len(out) - 1
			}
			out[i].Grants = append(out[i].Grants, repos.Grant{Role: role, Through: through})
		}
	}
	slices.SortStableFunc(out, func(a, b repos.Access) int { return strings.Compare(a.Principal.DisplayName, b.Principal.DisplayName) })
	return out, nil
}

func (s *Store) role(id uuid.UUID) (orgs.Role, bool) {
	for _, r := range slices.Concat(s.Orgs.RepositoryRoles, s.Orgs.RoleList) {
		if r.ID == id {
			return r, true
		}
	}
	return orgs.Role{}, false
}

// Roles lists the built-in repository roles, then the organization's own.
func (s *Store) Roles(_ context.Context, orgID uuid.UUID) ([]orgs.Role, error) {
	out := slices.Clone(s.Orgs.RepositoryRoles)
	for _, r := range s.Orgs.RoleList {
		if !r.BuiltIn && (r.OrgID == orgID || r.OrgID == uuid.Nil) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Principal finds one of the organization's members, API keys or jobs.
func (s *Store) Principal(_ context.Context, orgID, principalID uuid.UUID) (repos.Principal, error) {
	if slices.Contains(s.Orgs.Memberships[orgID], principalID) {
		return repos.Principal{ID: principalID, Kind: auth.KindUser, DisplayName: s.Orgs.Names[principalID]}, nil
	}
	if k, ok := s.Orgs.Keys[principalID]; ok && k.OrgID == orgID {
		return repos.Principal{ID: principalID, Kind: auth.KindAPIKey, DisplayName: k.Name}, nil
	}
	if j, ok := s.Jobs[principalID]; ok && j.OrgID == orgID {
		kind := cmp.Or(j.Kind, auth.KindJob)
		return repos.Principal{ID: principalID, Kind: kind, DisplayName: j.Name, Declared: j.Declared}, nil
	}
	return repos.Principal{}, repos.ErrNotFound
}

// Grant gives the principal the role on the repository.
func (s *Store) Grant(_ context.Context, _ uuid.UUID, repo repos.Repository, principalID, roleID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	g := orgstest.Grant{Principal: principalID, Role: roleID, Scope: auth.ScopeRepository, ScopeID: repo.ID}
	if slices.Contains(s.Orgs.Grants, g) {
		return repos.ErrGranted
	}
	s.Orgs.Grants = append(s.Orgs.Grants, g)
	s.Events = append(s.Events, "repo.role_granted")
	return nil
}

// Revoke takes the role from the principal on the repository.
func (s *Store) Revoke(_ context.Context, _ uuid.UUID, repo repos.Repository, principalID, roleID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	g := orgstest.Grant{Principal: principalID, Role: roleID, Scope: auth.ScopeRepository, ScopeID: repo.ID}
	i := slices.Index(s.Orgs.Grants, g)
	if i < 0 {
		return repos.ErrNotFound
	}
	s.Orgs.Grants = slices.Delete(s.Orgs.Grants, i, i+1)
	s.Events = append(s.Events, "repo.role_revoked")
	return nil
}

// anonymousHolds reports whether Anonymous holds a role at the scope.
func (s *Store) anonymousHolds(scope auth.Scope, scopeID uuid.UUID) bool {
	return slices.ContainsFunc(s.Orgs.Grants, func(g orgstest.Grant) bool {
		return g.Principal == auth.AnonymousID && g.Scope == scope && g.ScopeID == scopeID
	})
}

// SetVisibility grants Anonymous Public reader on the repository, while it holds Visitor at its organization, or takes
// it, and records the change unless it had that visibility already.
func (s *Store) SetVisibility(_ context.Context, _ uuid.UUID, repo repos.Repository, visibility repos.Visibility) error {
	if s.Fail != nil {
		return s.Fail
	}
	held := len(s.Orgs.Grants)
	if visibility != repos.VisibilityPublic {
		s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool {
			return g == orgstest.Grant{Principal: auth.AnonymousID, Role: auth.RolePublicReader, Scope: auth.ScopeRepository, ScopeID: repo.ID}
		})
	} else {
		if !s.anonymousHolds(auth.ScopeOrganization, repo.OrgID) {
			return repos.ErrOrganizationPrivate
		}
		s.Orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, repo.ID)
	}
	if len(s.Orgs.Grants) != held {
		s.Events = append(s.Events, "repo.visibility_changed")
	}
	return nil
}

// OrganizationsOf lists the user's organizations, as Orgs holds them.
func (s *Store) OrganizationsOf(ctx context.Context, userID uuid.UUID) ([]orgs.Organization, error) {
	return s.Orgs.OrganizationsOf(ctx, userID) //nolint:wrapcheck // the fake's OrganizationsOf never fails
}

// PublicEntries lists at most limit of the repositories Anonymous reads while the installation allows public access, those pushed to,
// without those of withoutIDs, after the cursor after, in the home's order.
func (s *Store) PublicEntries(ctx context.Context, withoutIDs []uuid.UUID, after *repos.HomeCursor, limit int) ([]repos.HomeEntry, error) {
	var out []repos.HomeEntry
	for id, r := range s.Repos {
		permissions, _ := s.Orgs.Public(ctx, auth.ScopeRepository, id) // the fake's Public never fails
		if !slices.Contains(permissions, repos.PermRead) || slices.Contains(withoutIDs, id) || s.RepoSummaries[id].LastPushAt.IsZero() {
			continue
		}
		org := s.Orgs.Orgs[r.OrgID]
		e := repos.HomeEntry{RepoID: id, OrganizationSlug: org.Slug, OrganizationName: org.Name, Slug: r.Slug, Name: r.Name,
			Description: r.Description, Visibility: repos.VisibilityPublic, PushedAt: s.RepoSummaries[id].LastPushAt}
		if after == nil || repos.CompareHome(e.Cursor(), *after) > 0 {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b repos.HomeEntry) int { return repos.CompareHome(a.Cursor(), b.Cursor()) })
	return out[:min(limit, len(out))], nil
}

// PublicAccess reads the installation's setting from Orgs.
func (s *Store) PublicAccess(ctx context.Context) (orgs.PublicAccess, error) {
	publicAccess, err := s.Orgs.PublicAccess(ctx)
	if err != nil {
		return "", fmt.Errorf("reading what the installation allows: %w", err)
	}
	return publicAccess, nil
}

// Transact runs fn, whose writes stay when it fails.
func (s *Store) Transact(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// Delete makes the repository Deleting at the time: it leaves Repos, its slugs and every grant on it, unless
// environments of its hold Terraform roots.
func (s *Store) Delete(_ context.Context, _ uuid.UUID, repo repos.Repository, at time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	if _, ok := s.Repos[repo.ID]; !ok {
		return repos.ErrNotFound
	}
	if s.TerraformEnvironments[repo.ID] > 0 {
		return repos.ErrTerraformEnvironments
	}
	delete(s.Repos, repo.ID)
	delete(s.Orgs.Repos, repo.ID)
	maps.DeleteFunc(s.Slugs, func(_ [2]string, id uuid.UUID) bool { return id == repo.ID })
	s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool {
		return g.Scope == auth.ScopeRepository && g.ScopeID == repo.ID
	})
	s.Deleting[repo.ID] = repos.Purgeable{ID: repo.ID, OrgID: repo.OrgID, DeletingAt: at}
	return nil
}

// Purgeable lists the repositories being deleted before the time, the earliest first.
func (s *Store) Purgeable(_ context.Context, before time.Time) ([]repos.Purgeable, error) {
	var out []repos.Purgeable
	for _, p := range s.Deleting {
		if p.DeletingAt.Before(before) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b repos.Purgeable) int { return a.DeletingAt.Compare(b.DeletingAt) })
	return out, nil
}

// Purge forgets a repository being deleted.
func (s *Store) Purge(_ context.Context, p repos.Purgeable) (bool, error) {
	if s.Fail != nil {
		return false, s.Fail
	}
	if _, ok := s.Deleting[p.ID]; !ok {
		return false, nil
	}
	delete(s.Deleting, p.ID)
	return true, nil
}
