package graphql

import (
	"testing"
	"time"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

func TestRepositoryQueries(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "an Owner's repositories, with their lazy fields", viewer: olivia,
			document: fixed(`{ organization(slug: "acme") { repositories { slug name visibility objectFormat viewerPermissions access { displayName kind roles { name } grants { role { name } through } } roles { name } } } }`),
			want: []string{`"slug":"website"`, `"visibility":"PRIVATE"`, `"objectFormat":"sha1"`, `"repo.manage"`,
				`"access":[{"displayName":"Olivia","kind":"user","roles":[{"name":"Maintainer"}],` +
					`"grants":[{"role":{"name":"Maintainer"},"through":"repository"},{"role":{"name":"Owner"},"through":"organization"}]}]`,
				`{"name":"Reader"},{"name":"Developer"}`}},
		{name: "a repository summed up", viewer: func(f *orgFixture) *auth.Authentication {
			f.repoStore.RepoSummaries[f.website.ID] = repos.Summary{OpenBranches: 4, ReadyBranches: 2, LastPushAt: time.Date(2026, 11, 5, 1, 2, 3, 0, time.UTC), Main: repos.MainFailing,
				Working: true}
			return &f.olivia
		},
			document: fixed(`{ organization(slug: "acme") { repositories { slug summary { openBranches readyBranches lastPushAt mainStatus working } } } }`),
			want:     []string{`"summary":{"openBranches":4,"readyBranches":2,"lastPushAt":"2026-11-05T01:02:03Z","mainStatus":"FAILING","working":true}`}},
		{name: "one never pushed", viewer: olivia, document: fixed(`{ organization(slug: "acme") { repositories { summary { lastPushAt mainStatus icon { path } } } } }`),
			want: []string{`"summary":{"lastPushAt":null,"mainStatus":"NONE","icon":null}`}},
		{name: "one with an icon", viewer: func(f *orgFixture) *auth.Authentication {
			f.repoStore.RepoSummaries[f.website.ID] = repos.Summary{Main: repos.MainPassing, IconPath: "docs/logo.png", IconCommit: "abc123"}
			return &f.olivia
		},
			document: fixed(`{ organization(slug: "acme") { repositories { summary { icon { path commit } } } } }`),
			want:     []string{`"summary":{"icon":{"path":"docs/logo.png","commit":"abc123"}}`}},
		{name: "one alone carries no summary", viewer: olivia, document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { summary { mainStatus } } } }`),
			want: []string{`"repository":{"summary":null}`}},
		{name: "a Member reads none", viewer: maxim, document: fixed(`{ organization(slug: "acme") { repositories { slug } } }`),
			want: []string{`"repositories":[]`}},
		{name: "a repository by slug", viewer: olivia, document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { id name } } }`),
			want: []string{`"name":"Website"`}},
		{name: "a repository the viewer doesn't read is null", viewer: maxim, document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { id } } }`),
			want: []string{`"repository":null`}},
	})
}

func TestRepositoryMutations(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a Member creates one", viewer: maxim,
			document: func(f *orgFixture) string {
				return `mutation { createRepository(organizationID: "` + f.acme.ID.String() + `", input: {slug: "tools", description: "Scripts"}) { slug name description viewerPermissions } }`
			},
			want: []string{`"slug":"tools","name":"tools","description":"Scripts"`, `"repo.manage"`}},
		{name: "a taken slug", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { createRepository(organizationID: "` + f.acme.ID.String() + `", input: {slug: "website"}) { slug } }`
			},
			wantCode: conflict, wantReason: "slug.taken"},
		{name: "an outsider", viewer: nia,
			document: func(f *orgFixture) string {
				return `mutation { createRepository(organizationID: "` + f.acme.ID.String() + `", input: {slug: "tools"}) { slug } }`
			},
			wantCode: notFound, wantReason: "organization.not_found"},
		{name: "a Maintainer renames it", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { updateRepository(id: "` + f.website.ID.String() + `", input: {slug: "www", name: "WWW", description: "The site"}) { slug name description } }`
			},
			want: []string{`"slug":"www","name":"WWW","description":"The site"`}},
		{name: "a Member may not see it to rename it", viewer: maxim,
			document: func(f *orgFixture) string {
				return `mutation { updateRepository(id: "` + f.website.ID.String() + `", input: {slug: "www"}) { slug } }`
			},
			wantCode: notFound, wantReason: "repository.not_found"},
		{name: "grant a Member Reader", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { grantRepositoryRole(repositoryID: "` + f.website.ID.String() + `", principalID: "` + f.max.User.ID.String() + `", roleID: "` + auth.RoleReader.String() + `") }`
			},
			want: []string{`"grantRepositoryRole":true`}},
		{name: "grant someone outside", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { grantRepositoryRole(repositoryID: "` + f.website.ID.String() + `", principalID: "` + f.nia.User.ID.String() + `", roleID: "` + auth.RoleReader.String() + `") }`
			},
			wantCode: notFound, wantReason: "principal.not_found"},
		{name: "revoke a role not held", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { revokeRepositoryRole(repositoryID: "` + f.website.ID.String() + `", principalID: "` + f.max.User.ID.String() + `", roleID: "` + auth.RoleReader.String() + `") }`
			},
			wantCode: notFound, wantReason: "grant.not_found"},
		{name: "grant on a repository the viewer doesn't read", viewer: maxim,
			document: func(f *orgFixture) string {
				return `mutation { grantRepositoryRole(repositoryID: "` + f.website.ID.String() + `", principalID: "` + f.olivia.User.ID.String() + `", roleID: "` + auth.RoleReader.String() + `") }`
			},
			wantCode: notFound, wantReason: "repository.not_found"},
		{name: "revoke the creator's Maintainer", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { revokeRepositoryRole(repositoryID: "` + f.website.ID.String() + `", principalID: "` + f.olivia.User.ID.String() + `", roleID: "` + auth.RoleMaintainer.String() + `") }`
			},
			want: []string{`"revokeRepositoryRole":true`}},
	})
}

func TestRepositoryDeletion(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a Maintainer deletes it", viewer: olivia,
			document: func(f *orgFixture) string {
				return `mutation { deleteRepository(id: "` + f.website.ID.String() + `") }`
			},
			want: []string{`"deleteRepository":true`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				if _, ok := f.repoStore.Repos[f.website.ID]; ok {
					t.Error("website is still there")
				}
			}},
		{name: "delete while its environments hold Terraform roots", viewer: olivia,
			before: func(f *orgFixture) { f.repoStore.TerraformEnvironments[f.website.ID] = 1 },
			document: func(f *orgFixture) string {
				return `mutation { deleteRepository(id: "` + f.website.ID.String() + `") }`
			},
			wantCode: "CONFLICT", wantReason: "repository.terraform_environments"},
		{name: "a Member may not see it to delete it", viewer: maxim,
			document: func(f *orgFixture) string {
				return `mutation { deleteRepository(id: "` + f.website.ID.String() + `") }`
			},
			wantCode: notFound, wantReason: "repository.not_found"},
	})
}
