package repos

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
)

// Store is what the database keeps for repositories. Each method is one transaction, which acts for actor where one
// is named, so the audit log records who changed each row.
type Store interface {
	// Create makes the repository, claims its slug, grants its creator Maintainer on it and records the event, or
	// ErrSlugTaken. Under a lock of its organization's, it refuses with a *limits.ExceededError an organization that
	// holds limit repositories already; 0 caps nothing.
	Create(ctx context.Context, actor uuid.UUID, repo Repository, limit int64) error
	// BySlug finds one of the organization's repositories by any slug it has had there, or ErrNotFound.
	BySlug(ctx context.Context, orgID uuid.UUID, slug string) (Repository, error)
	// ByPath finds a repository by its organization's slug and its own, each one it has or had, or ErrNotFound.
	ByPath(ctx context.Context, orgSlug, slug string) (Repository, error)
	// ByID finds a repository, or ErrNotFound.
	ByID(ctx context.Context, id uuid.UUID) (Repository, error)
	// Among lists those of ids that are the organization's repositories, by slug.
	Among(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]Repository, error)
	// Update writes the repository's settings, claiming its slug when it changed, or ErrSlugTaken.
	Update(ctx context.Context, actor uuid.UUID, repo Repository) error
	// Summaries sums up those of ids that are the organization's repositories, by ID.
	Summaries(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]Summary, error)
	// Usage counts the organization's repositories and sums its Git data, and lists those of ids that are its
	// repositories, by slug, each with its Git data.
	Usage(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (limits.Usage, []RepositoryUsage, error)
	// Access lists the principals holding roles on the repository, by display name, each with its Grants: those on the
	// repository, then those at its organization, whatever their roles give. Roles is the service's to fill.
	Access(ctx context.Context, repoID uuid.UUID) ([]Access, error)
	// Roles lists the roles the organization's repositories grant: the built-in repository roles, then its own.
	Roles(ctx context.Context, orgID uuid.UUID) ([]orgs.Role, error)
	// Principal finds one of the organization's members or API keys, or ErrNotFound.
	Principal(ctx context.Context, orgID, principalID uuid.UUID) (Principal, error)
	// Grant gives the principal the role on the repository and records it, or ErrGranted when it holds it.
	Grant(ctx context.Context, actor uuid.UUID, repo Repository, principalID, roleID uuid.UUID) error
	// Revoke takes the role from the principal on the repository and records it, or ErrNotFound when it doesn't hold
	// it.
	Revoke(ctx context.Context, actor uuid.UUID, repo Repository, principalID, roleID uuid.UUID) error
	// SetVisibility makes the repository public, granting Anonymous Public reader on it, or takes it from Anonymous,
	// and records it. Under its organization's lock, it refuses with ErrOrganizationPrivate a repository turned public
	// while Anonymous holds no Visitor at its organization.
	SetVisibility(ctx context.Context, actor uuid.UUID, repo Repository, visibility Visibility) error
	// OrganizationsOf lists the live organizations a principal belongs to: a user's memberships, and the one that
	// owns a principal of an organization's, such as an API key.
	OrganizationsOf(ctx context.Context, principalID uuid.UUID) ([]orgs.Organization, error)
	// PublicEntries lists at most limit of the public repositories of public organizations that were pushed to,
	// without those of withoutIDs, after the cursor after when there is one: newest push first, then by organization
	// slug and repository slug. It reads across organizations, and only what a HomeEntry holds.
	PublicEntries(ctx context.Context, withoutIDs []uuid.UUID, after *HomeCursor, limit int) ([]HomeEntry, error)
	// PublicAccess reads what the installation allows of public access.
	PublicAccess(ctx context.Context) (orgs.PublicAccess, error)
	// Delete makes the repository Deleting at the time for actor, if it and its organization are live: it frees its
	// slugs, deletes every grant on it, turns its GitHub mirrors deleting and cancels its unfinished work. ErrNotFound
	// once either is being deleted; ErrTerraformEnvironments while environments of its hold Terraform roots.
	Delete(ctx context.Context, actor uuid.UUID, repo Repository, at time.Time) error
	// Purgeable lists the repositories being deleted whose rows may go: those whose teardowns and mirrors' releases all
	// ended, and those deleted before the time.
	Purgeable(ctx context.Context, before time.Time) ([]Purgeable, error)
	// Purge deletes a repository being deleted with every row of it and the principals it owns, naming nobody; false
	// when it isn't one.
	Purge(ctx context.Context, p Purgeable) (bool, error)
}

// The permissions this slice checks.
const (
	// PermCreate creates repositories in an organization.
	PermCreate = "repos.create"
	// PermRead reads a repository; without it, the repository answers like one that doesn't exist.
	PermRead = "repo.read"
	// PermManage changes a repository's settings.
	PermManage = "repo.manage"
	// PermPush pushes to a repository: its Git server checks it before it reads a push.
	PermPush = "repo.push"
	// PermMerge asks Cobranch to merge a Ready branch into its base.
	PermMerge = "repo.merge"
	// PermBypass pushes past a branch's merge requirements, and merges a branch that isn't Ready.
	PermBypass = "repo.bypass"
)

// permIssuesRead reads issues, which a role at the organization gives on all of the organization's issues: by itself,
// it puts nobody on a repository's Access tab.
const permIssuesRead = "issues.read"

// Limits says which limits apply to an organization: limits.Service.
type Limits interface {
	Organization(ctx context.Context, orgID uuid.UUID) (limits.Limits, error)
}

// Service runs repositories: every operation checks its viewer's permissions through the authorizer first.
type Service struct {
	store  Store
	authz  *auth.Authorizer
	limits Limits
	now    func() time.Time
	// notifier says when an organization's repositories may have changed, for those who follow them; nil, which never
	// does, leaves them to read again once a minute.
	notifier live.Notifier
	// checks says whether a publication check clears turning a repository public; nil lets nothing turn public.
	checks orgs.Checks
	// gitCredentials makes Git credentials; nil makes none.
	gitCredentials GitCredentials
}

// NewService returns a Service over store, checking permissions with authz.
func NewService(store Store, authz *auth.Authorizer) *Service {
	return &Service{store: store, authz: authz, now: time.Now}
}

// SetClock makes the service read the time from now: for tests.
func (s *Service) SetClock(now func() time.Time) {
	s.now = now
}

// WithLimits caps the repositories each organization holds with the limits l says apply; without it, nothing caps
// them.
func (s *Service) WithLimits(l Limits) *Service {
	s.limits = l
	return s
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// orgHolds returns what v holds at the organization, or ErrNotFound without permission there, org.view or org.read,
// so nobody learns that an organization they can't see exists.
func (s *Service) orgHolds(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, permission) {
		return nil, ErrNotFound
	}
	return permissions, nil
}

// requireRead returns what v holds at repo, or ErrNotFound without repo.read.
func (s *Service) requireRead(ctx context.Context, v Viewer, repo Repository) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repo.ID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, PermRead) {
		return nil, ErrNotFound
	}
	return permissions, nil
}

// require returns the repository and what v holds there: ErrNotFound without repo.read, auth.ErrForbidden without
// permission.
func (s *Service) require(ctx context.Context, v Viewer, repoID uuid.UUID, permission string) (Repository, []string, error) {
	repo, err := s.store.ByID(ctx, repoID)
	if err != nil {
		return Repository{}, nil, wrap("finding the repository", err)
	}
	permissions, err := s.requireRead(ctx, v, repo)
	if err != nil {
		return Repository{}, nil, err
	}
	if !slices.Contains(permissions, permission) {
		return Repository{}, nil, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, permission)
	}
	return repo, permissions, nil
}

// Create makes an empty repository in the organization, its creator v its Maintainer; it takes repos.create there, and
// is refused with a *limits.ExceededError once the organization holds as many repositories as it may.
func (s *Service) Create(ctx context.Context, v Viewer, orgID uuid.UUID, in Input) (Repository, error) {
	permissions, err := s.orgHolds(ctx, v, orgID, orgs.PermRead)
	if err != nil {
		return Repository{}, err
	}
	if !slices.Contains(permissions, PermCreate) {
		return Repository{}, fmt.Errorf("%w: %s at the organization", auth.ErrForbidden, PermCreate)
	}
	in, err = Validate(in)
	if err != nil {
		return Repository{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Repository{}, fmt.Errorf("making an ID: %w", err)
	}
	repo := Repository{ID: id, OrgID: orgID, Slug: in.Slug, Name: in.Name, Description: in.Description, ObjectFormat: ObjectFormatSHA1,
		CreatedBy: v.ID, CreatedAt: s.now()}
	var limit int64
	if s.limits != nil {
		l, err := s.limits.Organization(ctx, orgID)
		if err != nil {
			return Repository{}, fmt.Errorf("reading the organization's limits: %w", err)
		}
		limit = l.RepositoriesPerOrganization
	}
	if err := s.store.Create(ctx, v.ID, repo, limit); err != nil {
		return Repository{}, wrap("creating the repository", err)
	}
	// Read back for its visibility, which the store infers: an organization role may read it from the start.
	repository, err := s.store.ByID(ctx, repo.ID)
	if err != nil {
		return Repository{}, wrap("reading the repository back", err)
	}
	return repository, nil
}

// List lists the organization's repositories v reads, by slug, each with its summary; it takes org.view.
func (s *Service) List(ctx context.Context, v Viewer, orgID uuid.UUID) ([]ListEntry, error) {
	if _, err := s.orgHolds(ctx, v, orgID, orgs.PermView); err != nil {
		return nil, err
	}
	ids, err := s.authz.Repositories(ctx, v.ID, orgID, PermRead)
	if err != nil {
		return nil, fmt.Errorf("listing what the viewer reads: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	repos, err := s.store.Among(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories: %w", err)
	}
	summaries, err := s.store.Summaries(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("summing up the repositories: %w", err)
	}
	out := make([]ListEntry, 0, len(repos))
	for _, r := range repos {
		summary, ok := summaries[r.ID]
		if !ok {
			summary.Main = MainNone
		}
		out = append(out, ListEntry{Repository: r, Summary: summary})
	}
	return out, nil
}

// Usage returns what the organization takes of what its limits cap, each against the limit that applies, with the Git
// data of each of its repositories v reads; it takes org.read. The totals count every repository, those v doesn't read
// too, since the limits weigh them all; only the repositories v reads are named.
func (s *Service) Usage(ctx context.Context, v Viewer, orgID uuid.UUID) (Usage, error) {
	if _, err := s.orgHolds(ctx, v, orgID, orgs.PermRead); err != nil {
		return Usage{}, err
	}
	ids, err := s.authz.Repositories(ctx, v.ID, orgID, PermRead)
	if err != nil {
		return Usage{}, fmt.Errorf("listing what the viewer reads: %w", err)
	}
	usage, byRepository, err := s.store.Usage(ctx, orgID, ids)
	if err != nil {
		return Usage{}, fmt.Errorf("counting the organization's usage: %w", err)
	}
	var l limits.Limits
	if s.limits != nil {
		if l, err = s.limits.Organization(ctx, orgID); err != nil {
			return Usage{}, fmt.Errorf("reading the organization's limits: %w", err)
		}
	}
	return Usage{
		Repositories: limits.Quota{Used: usage.Repositories, Limit: l.RepositoriesPerOrganization},
		GitData:      limits.Quota{Used: usage.GitData, Limit: l.GitDataPerOrganization},
		Artifacts:    limits.Quota{Used: usage.Artifacts, Limit: l.ArtifactsPerOrganization},
		RunArtifacts: limits.Quota{Used: usage.RunArtifacts, Limit: l.RunArtifactsPerOrganization},
		ByRepository: byRepository,
	}, nil
}

// Get finds the organization's repository slug names, by its current slug or an old one, with what v holds there,
// for a viewer with repo.read on it; anyone else gets ErrNotFound.
func (s *Service) Get(ctx context.Context, v Viewer, orgID uuid.UUID, slug string) (Repository, []string, error) {
	if _, err := s.orgHolds(ctx, v, orgID, orgs.PermView); err != nil {
		return Repository{}, nil, err
	}
	repo, err := s.store.BySlug(ctx, orgID, slug)
	if err != nil {
		return Repository{}, nil, wrap("finding the repository", err)
	}
	permissions, err := s.requireRead(ctx, v, repo)
	if err != nil {
		return Repository{}, nil, err
	}
	return repo, permissions, nil
}

// Locate finds the repository a Git URL names, by its organization's slug and its own (current or old), with what v
// holds there, for a viewer with repo.read on it; anyone else gets ErrNotFound. Unlike Get, it asks nothing of the
// organization: a Git client's personal token may hold repo.read alone.
func (s *Service) Locate(ctx context.Context, v Viewer, orgSlug, slug string) (Repository, []string, error) {
	repo, err := s.store.ByPath(ctx, orgSlug, slug)
	if err != nil {
		return Repository{}, nil, wrap("finding the repository", err)
	}
	permissions, err := s.requireRead(ctx, v, repo)
	if err != nil {
		return Repository{}, nil, err
	}
	return repo, permissions, nil
}

// OfRun finds the repository a path names for the run whose token the request carries: the run's own repository, by
// its organization's slug and its own (current or old). Any other caller, and any other repository, gets ErrNotFound.
// Unlike Locate it asks no permission: a job that reads nothing of its repository still runs in it.
func (s *Service) OfRun(ctx context.Context, orgSlug, slug string) (Repository, error) {
	viewer, ok := auth.Viewer(ctx)
	if !ok || viewer.Credential.Kind != auth.CredentialRunToken {
		return Repository{}, ErrNotFound
	}
	repo, err := s.store.ByPath(ctx, orgSlug, slug)
	if err != nil {
		return Repository{}, wrap("finding the repository", err)
	}
	if repo.ID != viewer.Credential.RepoID {
		return Repository{}, ErrNotFound
	}
	return repo, nil
}

// Visiting reports whether v reads the repository as a visitor, only through what is public, since its own grants
// give it no repo.read there, which the Git server holds to what the repository's refs reach; and whether v is an
// outsider too, holding nothing of its own in the repository or its organization, whose requests then read as a
// visitor's (auth.AsVisitor).
func (s *Service) Visiting(ctx context.Context, v Viewer, repo Repository) (visiting, outsider bool, err error) {
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeRepository, repo.ID)
	if err != nil {
		return false, false, fmt.Errorf("reading the viewer's own permissions on the repository: %w", err)
	}
	if len(own) > 0 {
		return !slices.Contains(own, PermRead), false, nil
	}
	ownAtOrg, err := s.authz.Own(ctx, v.ID, auth.ScopeOrganization, repo.OrgID)
	if err != nil {
		return false, false, fmt.Errorf("reading the viewer's own permissions in the organization: %w", err)
	}
	return true, len(ownAtOrg) == 0, nil
}

// ByID finds a repository with what v holds there, for a viewer with repo.read on it; anyone else gets ErrNotFound.
func (s *Service) ByID(ctx context.Context, v Viewer, repoID uuid.UUID) (Repository, []string, error) {
	return s.require(ctx, v, repoID, PermRead)
}

// Update changes the repository's slug, name or description; it takes repo.manage. A new slug keeps
// the old one as a redirect.
func (s *Service) Update(ctx context.Context, v Viewer, repoID uuid.UUID, in Input) (Repository, error) {
	repo, _, err := s.require(ctx, v, repoID, PermManage)
	if err != nil {
		return Repository{}, err
	}
	in, err = Validate(in)
	if err != nil {
		return Repository{}, err
	}
	repo.Slug, repo.Name, repo.Description = in.Slug, in.Name, in.Description
	if err := s.store.Update(ctx, v.ID, repo); err != nil {
		return Repository{}, wrap("updating the repository", err)
	}
	return repo, nil
}

// Access lists who holds roles on the repository, with each role, how it reaches the repository and since when;
// it takes repo.read. A grant on the repository counts whatever its role gives there, and a role at the organization
// only when it gives a repository permission besides issues.read, which at the organization reads the organization's
// issues wherever they are attached: the organization's members page shows the rest.
func (s *Service) Access(ctx context.Context, v Viewer, repoID uuid.UUID) ([]Access, error) {
	if _, _, err := s.require(ctx, v, repoID, PermRead); err != nil {
		return nil, err
	}
	list, err := s.store.Access(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the repository's grants: %w", err)
	}
	out := make([]Access, 0, len(list))
	for _, a := range list {
		access := Access{Principal: a.Principal}
		for _, g := range a.Grants {
			g.Role.Permissions = RepositoryPermissions(g.Role.Permissions)
			if g.Through == ThroughOrganization && !slices.ContainsFunc(g.Role.Permissions, func(p string) bool { return p != permIssuesRead }) {
				continue
			}
			access.Grants = append(access.Grants, g)
			if g.Through == ThroughRepository {
				access.Roles = append(access.Roles, g.Role)
			}
		}
		if len(access.Grants) > 0 {
			out = append(out, access)
		}
	}
	return out, nil
}

// Roles lists the roles the repository grants, each with the permissions it holds there: the built-in repository
// roles, then the organization's own that hold any; it takes repo.read.
func (s *Service) Roles(ctx context.Context, v Viewer, repoID uuid.UUID) ([]orgs.Role, error) {
	repo, _, err := s.require(ctx, v, repoID, PermRead)
	if err != nil {
		return nil, err
	}
	return s.roles(ctx, repo.OrgID, false)
}

// roles lists the roles the organization's repositories grant, kept to their repository permissions. With all, it
// keeps the organization's roles that hold none too: a role may have lost them since it was granted on a repository.
func (s *Service) roles(ctx context.Context, orgID uuid.UUID, all bool) ([]orgs.Role, error) {
	list, err := s.store.Roles(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the roles: %w", err)
	}
	var out []orgs.Role
	for _, r := range list {
		if r.Permissions = RepositoryPermissions(r.Permissions); all || len(r.Permissions) > 0 {
			out = append(out, r)
		}
	}
	return out, nil
}

// grantable finds the repository, the role and the principal a grant or a revocation names, for a viewer with
// org.grants.manage at the repository's organization who holds every permission the role gives on the repository. A
// job or a delivery target is granted Secret reader alone: a job's declaration and main's ceiling decide the rest, and
// a target's token only reads. A revocation finds the role among all the organization's, and takes any from a job or a
// target, so a grant whose role has since lost its repository permissions, or that one should never have held, can
// still be taken back.
func (s *Service) grantable(ctx context.Context, v Viewer, repoID, principalID, roleID uuid.UUID, revoking bool) (Repository, orgs.Role, error) {
	repo, permissions, err := s.require(ctx, v, repoID, PermRead)
	if err != nil {
		return Repository{}, orgs.Role{}, err
	}
	orgPermissions, err := s.orgHolds(ctx, v, repo.OrgID, orgs.PermRead)
	if err != nil {
		return Repository{}, orgs.Role{}, err
	}
	if !slices.Contains(orgPermissions, orgs.PermGrantsManage) {
		return Repository{}, orgs.Role{}, fmt.Errorf("%w: %s at the organization", auth.ErrForbidden, orgs.PermGrantsManage)
	}
	roles, err := s.roles(ctx, repo.OrgID, revoking)
	if err != nil {
		return Repository{}, orgs.Role{}, err
	}
	i := slices.IndexFunc(roles, func(r orgs.Role) bool { return r.ID == roleID })
	if i < 0 {
		return Repository{}, orgs.Role{}, &orgs.ValidationError{Field: "roleID", Code: "role.invalid", Message: "not a role this repository grants"}
	}
	if !auth.Covers(permissions, roles[i].Permissions) {
		return Repository{}, orgs.Role{}, fmt.Errorf("%w: granting %s takes every permission it gives on the repository", auth.ErrForbidden, roles[i].Name)
	}
	p, err := s.store.Principal(ctx, repo.OrgID, principalID)
	if err != nil {
		return Repository{}, orgs.Role{}, wrap("finding the principal", err)
	}
	if !revoking && (p.Kind == auth.KindJob || p.Kind == auth.KindTarget || p.Kind == auth.KindMirror) && roleID != auth.RoleSecretReader {
		return Repository{}, orgs.Role{}, &orgs.ValidationError{Field: "roleID", Code: "role.invalid",
			Message: "a " + string(p.Kind) + " holds no role but Secret reader"}
	}
	if !revoking && p.Declared && roleID != auth.RoleSecretReader {
		return Repository{}, orgs.Role{}, &orgs.ValidationError{Field: "roleID", Code: "role.invalid",
			Message: "a repository's agent holds no role but Secret reader: its main's /cobranch.yaml declares the rest"}
	}
	return repo, roles[i], nil
}

// Grant gives one of the organization's members or API keys a role on the repository, or one of its jobs Secret
// reader; it takes org.grants.manage and every permission the role gives there.
func (s *Service) Grant(ctx context.Context, v Viewer, repoID, principalID, roleID uuid.UUID) error {
	repo, role, err := s.grantable(ctx, v, repoID, principalID, roleID, false)
	if err != nil {
		return err
	}
	return wrap("granting the role", s.store.Grant(ctx, v.ID, repo, principalID, role.ID))
}

// Revoke takes a role from a principal on the repository; it takes org.grants.manage and every permission the role
// gives there.
func (s *Service) Revoke(ctx context.Context, v Viewer, repoID, principalID, roleID uuid.UUID) error {
	repo, role, err := s.grantable(ctx, v, repoID, principalID, roleID, true)
	if err != nil {
		return err
	}
	return wrap("revoking the role", s.store.Revoke(ctx, v.ID, repo, principalID, role.ID))
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrSlugTaken), errors.Is(err, ErrGranted), errors.Is(err, ErrOrganizationPrivate),
		errors.Is(err, ErrTerraformEnvironments):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}
