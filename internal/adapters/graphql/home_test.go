package graphql

import (
	"testing"

	"cobranch.dev/internal/services/repos"
)

// homeDocument asks the home for every field of its rows.
const homeDocument = `{ home { yours { ...group } public { ...group } } } ` +
	`fragment group on HomeGroup { repositories { organization { slug name } repository { slug name description visibility } pushedAt } next }`

// websiteRow is the website as the home lists it once it was pushed to at now, with its visibility.
func websiteRow(visibility string) string {
	return `{"organization":{"slug":"acme","name":"Acme"},"repository":{"slug":"website","name":"Website","description":"","visibility":"` +
		visibility + `"},"pushedAt":"2026-10-30T12:00:00Z"}`
}

// pushedPublicWebsite turns Acme and the website public, and has the website pushed to at now.
func pushedPublicWebsite(f *orgFixture) {
	turnWebsitePublic(f)
	f.repoStore.RepoSummaries[f.website.ID] = repos.Summary{LastPushAt: now}
}

// homeOf is the home's answer with rows yours and public, and no next page.
func homeOf(yours, public string) []string {
	return []string{`{"data":{"home":{"yours":{"repositories":[` + yours + `],"next":null},"public":{"repositories":[` + public + `],"next":null}}}}`}
}

// TestHomeQuery checks Query.home for each kind of viewer, as TestHomeAPI does GET /v1/home.
func TestHomeQuery(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "signed out", before: pushedPublicWebsite, document: fixed(homeDocument), want: homeOf("", websiteRow("PUBLIC"))},
		{name: "signed out while the installation forbids public access", document: fixed(homeDocument), wantCode: unauthenticated},
		{name: "signed in, a member of nothing", viewer: nia, before: pushedPublicWebsite, document: fixed(homeDocument), want: homeOf("", websiteRow("PUBLIC"))},
		{name: "signed in, a member of nothing, nothing public", viewer: nia, document: fixed(homeDocument), want: homeOf("", "")},
		{name: "an Owner's own, which public leaves out", viewer: olivia, before: pushedPublicWebsite, document: fixed(homeDocument),
			want: homeOf(websiteRow("PUBLIC"), "")},
		{name: "a cursor nobody answered", viewer: nia, document: fixed(`{ home(yoursAfter: "x") { yours { next } } }`), wantCode: badUserInput},
	})
}
