package graphql

import (
	"strconv"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// describing is Olivia once website's feature is described at version 3.
func describing(f *orgFixture) *auth.Authentication {
	f.codeStore.Descriptions[codetest.BranchID(f.website.ID, "feature")] = code.BranchDescription{Markdown: "Adds the login.", Version: 3}
	return &f.olivia
}

func TestDescribeBranchMutation(t *testing.T) {
	describe := func(branch, description string, expected int) func(*orgFixture) string {
		return func(f *orgFixture) string {
			args := `repositoryID: "` + f.website.ID.String() + `", branch: "` + branch + `", description: ` + strconv.Quote(description)
			if expected != int(code.AnyDescription) {
				args += ", expectedVersion: " + strconv.Itoa(expected)
			}
			return `mutation { describeBranch(` + args + `) { description version } }`
		}
	}
	const anyVersion = int(code.AnyDescription)
	runOrgCases(t, []orgCase{
		{name: "from the version the viewer read", viewer: describing, document: describe("feature", "Adds the login form.", 3),
			want: []string{`"describeBranch":{"description":"Adds the login form.","version":4}`}},
		{name: "from whatever it is", viewer: describing, document: describe("feature", "", anyVersion), want: []string{`"describeBranch":{"description":"","version":4}`}},
		{name: "from a version since replaced", viewer: describing, document: describe("feature", "Adds y.", 2), wantCode: conflict, wantReason: "precondition.failed"},
		{name: "a version no description has", viewer: olivia, document: describe("feature", "Adds y.", -2), wantCode: badUserInput, wantReason: "version.invalid"},
		{name: "main, which merges into nothing", viewer: olivia, document: describe("main", "Main.", anyVersion), wantCode: badUserInput, wantReason: "branch.default"},
		{name: "a Developer describes", viewer: maxHolding(auth.RoleDeveloper), document: describe("feature", "Adds y.", anyVersion),
			want: []string{`"describeBranch":{"description":"Adds y.","version":1}`}},
		{name: "a Reader may not", viewer: maxHolding(auth.RoleReader), document: describe("feature", "Adds y.", anyVersion), wantCode: forbidden},
		{name: "a branch that doesn't live", viewer: olivia, document: describe("gone", "Gone.", anyVersion), wantCode: notFound, wantReason: "branch.not_found"},
	})
}

func TestBranchDescriptionQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a branch's", viewer: describing, document: repo(`branch(name: "feature") { description { description version } }`),
			want: []string{`"branch":{"description":{"description":"Adds the login.","version":3}}`}},
		{name: "none for main", viewer: describing, document: repo(`branch(name: "main") { description { version } }`),
			want: []string{`"branch":{"description":null}`}},
	})
}
