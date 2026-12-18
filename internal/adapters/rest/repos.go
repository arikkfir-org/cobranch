package rest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// Repositories is what the API needs of the repositories' service.
type Repositories interface {
	Create(ctx context.Context, v repos.Viewer, orgID uuid.UUID, in repos.Input) (repos.Repository, error)
	List(ctx context.Context, v repos.Viewer, orgID uuid.UUID) ([]repos.ListEntry, error)
	Home(ctx context.Context, v repos.Viewer, yoursAfter, publicAfter string) (repos.Home, error)
	FollowList(ctx context.Context, v repos.Viewer, orgID uuid.UUID) (<-chan []repos.ListEntry, error)
	Usage(ctx context.Context, v repos.Viewer, orgID uuid.UUID) (repos.Usage, error)
	FollowUsage(ctx context.Context, v repos.Viewer, orgID uuid.UUID) (<-chan repos.Usage, error)
	Get(ctx context.Context, v repos.Viewer, orgID uuid.UUID, slug string) (repos.Repository, []string, error)
	Visitor(ctx context.Context, v repos.Viewer, orgSlug, slug string) (bool, error)
	FollowRepository(ctx context.Context, v repos.Viewer, orgID uuid.UUID, slug string) (<-chan repos.View, error)
	Locate(ctx context.Context, v repos.Viewer, orgSlug, slug string) (repos.Repository, []string, error)
	OfRun(ctx context.Context, orgSlug, slug string) (repos.Repository, error)
	ByID(ctx context.Context, v repos.Viewer, repoID uuid.UUID) (repos.Repository, []string, error)
	Update(ctx context.Context, v repos.Viewer, repoID uuid.UUID, in repos.Input) (repos.Repository, error)
	Delete(ctx context.Context, v repos.Viewer, repoID uuid.UUID) error
	SetVisibility(ctx context.Context, v repos.Viewer, repoID uuid.UUID, visibility repos.Visibility) (repos.Repository, error)
	Preview(ctx context.Context, v repos.Viewer, repoID uuid.UUID) (auth.Preview, error)
	Access(ctx context.Context, v repos.Viewer, repoID uuid.UUID) ([]repos.Access, error)
	FollowAccess(ctx context.Context, v repos.Viewer, orgID, repoID uuid.UUID) (<-chan []repos.Access, error)
	Roles(ctx context.Context, v repos.Viewer, repoID uuid.UUID) ([]orgs.Role, error)
	Grant(ctx context.Context, v repos.Viewer, repoID, principalID, roleID uuid.UUID) error
	Revoke(ctx context.Context, v repos.Viewer, repoID, principalID, roleID uuid.UUID) error
	CreateGitCredential(ctx context.Context, v repos.Viewer, repoID uuid.UUID, access auth.GitAccess) (auth.GitCredential, string, error)
}

// repository is r as the API shows it, with what the viewer holds there.
func repository(r repos.Repository, permissions []string) Repository {
	out := Repository{Id: r.ID, OrgID: r.OrgID, Slug: r.Slug, Name: r.Name, Description: r.Description,
		ObjectFormat: RepositoryObjectFormat(r.ObjectFormat), Visibility: RepositoryVisibility(r.Visibility), CreatedAt: r.CreatedAt,
		ViewerPermissions: nonNil(permissions)}
	if r.CreatedBy != uuid.Nil {
		out.CreatedByID = &r.CreatedBy
	}
	return out
}

// summary is s as the API shows it.
func summary(s repos.Summary) *RepositorySummary {
	out := &RepositorySummary{OpenBranches: s.OpenBranches, ReadyBranches: s.ReadyBranches, MainStatus: RepositorySummaryMainStatus(s.Main),
		Working: s.Working}
	if !s.LastPushAt.IsZero() {
		out.LastPushAt = &s.LastPushAt
	}
	if s.IconPath != "" {
		out.Icon = &RepositoryIcon{Path: s.IconPath, Commit: s.IconCommit}
	}
	return out
}

func access(a repos.Access) RepositoryAccess {
	return RepositoryAccess{PrincipalID: a.Principal.ID, Kind: RepositoryAccessKind(a.Principal.Kind), DisplayName: a.Principal.DisplayName,
		Username: optional(a.Principal.Username), Roles: mapAll(a.Roles, role), Grants: mapAll(a.Grants, repositoryGrant)}
}

// repositoryGrant is a role that reaches a repository as the API answers it.
func repositoryGrant(g repos.Grant) RepositoryGrant {
	return RepositoryGrant{Role: role(g.Role), Through: RepositoryGrantThrough(g.Through), Since: g.Since.UTC()}
}

// repo finds the repository the path names, by its organization's slug and its own, current or old, for a viewer
// with repo.read on it.
func (a api) repo(ctx context.Context, v repos.Viewer, orgSlug, slug string) (repos.Repository, []string, error) {
	org, err := a.org(ctx, v, orgSlug)
	if err != nil {
		return repos.Repository{}, nil, err
	}
	repo, permissions, err := a.repos.Get(ctx, v, org.ID, slug)
	if err != nil {
		return repos.Repository{}, nil, fail(err, "repository")
	}
	return repo, permissions, nil
}

// ListRepositories lists the organization's repositories the viewer reads, or, with If-None-Match and wait, once they
// change.
func (a api) ListRepositories(ctx context.Context, req ListRepositoriesRequestObject) (ListRepositoriesResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]repos.ListEntry, error) {
		list, err := a.repos.List(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []repos.ListEntry, error) {
		lists, err := a.repos.FollowList(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []repos.ListEntry) (ListRepositoriesResponseObject, bool, error) {
		out := ListRepositories200JSONResponse{}
		out.Body.Repositories = make([]Repository, 0, len(list))
		for _, r := range list {
			_, permissions, err := a.repos.ByID(ctx, v, r.ID)
			if err != nil {
				return nil, false, fail(err, "repository")
			}
			apiRepository := repository(r.Repository, permissions)
			apiRepository.Summary = summary(r.Summary)
			out.Body.Repositories = append(out.Body.Repositories, apiRepository)
		}
		return listAnswer("repositories", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListRepositoriesResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListRepositoriesResponseObject {
				return ListRepositories304Response{Headers: ListRepositories304ResponseHeaders{ETag: etag}}
			})
	})
}

// CreateRepository makes a repository with the viewer its Maintainer.
func (a api) CreateRepository(ctx context.Context, req CreateRepositoryRequestObject) (CreateRepositoryResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	b := req.Body
	in := repos.Input{Slug: b.Slug}
	for field, value := range map[*string]*string{&in.Name: b.Name, &in.Description: b.Description} {
		if value != nil {
			*field = *value
		}
	}
	repo, err := a.repos.Create(ctx, v, org.ID, in)
	if err != nil {
		return nil, fail(err, "organization")
	}
	_, permissions, err := a.repos.ByID(ctx, v, repo.ID)
	if err != nil {
		return nil, fail(err, "repository")
	}
	return CreateRepository201JSONResponse(repository(repo, permissions)), nil
}

// GetRepository answers the repository the slugs name, or 304 while the caller holds it, after waiting for it to change
// as wait asks.
func (a api) GetRepository(ctx context.Context, req GetRepositoryRequestObject) (GetRepositoryResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (repos.View, error) {
		repo, permissions, err := a.repos.Get(ctx, v, org.ID, req.Repo)
		return repos.View{Repository: repo, Permissions: permissions}, fail(err, "repository")
	}, func(ctx context.Context) (<-chan repos.View, error) {
		views, err := a.repos.FollowRepository(ctx, v, org.ID, req.Repo)
		return views, fail(err, "repository")
	}, func(view repos.View) (GetRepositoryResponseObject, bool, error) {
		out := GetRepository200JSONResponse{Body: repository(view.Repository, view.Permissions)}
		return listAnswer("repository", out.Body, req.Params.IfNoneMatch,
			func(etag string) GetRepositoryResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) GetRepositoryResponseObject {
				return GetRepository304Response{Headers: GetRepository304ResponseHeaders{ETag: etag}}
			})
	})
}

// UpdateRepository changes what the body names and keeps the rest.
func (a api) UpdateRepository(ctx context.Context, req UpdateRepositoryRequestObject) (UpdateRepositoryResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	in := repos.Input{Slug: repo.Slug, Name: repo.Name, Description: repo.Description}
	b := req.Body
	for field, value := range map[*string]*string{&in.Slug: b.Slug, &in.Name: b.Name, &in.Description: b.Description} {
		if value != nil {
			*field = *value
		}
	}
	updatedRepository, err := a.repos.Update(ctx, v, repo.ID, in)
	if err != nil {
		return nil, fail(err, "repository")
	}
	_, permissions, err := a.repos.ByID(ctx, v, repo.ID)
	if err != nil {
		return nil, fail(err, "repository")
	}
	return UpdateRepository200JSONResponse(repository(updatedRepository, permissions)), nil
}

// DeleteRepository deletes the repository the slugs name, once If-Match names its ETag as the caller reads it, or *.
func (a api) DeleteRepository(ctx context.Context, req DeleteRepositoryRequestObject) (DeleteRepositoryResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, permissions, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	current, err := bodyTag("repository", repository(repo, permissions), nil)
	if err != nil {
		return nil, err
	}
	if err := tagMatch(req.Params.IfMatch, current, "repository"); err != nil {
		return nil, err
	}
	if err := a.repos.Delete(ctx, v, repo.ID); err != nil {
		return nil, fail(err, "repository")
	}
	return DeleteRepository204Response{}, nil
}

// ListRepositoryRoles lists the roles the repository grants.
func (a api) ListRepositoryRoles(ctx context.Context, req ListRepositoryRolesRequestObject) (ListRepositoryRolesResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	roles, err := a.repos.Roles(ctx, v, repo.ID)
	if err != nil {
		return nil, fail(err, "repository")
	}
	return ListRepositoryRoles200JSONResponse{Roles: mapAll(roles, role)}, nil
}

// ListRepositoryAccess lists who holds grants on the repository, or 304 while the caller holds them, after waiting
// for them to change as wait asks.
func (a api) ListRepositoryAccess(ctx context.Context, req ListRepositoryAccessRequestObject) (ListRepositoryAccessResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]repos.Access, error) {
		list, err := a.repos.Access(ctx, v, repo.ID)
		return list, fail(err, "repository")
	}, func(ctx context.Context) (<-chan []repos.Access, error) {
		lists, err := a.repos.FollowAccess(ctx, v, repo.OrgID, repo.ID)
		return lists, fail(err, "repository")
	}, func(list []repos.Access) (ListRepositoryAccessResponseObject, bool, error) {
		out := ListRepositoryAccess200JSONResponse{}
		out.Body.Access = mapAll(list, access)
		return listAnswer("access", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListRepositoryAccessResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListRepositoryAccessResponseObject {
				return ListRepositoryAccess304Response{Headers: ListRepositoryAccess304ResponseHeaders{ETag: etag}}
			})
	})
}

// GrantRepositoryRole gives a principal a role on the repository.
func (a api) GrantRepositoryRole(ctx context.Context, req GrantRepositoryRoleRequestObject) (GrantRepositoryRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if err := a.repos.Grant(ctx, v, repo.ID, req.PrincipalID, req.Body.RoleID); err != nil {
		return nil, fail(err, "principal")
	}
	return GrantRepositoryRole204Response{}, nil
}

// RevokeRepositoryRole takes a role from a principal on the repository.
func (a api) RevokeRepositoryRole(ctx context.Context, req RevokeRepositoryRoleRequestObject) (RevokeRepositoryRoleResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if err := a.repos.Revoke(ctx, v, repo.ID, req.PrincipalID, req.RoleID); err != nil {
		return nil, fail(err, "grant")
	}
	return RevokeRepositoryRole204Response{}, nil
}
