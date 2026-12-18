package rest

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

func TestRepositoriesAPI(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "an Owner lists every repository", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Repositories []Repository }](t, body)
				if len(got.Repositories) != 1 || got.Repositories[0].Slug != "website" || got.Repositories[0].Visibility != "private" ||
					!slices.Contains(got.Repositories[0].ViewerPermissions, "repo.manage") {
					t.Errorf("repositories = %s", body)
				}
			}},
		{name: "a Member lists none", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Repositories []Repository }](t, body); got.Repositories == nil || len(got.Repositories) != 0 {
					t.Errorf("repositories = %s, want []", body)
				}
			}},
		{name: "an outsider lists nothing", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/repos"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "a Member creates one", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/repos"), body: `{"slug":"tools","description":"Scripts"}`, wantStatus: 201,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				r := decode[Repository](t, body)
				if r.Slug != "tools" || r.Name != "tools" || r.ObjectFormat != "sha1" || r.CreatedByID == nil || *r.CreatedByID != f.max.User.ID ||
					!slices.Contains(r.ViewerPermissions, "repo.manage") {
					t.Errorf("repository = %s", body)
				}
			}},
		{name: "a taken slug", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos"), body: `{"slug":"website"}`, wantStatus: 409, wantCode: "slug.taken"},
		{name: "a reserved slug", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos"), body: `{"slug":"settings"}`, wantStatus: 400, wantCode: "slug.reserved"},
		{name: "an outsider creates nothing", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/repos"), body: `{"slug":"tools"}`, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "get through the organization's old slug", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme-corp/repos/website"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[Repository](t, body); r.Slug != "website" || r.Name != "Website" {
					t.Errorf("repository = %s", body)
				}
			}},
		{name: "a Member doesn't see it", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/repos/website"), wantStatus: 404, wantCode: "repository.not_found"},
		{name: "rename, keeping the rest", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme/repos/website"), body: `{"slug":"www"}`, wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				if r := decode[Repository](t, body); r.Slug != "www" || r.Name != "Website" {
					t.Errorf("repository = %s", body)
				}
				if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website", ""); rec.Code != 200 || decode[Repository](t, rec.Body.Bytes()).Slug != "www" {
					t.Errorf("the old slug answers %d: %s", rec.Code, rec.Body)
				}
			}},
		{name: "an Owner's token holds only what it lists", viewer: oliviaToken("org.read", "repo.read"), method: "GET", path: fixed("/v1/orgs/acme/repos/website"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[Repository](t, body); !slices.Equal(r.ViewerPermissions, []string{"repo.read"}) {
					t.Errorf("repository = %s, want repo.read alone", body)
				}
			}},
		{name: "an Owner's token that only reads renames nothing", viewer: oliviaToken("org.read", "repo.read"), method: "PATCH", path: fixed("/v1/orgs/acme/repos/website"),
			body: `{"slug":"www"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an Owner's token without org.read finds no organization", viewer: oliviaToken("repo.read", "repo.push"), method: "GET", path: fixed("/v1/orgs/acme/repos"),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

func TestRepositoryDeletionAPI(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a Maintainer deletes it at its tag", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"),
			headerFor: etagOf("/v1/orgs/acme/repos/website"), wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website", ""); rec.Code != 404 {
					t.Errorf("GET after the deletion answers %d: %s", rec.Code, rec.Body)
				}
			}},
		{name: "delete without If-Match", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"), wantStatus: 428, wantCode: "precondition.required"},
		{name: "delete at a tag it changed since", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"),
			header: ifMatchHeader(`"0a"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "delete while its environments hold Terraform roots", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"),
			before: func(f *orgFixture) { f.repoStore.TerraformEnvironments[f.website.ID] = 1 },
			header: ifMatchHeader("*"), wantStatus: 409, wantCode: "repository.terraform_environments"},
		{name: "an Owner's token that only reads deletes nothing", viewer: oliviaToken("org.read", "repo.read"), method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"),
			header: ifMatchHeader("*"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Member doesn't see what to delete", viewer: maxim, method: "DELETE", path: fixed("/v1/orgs/acme/repos/website"),
			header: ifMatchHeader("*"), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

// oliviaToken is Olivia under a personal token that lists permissions.
func oliviaToken(permissions ...string) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		return &auth.Authentication{User: f.olivia.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialPersonalToken, Permissions: permissions}}
	}
}

func TestRepositoryAccessAPI(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the roles it grants", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/roles"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Roles []Role }](t, body)
				if len(got.Roles) != 9 || got.Roles[0].Name != "Reader" || got.Roles[4].Name != "Secret reader" || got.Roles[8].Name != "Artifact lister" {
					t.Errorf("roles = %s", body)
				}
			}},
		{name: "who holds grants on it", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/access"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[struct{ Access []RepositoryAccess }](t, body)
				if len(got.Access) != 1 || got.Access[0].PrincipalID != f.olivia.User.ID || got.Access[0].Kind != "user" || got.Access[0].Roles[0].Name != "Maintainer" ||
					len(got.Access[0].Grants) != 2 || got.Access[0].Grants[0].Through != "repository" || got.Access[0].Grants[1].Role.Name != "Owner" ||
					got.Access[0].Grants[1].Through != "organization" {
					t.Errorf("access = %s, want Olivia as Maintainer here, then as Owner at Acme", body)
				}
			}},
		{name: "grant a Member Developer, who then reads it", viewer: olivia, method: "POST",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.max.User.ID.String() + "/roles"
			},
			body: `{"roleID":"` + auth.RoleDeveloper.String() + `"}`, wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if rec := f.call(&f.max, "GET", "/v1/orgs/acme/repos/website", ""); rec.Code != 200 || !slices.Contains(decode[Repository](t, rec.Body.Bytes()).ViewerPermissions, "repo.push") {
					t.Errorf("Max gets %d: %s", rec.Code, rec.Body)
				}
			}},
		{name: "grant a role held", viewer: olivia, method: "POST",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.olivia.User.ID.String() + "/roles"
			},
			body: `{"roleID":"` + auth.RoleMaintainer.String() + `"}`, wantStatus: 409, wantCode: "grant.exists"},
		{name: "grant someone outside the organization", viewer: olivia, method: "POST",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.nia.User.ID.String() + "/roles"
			},
			body: `{"roleID":"` + auth.RoleReader.String() + `"}`, wantStatus: 404, wantCode: "principal.not_found"},
		{name: "grant an organization role", viewer: olivia, method: "POST",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.max.User.ID.String() + "/roles"
			},
			body: `{"roleID":"` + auth.RoleOwner.String() + `"}`, wantStatus: 400, wantCode: "role.invalid"},
		{name: "revoke", viewer: olivia, method: "DELETE",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.olivia.User.ID.String() + "/roles/" + auth.RoleMaintainer.String()
			}, wantStatus: 204},
		{name: "revoke a role not held", viewer: olivia, method: "DELETE",
			path: func(f *orgFixture) string {
				return "/v1/orgs/acme/repos/website/access/" + f.max.User.ID.String() + "/roles/" + auth.RoleReader.String()
			}, wantStatus: 404, wantCode: "grant.not_found"},
	})
}

func TestListRepositoriesSummary(t *testing.T) {
	pushed := now.Add(-time.Hour)
	for _, tt := range []struct {
		name    string
		summary *repos.Summary
		want    string
	}{
		{name: "a repository summed up", summary: &repos.Summary{OpenBranches: 4, ReadyBranches: 2, LastPushAt: pushed, Main: repos.MainFailing},
			want: `{"lastPushAt":"` + pushed.Format(time.RFC3339) + `","mainStatus":"failing","openBranches":4,"readyBranches":2,"working":false}`},
		{name: "one working", summary: &repos.Summary{Main: repos.MainPassing, Working: true},
			want: `{"mainStatus":"passing","openBranches":0,"readyBranches":0,"working":true}`},
		{name: "one never pushed", want: `{"mainStatus":"none","openBranches":0,"readyBranches":0,"working":false}`},
		{name: "one with an icon", summary: &repos.Summary{Main: repos.MainPassing, IconPath: "docs/logo.png", IconCommit: "abc123"},
			want: `{"icon":{"commit":"abc123","path":"docs/logo.png"},"mainStatus":"passing","openBranches":0,"readyBranches":0,"working":false}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture(t)
			if tt.summary != nil {
				f.repoStore.RepoSummaries[f.website.ID] = *tt.summary
			}
			rec := f.callWith(&f.olivia, "GET", "/v1/orgs/acme/repos", "", nil)
			if rec.Code != 200 {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			got := decode[struct {
				Repositories []struct{ Summary json.RawMessage }
			}](t, rec.Body.Bytes())
			if len(got.Repositories) != 1 || string(got.Repositories[0].Summary) != tt.want {
				t.Errorf("repositories = %s, want website summed up as %s", rec.Body, tt.want)
			}
		})
	}
}
