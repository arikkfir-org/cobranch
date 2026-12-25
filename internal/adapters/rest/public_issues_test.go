package rest

import (
	"net/http"
	"testing"

	"cobranch.dev/internal/services/auth"
)

// publicIssues is withIssues with Acme and website public, where public access is allowed: of its issues, only
// ACME-1 is website's.
func publicIssues(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		f.store.AllowPublicAccess(true)
		f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
		return viewer(f)
	})
}

func TestPublicIssuesAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "someone from elsewhere lists the public repository's", viewer: publicIssues(nia), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/issues"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if list := decode[struct{ Issues []Issue }](t, body).Issues; len(list) != 1 || list[0].Number != 1 || list[0].Repository == nil ||
					list[0].Repository.Slug != "website" {
					t.Errorf("issues = %s", body)
				}
			}},
		{name: "and counts them alone", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/groups?groupBy=status"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[IssueGroups](t, body); got.Count != 1 || len(got.Groups) != 1 || got.Groups[0].Value != "backlog" {
					t.Errorf("groups = %s", body)
				}
			}},
		{name: "and reads the built-in views alone", viewer: withView(true, publicIssues(nia)), method: http.MethodGet, path: fixed("/v1/orgs/acme/issue-views"),
			wantStatus: 200, check: viewNames("All issues", "Board", "My issues", "Epics")},
		{name: "but not a shared one", viewer: withView(true, publicIssues(nia)), method: http.MethodGet, path: viewPath(""),
			wantStatus: 404, wantCode: "issue_view.not_found"},
		{name: "nor lists by one", viewer: withView(true, publicIssues(nia)), method: http.MethodGet, path: func(f *orgFixture) string {
			return "/v1/orgs/acme/issues?view=" + f.viewKey
		}, wantStatus: 404, wantCode: "issue_view.not_found"},
		{name: "nor saves one", viewer: publicIssues(nia), method: http.MethodPost, path: fixed("/v1/orgs/acme/issue-views"), body: `{"name":"x"}`,
			wantStatus: 404, wantCode: "organization.not_found"},
		{name: "and reads it", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"), wantStatus: 200},
		{name: "and its activity", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1/activity"), wantStatus: 200},
		{name: "but not one attached to no repository", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3"),
			wantStatus: 404, wantCode: "issue.not_found"},
		{name: "nor its activity", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/3/activity"),
			wantStatus: 404, wantCode: "issue.not_found"},
		{name: "nor the organization's labels", viewer: publicIssues(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/labels"),
			wantStatus: 404, wantCode: "organization.not_found"},
		{name: "nor while public access is forbidden", viewer: publicIssues(func(f *orgFixture) *auth.Authentication {
			f.store.AllowPublicAccess(false)
			return nia(f)
		}), method: http.MethodGet, path: fixed("/v1/orgs/acme/issues/1"), wantStatus: 404, wantCode: "organization.not_found"},
	})
}
