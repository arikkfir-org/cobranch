package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// describedFeature has website's feature described at version 3.
func describedFeature(f *orgFixture) {
	f.codeStore.Descriptions[codetest.BranchID(f.website.ID, "feature")] = code.BranchDescription{Markdown: "Adds the login.", Version: 3}
}

// describedAs checks that feature's description is now markdown at version.
func describedAs(markdown string, version int64) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		t.Helper()
		got := f.codeStore.Descriptions[codetest.BranchID(f.website.ID, "feature")]
		answer := decode[BranchDescription](t, body)
		if got.Markdown != markdown || got.Version != version || answer.Description != markdown || answer.Version != version {
			t.Errorf("feature's description is %+v and the answer %s, want %q at version %d", got, body, markdown, version)
		}
	}
}

func TestDescribeBranchAPI(t *testing.T) {
	t.Parallel()
	const description = "/v1/orgs/acme/repos/website/branches/feature/description"
	at := func(version string) http.Header { return http.Header{"If-Match": {version}} }
	runOrgCases(t, []orgCase{
		{name: "from the version the viewer read", viewer: olivia, method: "PUT", path: fixed(description), before: describedFeature, header: at(`"3"`),
			body: `{"description":"Adds the login form."}`, wantStatus: 200, wantHeader: http.Header{"Etag": {`"4"`}}, check: describedAs("Adds the login form.", 4)},
		{name: "from whatever it is", viewer: olivia, method: "PUT", path: fixed(description), before: describedFeature, header: at("*"),
			body: `{"description":""}`, wantStatus: 200, check: describedAs("", 4)},
		{name: "a branch never described, from version 0", viewer: olivia, method: "PUT", path: fixed(description), header: at(`"0"`),
			body: `{"description":"Adds the login."}`, wantStatus: 200, check: describedAs("Adds the login.", 1)},
		{name: "from a version since replaced", viewer: olivia, method: "PUT", path: fixed(description), before: describedFeature, header: at(`"2"`),
			body: `{"description":"Adds y."}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a tag that names no version", viewer: olivia, method: "PUT", path: fixed(description), header: at(`W/"3"`),
			body: `{"description":"Adds y."}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "no If-Match", viewer: olivia, method: "PUT", path: fixed(description), body: `{"description":"Adds y."}`,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "too long", viewer: olivia, method: "PUT", path: fixed(description), header: at("*"),
			body: `{"description":"` + strings.Repeat("a", code.MaxDescription+1) + `"}`, wantStatus: 400},
		{name: "main, which merges into nothing", viewer: olivia, method: "PUT", path: fixed("/v1/orgs/acme/repos/website/branches/main/description"),
			header: at("*"), body: `{"description":"Main."}`, wantStatus: 400, wantCode: "branch.default"},
		{name: "a branch that doesn't live", viewer: olivia, method: "PUT", path: fixed("/v1/orgs/acme/repos/website/branches/gone/description"),
			header: at("*"), body: `{"description":"Gone."}`, wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a token without repo.push", viewer: oliviaToken("repo.read"), method: "PUT", path: fixed(description), header: at("*"),
			body: `{"description":"Adds y."}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, method: "PUT", path: fixed(description), header: at("*"),
			body: `{"description":"Adds y."}`, wantStatus: 404, wantCode: "repository.not_found"},
		{name: "the branch's read carries it", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"), before: describedFeature,
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Branch](t, body).Description; d == nil || d.Description != "Adds the login." || d.Version != 3 {
					t.Errorf("feature = %s, want its description", body)
				}
			}},
		{name: "main's read carries none", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/main"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if strings.Contains(string(body), `"description"`) {
					t.Errorf("main = %s, want no description", body)
				}
			}},
	})
}
