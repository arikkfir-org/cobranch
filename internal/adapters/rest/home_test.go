package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// websiteRow is the website as the home lists it once it was pushed to at now, with its visibility: all a row holds.
func websiteRow(visibility string) string {
	return `{"organization":{"name":"Acme","slug":"acme"},"pushedAt":"2026-10-30T12:00:00Z",` +
		`"repository":{"description":"","name":"Website","slug":"website","visibility":"` + visibility + `"}}`
}

// pushedPublicWebsite turns Acme and the website public, and has the website pushed to at now.
func pushedPublicWebsite(f *orgFixture) {
	publicAcme(f)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	f.repoStore.RepoSummaries[f.website.ID] = repos.Summary{LastPushAt: now}
}

// homeIs checks that the home's body is exactly its two groups with rows yours and public, and no next page: a row
// more, or a field more in one, fails it.
func homeIs(yours, public string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		want := `{"public":{"next":null,"repositories":[` + public + `]},"yours":{"next":null,"repositories":[` + yours + `]}}`
		if got := strings.TrimSpace(string(body)); got != want {
			t.Errorf("home = %s, want %s", got, want)
		}
	}
}

// TestHomeAPI checks GET /v1/home for each kind of viewer: a visitor and a signed-in non-member read what is public,
// a member their own first, each row holding only what a visitor reads of a repository.
func TestHomeAPI(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "signed out", method: "GET", path: fixed("/v1/home"), before: pushedPublicWebsite, wantStatus: 200, check: homeIs("", websiteRow("public"))},
		{name: "signed out while the installation forbids public access", method: "GET", path: fixed("/v1/home"), wantStatus: 401,
			wantCode: "auth.unauthenticated"},
		{name: "signed in, a member of nothing", viewer: nia, method: "GET", path: fixed("/v1/home"), before: pushedPublicWebsite, wantStatus: 200,
			check: homeIs("", websiteRow("public"))},
		{name: "signed in, a member of nothing, nothing public", viewer: nia, method: "GET", path: fixed("/v1/home"), wantStatus: 200, check: homeIs("", "")},
		{name: "an Owner's own, which public leaves out", viewer: olivia, method: "GET", path: fixed("/v1/home"), before: pushedPublicWebsite, wantStatus: 200,
			check: homeIs(websiteRow("public"), "")},
		{name: "an Owner's private repository shows to them alone", viewer: olivia, method: "GET", path: fixed("/v1/home"),
			before: func(f *orgFixture) { f.repoStore.RepoSummaries[f.website.ID] = repos.Summary{LastPushAt: now} }, wantStatus: 200,
			check: homeIs(websiteRow("private"), "")},
		{name: "a cursor nobody answered", viewer: nia, method: "GET", path: fixed("/v1/home?publicAfter=x"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "unchanged since the tag", viewer: nia, method: "GET", path: fixed("/v1/home"), headerFor: func(f *orgFixture) http.Header {
			return http.Header{"If-None-Match": {f.call(&f.nia, "GET", "/v1/home", "").Header().Get("Etag")}}
		}, wantStatus: 304},
	})
}
