package graphql

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// reviewedByOlivia is the viewer of next after Olivia requested changes of main's head, c.
func reviewedByOlivia(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.Names[f.olivia.User.ID] = "Olivia"
		in := code.ReviewInput{State: code.ReviewChangesRequested, Body: "Rename the handler"}
		if _, err := f.codeStore.SubmitReview(context.Background(), f.olivia.User.ID, f.website.ID, shaOf("c"), in); err != nil {
			panic(err)
		}
		return next(f)
	}
}

func TestSubmitReviewMutation(t *testing.T) {
	submit := func(sha, input string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { submitReview(repositoryID: "` + f.website.ID.String() + `", sha: "` + sha + `", input: ` + input +
				`) { sha state body reviewer { displayName } byPerson reviewerKind } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "a Developer approves", viewer: maxHolding(auth.RoleDeveloper), document: submit(shaOf("c"), `{state: APPROVED, body: "Looks good"}`),
			want: []string{`"submitReview":{"sha":"` + shaOf("c") + `","state":"APPROVED","body":"Looks good","reviewer":{"displayName":"Max"},"byPerson":true,"reviewerKind":"user"}`}},
		{name: "an approval with its state alone", viewer: maxHolding(auth.RoleDeveloper), document: submit(shaOf("c"), `{state: APPROVED}`),
			want: []string{`"state":"APPROVED","body":""`}},
		{name: "a comment that says nothing", viewer: maxHolding(auth.RoleDeveloper), document: submit(shaOf("c"), `{state: NEUTRAL}`),
			wantCode: badUserInput, wantReason: "body.required"},
		{name: "a Reader may not", viewer: maxHolding(auth.RoleReader), document: submit(shaOf("c"), `{state: APPROVED}`), wantCode: forbidden},
		{name: "a Member who doesn't read it finds nothing", viewer: maxim, document: submit(shaOf("c"), `{state: APPROVED}`),
			wantCode: notFound, wantReason: "commit.not_found"},
		{name: "a commit the repository doesn't hold", viewer: olivia, document: submit(shaOf("e"), `{state: APPROVED}`),
			wantCode: notFound, wantReason: "commit.not_found"},
		{name: "an abbreviated commit", viewer: olivia, document: submit("ccccccc", `{state: APPROVED}`), wantCode: badUserInput, wantReason: "sha.invalid"},
	})
}

func TestSubmitReviewCommentsMutation(t *testing.T) {
	commented := func(branch, sha string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { submitReview(repositoryID: "` + f.website.ID.String() + `", sha: "` + shaOf("c") + `", input: {state: CHANGES_REQUESTED, branch: "` +
				branch + `", comments: [{anchor: {sha: "` + sha + `", path: "src/main.go", startLine: 3, endLine: 4}, body: "Rename this"}]}) { state } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "changes requested in a comment", viewer: maxHolding(auth.RoleDeveloper), document: commented("feature", shaOf("a")),
			want: []string{`"submitReview":{"state":"CHANGES_REQUESTED"}`}, check: func(t *testing.T, f *orgFixture, _ string) {
				want := []code.ReviewComment{{Anchor: code.Anchor{SHA: shaOf("a"), Path: "src/main.go", StartLine: 3, EndLine: 4}, Body: "Rename this"}}
				in := f.codeStore.Submitted[f.codeStore.ReviewList[f.website.ID][0].ID]
				if in.Branch != "feature" || !slices.Equal(in.Comments, want) {
					t.Errorf("submitted %+v, want comments %+v on feature", in, want)
				}
			}},
		{name: "comments on a branch the repository doesn't have", viewer: maxHolding(auth.RoleDeveloper), document: commented("nowhere", shaOf("a")),
			wantCode: badUserInput, wantReason: "branch.unknown"},
		{name: "a comment on a commit the repository doesn't hold", viewer: maxHolding(auth.RoleDeveloper), document: commented("feature", shaOf("e")),
			wantCode: badUserInput, wantReason: "anchor.commit_not_found"},
	})
}

func TestSubmitReviewRepliesMutation(t *testing.T) {
	threadID := "00000000-0000-7000-8000-000000000042"
	replied := func(branch, thread string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { submitReview(repositoryID: "` + f.website.ID.String() + `", sha: "` + shaOf("c") + `", input: {state: APPROVED, branch: "` +
				branch + `", replies: [{threadID: "` + thread + `", body: "Fixed, thanks"}]}) { state } }`
		}
	}
	runOrgCases(t, []orgCase{
		{name: "an approval with a reply", viewer: maxHolding(auth.RoleDeveloper), document: replied("feature", threadID),
			want: []string{`"submitReview":{"state":"APPROVED"}`}, check: func(t *testing.T, f *orgFixture, _ string) {
				want := []code.ReviewReply{{ThreadID: uuid.MustParse(threadID), Body: "Fixed, thanks"}}
				in := f.codeStore.Submitted[f.codeStore.ReviewList[f.website.ID][0].ID]
				if in.Branch != "feature" || !slices.Equal(in.Replies, want) {
					t.Errorf("submitted %+v, want replies %+v on feature", in, want)
				}
			}},
		{name: "a reply to an ID that names no thread", viewer: maxHolding(auth.RoleDeveloper), document: replied("feature", "nope"),
			wantCode: badUserInput, wantReason: "thread.unknown"},
		{name: "replies on a branch the repository doesn't have", viewer: maxHolding(auth.RoleDeveloper), document: replied("nowhere", threadID),
			wantCode: badUserInput, wantReason: "branch.unknown"},
	})
}

func TestCommitReviews(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	reviewOf := func(f *orgFixture) string {
		return `{ organization(slug: "acme") { repository(slug: "website") { review(id: "` + f.codeStore.ReviewList[f.website.ID][0].ID.String() +
			`") { state body reviewer { displayName } } } } }`
	}
	runOrgCases(t, []orgCase{
		{name: "a commit's", viewer: reviewedByOlivia(olivia),
			document: repo(`commit(sha: "` + shaOf("c") + `") { reviews { state body html reviewer { displayName } } }`),
			want:     []string{`"reviews":[{"state":"CHANGES_REQUESTED","body":"Rename the handler","html":"\u003cp\u003eRename the handler\u003c/p\u003e\n","reviewer":{"displayName":"Olivia"}}]`}},
		{name: "a branch head's", viewer: reviewedByOlivia(olivia), document: repo(`branches { name commit { reviews { state } } }`),
			want: []string{`{"name":"main","commit":{"reviews":[{"state":"CHANGES_REQUESTED"}]}}`, `{"name":"feature","commit":{"reviews":[]}}`}},
		{name: "one by its ID", viewer: reviewedByOlivia(olivia), document: reviewOf,
			want: []string{`"review":{"state":"CHANGES_REQUESTED","body":"Rename the handler","reviewer":{"displayName":"Olivia"}}`}},
		{name: "one that isn't there", viewer: olivia, document: repo(`review(id: "00000000-0000-7000-8000-000000000999") { state }`),
			want: []string{`"review":null`}},
		{name: "an ID that is none", viewer: olivia, document: repo(`review(id: "nope") { state }`), want: []string{`"review":null`}},
	})
}
