package graphql

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// withReviewAgents is viewer with agents Critic, which reviews every branch but main, and Scout, which reviews none.
func withReviewAgents(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.ReviewAgents["critic"], f.codeStore.ReviewAgents["scout"] = true, false
		return viewer(f)
	}
}

func TestRequestReviewMutation(t *testing.T) {
	request := func(branch, agent string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { requestReview(repositoryID: "` + f.website.ID.String() + `", branch: "` + branch + `", agent: "` + agent + `") ` +
				`{ agent { displayName } taskNumber state reason } }`
		}
	}
	// unnamed asks for another review as a client of AIReview did: without an agent, selecting AIReview's fields.
	unnamed := func(f *orgFixture) string {
		return `mutation { requestReview(repositoryID: "` + f.website.ID.String() + `", branch: "feature") { taskNumber state reason } }`
	}
	runOrgCases(t, []orgCase{
		{name: "a Developer asks an agent for another review", viewer: withReviewAgents(maxHolding(auth.RoleDeveloper)), document: request("feature", "Critic"),
			want: []string{`"requestReview":{"agent":{"displayName":"Critic"},"taskNumber":1,"state":"QUEUED","reason":null}`}},
		{name: "a branch whose name holds a slash", viewer: withReviewAgents(olivia), document: request("feature/login", "critic"), want: []string{`"state":"QUEUED"`}},
		{name: "a Reader may not", viewer: withReviewAgents(maxHolding(auth.RoleReader)), document: request("feature", "critic"), wantCode: forbidden},
		{name: "a branch the repository doesn't have", viewer: withReviewAgents(olivia), document: request("gone", "critic"), wantCode: notFound,
			wantReason: "branch.not_found"},
		{name: "main's pushes are never reviewed", viewer: withReviewAgents(olivia), document: request("main", "critic"), wantCode: conflict,
			wantReason: "review.off"},
		{name: "an agent none of whose reviewers takes the branch", viewer: withReviewAgents(olivia), document: request("feature", "Scout"),
			wantCode: conflict, wantReason: "review.off"},
		{name: "a name no agent has", viewer: withReviewAgents(olivia), document: request("feature", "Nobody"), wantCode: notFound,
			wantReason: "agent.not_found"},
		{name: "no name asks the only agent reviewing the head", viewer: withReviewAgents(olivia), document: unnamed,
			want: []string{`"requestReview":{"taskNumber":1,"state":"QUEUED","reason":null}`}},
		{name: "no name while several agents review the head", viewer: reviewedBy(olivia, "critic", "scout"), document: unnamed,
			wantCode: badUserInput, wantReason: "review.agent_required"},
		{name: "no name while no agent reviews the head", viewer: reviewedBy(olivia), document: unnamed, wantCode: conflict, wantReason: "review.off"},
	})
}

// reviewedBy is viewer in a fixture whose agents critic and scout review a branch's head when names name them.
func reviewedBy(viewer func(f *orgFixture) *auth.Authentication, names ...string) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		for _, name := range []string{"critic", "scout"} {
			f.codeStore.ReviewAgents[name] = slices.Contains(names, name)
		}
		return viewer(f)
	}
}

func TestBranchReviewTasks(t *testing.T) {
	critic := uuid.New()
	waiting := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.ReviewTasks = []code.ReviewTask{{Agent: code.Principal{ID: critic, DisplayName: "Critic"}, TaskNumber: 7, State: code.ReviewWaiting,
				Reason: "Pushed from outside the organization."}}
		})
		return &f.olivia
	}
	document := fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { ` +
		`aiReview { taskNumber } reviewTasks { agent { id displayName } taskNumber state reason } } } } }`)
	runOrgCases(t, []orgCase{
		{name: "a branch lists its agents' review tasks", viewer: waiting, document: document,
			want: []string{`"aiReview":null,"reviewTasks":[{"agent":{"id":"` + critic.String() + `","displayName":"Critic"},"taskNumber":7,` +
				`"state":"WAITING","reason":"Pushed from outside the organization."}]`}},
		{name: "a branch without any", viewer: olivia, document: document, want: []string{`"reviewTasks":[]`}},
	})
}

func TestBranchReviewerCheck(t *testing.T) {
	security, alice := uuid.New(), uuid.New()
	cancelled := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
			b.Requirements = &git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Reviewers: []string{"Security"}}}
		})
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.Checks = []code.Check{
				{Kind: code.CheckReviewer, Name: "Security", PrincipalID: security, ReviewerKind: auth.KindAgent, Reviewer: code.ReviewerCancelled,
					Reason: "A newer push to the branch superseded it."},
				{Kind: code.CheckReviewer, Name: "alice", PrincipalID: alice, ReviewerKind: auth.KindUser, Reviewer: code.ReviewerCannotApprove,
					Reason: code.BarredPermission},
				{Kind: code.CheckReviewer, Name: "Docs", Reviewer: code.ReviewerMissing}}
		})
		return &f.olivia
	}
	branch := func(name, fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "` + name + `") { ` + fields + ` } } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "required reviewers' checks", viewer: cancelled, document: branch("feature", "checks { kind name principalID reviewerKind agentID reviewerState aiState reason count met }"),
			want: []string{`"checks":[{"kind":"REVIEWER","name":"Security","principalID":"` + security.String() + `","reviewerKind":"agent",` +
				`"agentID":"` + security.String() + `","reviewerState":"CANCELLED","aiState":null,` +
				`"reason":"A newer push to the branch superseded it.","count":null,"met":false},` +
				`{"kind":"REVIEWER","name":"alice","principalID":"` + alice.String() + `","reviewerKind":"user","agentID":null,` +
				`"reviewerState":"CANNOT_APPROVE","aiState":null,"reason":"lacks reviews.submit on this repository","count":null,"met":false},` +
				`{"kind":"REVIEWER","name":"Docs","principalID":null,"reviewerKind":null,"agentID":null,"reviewerState":"MISSING","aiState":null,` +
				`"reason":null,"count":null,"met":false}]`}},
		{name: "main requires an agent's approval", viewer: cancelled, document: branch("main", "requirements { reviews { approvals reviewers requiresAIReview } }"),
			want: []string{`"reviews":{"approvals":0,"reviewers":["Security"],"requiresAIReview":false}`}},
	})
}

func TestBranchApprovalsWait(t *testing.T) {
	reviewing := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.Checks = []code.Check{{Kind: code.CheckApprovals, Required: 1, Reviewer: code.ReviewerQueued}, {Kind: code.CheckApprovals, Count: 1, Required: 1, Met: true}}
		})
		return &f.olivia
	}
	document := fixed(`{ organization(slug: "acme") { repository(slug: "website") { branch(name: "feature") { checks { kind reviewerState count required met } } } } }`)
	runOrgCases(t, []orgCase{
		{name: "approvals that wait for an agent's review, and approvals met", viewer: reviewing, document: document,
			want: []string{`"checks":[{"kind":"APPROVALS","reviewerState":"QUEUED","count":0,"required":1,"met":false},` +
				`{"kind":"APPROVALS","reviewerState":null,"count":1,"required":1,"met":true}]`}},
	})
}
