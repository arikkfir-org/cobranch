package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// autoMergePath is the path of the auto-merge of website's branch of name.
func autoMergePath(name string) func(*orgFixture) string {
	return fixed("/v1/orgs/acme/repos/website/branches/" + name + "/auto-merge")
}

// withAutoMerge is viewer once feature's auto-merge is on, held by Olivia at version 7, by merge commit.
func withAutoMerge(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.AutoMerges[codetest.BranchID(f.website.ID, "feature")] = code.AutoMerge{Holder: code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}, Method: code.MethodMerge,
			Since: now, Version: 7}
		f.codeStore.Versions = 7
		return viewer(f)
	}
}

// heldBy checks that the answer is feature's auto-merge, held by Olivia, at version.
func heldBy(version int64) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		if got := decode[AutoMerge](t, body); got.Holder.Id != f.olivia.User.ID || got.Version != version {
			t.Errorf("auto-merge = %s, want Olivia's at version %d", body, version)
		}
	}
}

// endedBy checks that feature's auto-merge is off, turned off by Olivia.
func endedBy(t *testing.T, f *orgFixture, _ []byte) {
	t.Helper()
	b, err := f.codeStore.Branch(t.Context(), f.website.ID, "feature")
	if err != nil || b.AutoMerge != nil || b.AutoMergeEnded == nil || b.AutoMergeEnded.Reason != code.AutoMergeTurnedOff {
		t.Errorf("feature's auto-merge = %+v, ended %+v (%v); want turned off", b.AutoMerge, b.AutoMergeEnded, err)
	}
}

func TestGetAutoMergeAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "one that is on, with its version as ETag", viewer: withAutoMerge(olivia), method: "GET", path: autoMergePath("feature"), wantStatus: 200,
			wantHeader: http.Header{"Etag": {`"7"`}}, check: heldBy(7)},
		{name: "one the caller holds", viewer: withAutoMerge(olivia), method: "GET", path: autoMergePath("feature"),
			header: http.Header{"If-None-Match": {`"7"`}}, wantStatus: 304},
		{name: "one that is off", viewer: olivia, method: "GET", path: autoMergePath("feature"), wantStatus: 404, wantCode: "auto_merge.off"},
		{name: "a branch that doesn't live", viewer: olivia, method: "GET", path: autoMergePath("gone"), wantStatus: 404, wantCode: "branch.not_found"},
		{name: "a token with repo.read alone reads it", viewer: withAutoMerge(oliviaToken("repo.read")), method: "GET", path: autoMergePath("feature"),
			wantStatus: 200},
		{name: "a branch shows it", viewer: withAutoMerge(olivia), method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[Branch](t, body); got.AutoMerge == nil || got.AutoMerge.Version != 7 || got.AutoMergeEnded != nil {
					t.Errorf("feature = %s, want its auto-merge", body)
				}
			}},
	})
}

func TestEnableAutoMergeAPI(t *testing.T) {
	t.Parallel()
	path := autoMergePath("feature")
	none := http.Header{"If-None-Match": {"*"}}
	runOrgCases(t, []orgCase{
		{name: "on for a Blocked branch", viewer: olivia, method: "PUT", path: path, header: none, wantStatus: 201,
			wantHeader: http.Header{"Etag": {`"1"`}}, check: heldBy(1)},
		{name: "by a merge commit", viewer: olivia, method: "PUT", path: path, header: none, body: `{"method":"merge"}`, wantStatus: 201,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[AutoMerge](t, body); got.Method == nil || *got.Method != Merge {
					t.Errorf("auto-merge = %s, want a merge commit", body)
				}
			}},
		{name: "by a fast-forward, which the merge queue doesn't make", viewer: olivia, method: "PUT", path: path, header: none,
			body: `{"method":"fast_forward"}`, wantStatus: 400, wantCode: "method.invalid"},
		{name: "taken over at its version", viewer: withAutoMerge(olivia), method: "PUT", path: path, header: http.Header{"If-Match": {`"7"`}},
			wantStatus: 200, wantHeader: http.Header{"Etag": {`"8"`}}, check: heldBy(8)},
		{name: "taken over whatever its version", viewer: withAutoMerge(olivia), method: "PUT", path: path, header: http.Header{"If-Match": {"*"}},
			wantStatus: 200, check: heldBy(8)},
		{name: "at a version it isn't at", viewer: withAutoMerge(olivia), method: "PUT", path: path, header: http.Header{"If-Match": {`"6"`}},
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a new one while one is on", viewer: withAutoMerge(olivia), method: "PUT", path: path, header: none, wantStatus: 412,
			wantCode: "precondition.failed"},
		{name: "neither header", viewer: olivia, method: "PUT", path: path, wantStatus: 428, wantCode: "precondition.required"},
		{name: "both headers", viewer: olivia, method: "PUT", path: path, header: http.Header{"If-None-Match": {"*"}, "If-Match": {`"7"`}},
			wantStatus: 400, wantCode: "precondition.invalid"},
		{name: "main merges into nothing", viewer: olivia, method: "PUT", path: autoMergePath("main"), header: none, wantStatus: 409,
			wantCode: code.MergeDefault},
		{name: "a branch with nothing to merge", viewer: func(f *orgFixture) *auth.Authentication {
			f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) { b.Status, b.Facts.Ahead = code.StatusMerged, 0 })
			return &f.olivia
		}, method: "PUT", path: path, header: none, wantStatus: 409, wantCode: code.MergeNothing},
		{name: "a method there is none of", viewer: olivia, method: "PUT", path: path, header: none, body: `{"method":"rebase"}`,
			wantStatus: 400, wantCode: "method.invalid"},
		{name: "a token without repo.merge", viewer: oliviaToken("repo.read"), method: "PUT", path: path, header: none,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Member who doesn't read it finds no repository", viewer: maxim, method: "PUT", path: path, header: none,
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestDisableAutoMergeAPI(t *testing.T) {
	t.Parallel()
	path := autoMergePath("feature")
	runOrgCases(t, []orgCase{
		{name: "off at its version", viewer: withAutoMerge(olivia), method: "DELETE", path: path, header: http.Header{"If-Match": {`"7"`}},
			wantStatus: 204, check: endedBy},
		{name: "off whatever its version", viewer: withAutoMerge(olivia), method: "DELETE", path: path, header: http.Header{"If-Match": {"*"}},
			wantStatus: 204, check: endedBy},
		{name: "a branch then says who turned it off", viewer: func(f *orgFixture) *auth.Authentication {
			v := withAutoMerge(olivia)(f)
			if err := f.codeStore.DisableAutoMerge(t.Context(), f.olivia.User.ID, f.website.ID, "feature", 7); err != nil {
				t.Fatal(err)
			}
			return v
		}, method: "GET", path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if !strings.Contains(string(body), `"autoMergeEnded":{"at":`) || !strings.Contains(string(body), `"reason":"turned_off"`) ||
					strings.Contains(string(body), `"autoMerge":`) {
					t.Errorf("feature = %s, want its auto-merge turned off", body)
				}
			}},
		{name: "at a version it isn't at", viewer: withAutoMerge(olivia), method: "DELETE", path: path, header: http.Header{"If-Match": {`"6"`}},
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "without If-Match", viewer: withAutoMerge(olivia), method: "DELETE", path: path, wantStatus: 428, wantCode: "precondition.required"},
		{name: "one that is off", viewer: olivia, method: "DELETE", path: path, header: http.Header{"If-Match": {"*"}}, wantStatus: 404,
			wantCode: "auto_merge.off"},
		{name: "a token without repo.merge", viewer: withAutoMerge(oliviaToken("repo.read")), method: "DELETE", path: path,
			header: http.Header{"If-Match": {"*"}}, wantStatus: 403, wantCode: "auth.forbidden"},
	})
}
