package graphql

import (
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
)

// withAutoMerge is viewer once feature's auto-merge is on, held by Olivia at version 7, by merge commit.
func withAutoMerge(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.AutoMerges[codetest.BranchID(f.website.ID, "feature")] = code.AutoMerge{
			Holder: code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}, Method: code.MethodMerge, Since: archivedAt(0), Version: 7}
		f.codeStore.Versions = 7
		return viewer(f)
	}
}

func TestAutoMergeMutations(t *testing.T) {
	enable := func(branch, args string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { enableAutoMerge(repositoryID: "` + f.website.ID.String() + `", branch: "` + branch + `"` + args +
				`) { holder { displayName } method version } }`
		}
	}
	disable := func(args string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { disableAutoMerge(repositoryID: "` + f.website.ID.String() + `", branch: "feature"` + args + `) }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "on for a Blocked branch", viewer: olivia, document: enable("feature", ""),
			want: []string{`"enableAutoMerge":{"holder":{"displayName":"Olivia"},"method":null,"version":1}`}},
		{name: "by a merge commit", viewer: olivia, document: enable("feature", ", method: MERGE"), want: []string{`"method":"MERGE"`}},
		{name: "by a fast-forward, which the merge queue doesn't make", viewer: olivia, document: enable("feature", ", method: FAST_FORWARD"),
			wantCode: badUserInput, wantReason: "method.invalid"},
		{name: "taken over at its version", viewer: withAutoMerge(olivia), document: enable("feature", ", expectedVersion: 7"), want: []string{`"version":8`}},
		{name: "a new one while one is on", viewer: withAutoMerge(olivia), document: enable("feature", ""), wantCode: conflict, wantReason: "precondition.failed"},
		{name: "at a version it isn't at", viewer: withAutoMerge(olivia), document: enable("feature", ", expectedVersion: 6"), wantCode: conflict,
			wantReason: "precondition.failed"},
		{name: "a version there is none of", viewer: olivia, document: enable("feature", ", expectedVersion: 0"), wantCode: badUserInput,
			wantReason: "version.invalid"},
		{name: "main merges into nothing", viewer: olivia, document: enable("main", ""), wantCode: conflict, wantReason: code.MergeDefault},
		{name: "a Reader may not", viewer: maxHolding(auth.RoleReader), document: enable("feature", ""), wantCode: forbidden},
		{name: "a Member who doesn't read it finds no branch", viewer: maxim, document: enable("feature", ""), wantCode: notFound},
		{name: "off, whoever holds it", viewer: withAutoMerge(olivia), document: disable(""), want: []string{`"disableAutoMerge":true`}},
		{name: "off at its version", viewer: withAutoMerge(olivia), document: disable(", expectedVersion: 7"), want: []string{`"disableAutoMerge":true`}},
		{name: "off at a version it isn't at", viewer: withAutoMerge(olivia), document: disable(", expectedVersion: 6"), wantCode: conflict,
			wantReason: "precondition.failed"},
		{name: "off while it is off", viewer: olivia, document: disable(""), wantCode: notFound, wantReason: "auto_merge.off"},
	})
}

func TestAutoMergeQuery(t *testing.T) {
	feature := fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { ` +
		`autoMerge { holder { displayName } method since version } autoMergeEnded { reason } } } } }`)
	runOrgCases(t, []orgCase{
		{name: "a branch with auto-merge on", viewer: withAutoMerge(olivia), document: feature,
			want: []string{`"autoMerge":{"holder":{"displayName":"Olivia"},"method":"MERGE","since":"2026-11-02T09:00:00Z","version":7},"autoMergeEnded":null`}},
		{name: "a branch whose auto-merge was turned off", viewer: func(f *orgFixture) *auth.Authentication {
			v := withAutoMerge(olivia)(f)
			if err := f.codeStore.DisableAutoMerge(t.Context(), f.olivia.User.ID, f.website.ID, "feature", 7); err != nil {
				t.Fatal(err)
			}
			return v
		}, document: feature, want: []string{`"autoMerge":null,"autoMergeEnded":{"reason":"TURNED_OFF"}`}},
	})
}
