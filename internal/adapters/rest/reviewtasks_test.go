package rest

import (
	"net/http"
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

func TestRequestReviewAPI(t *testing.T) {
	t.Parallel()
	const feature = "/v1/orgs/acme/repos/website/branches/feature/review"
	queued := func(t *testing.T, f *orgFixture, body []byte) {
		r := decode[ReviewTask](t, body)
		if r.TaskNumber != 1 || r.State != ReviewTaskStateQueued || r.Reason != nil || r.Agent.DisplayName != "critic" {
			t.Errorf("review = %s", body)
		}
		if b := f.codeStore.BranchList[f.website.ID]; b[1].Name != "feature" || len(b[1].ReviewTasks) != 1 || b[1].ReviewTasks[0].TaskNumber != 1 {
			t.Errorf("branch feature's review tasks = %+v", b[1].ReviewTasks)
		}
	}
	critic := `{"agent": "critic"}`
	runOrgCases(t, []orgCase{
		{name: "a Developer asks an agent for another review", viewer: withReviewAgents(maxDeveloping), method: http.MethodPost, path: fixed(feature),
			body: critic, wantStatus: 202, wantHeader: http.Header{"Location": {"/v1/orgs/acme/tasks/1"}}, check: queued},
		{name: "a branch whose name holds a slash", viewer: withReviewAgents(maxDeveloping), method: http.MethodPost,
			path: fixed("/v1/orgs/acme/repos/website/branches/feature%2Flogin/review"), body: critic, wantStatus: 202},
		{name: "a Reader may not", viewer: withReviewAgents(maxReading), method: http.MethodPost, path: fixed(feature), body: critic,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Member who doesn't read it finds nothing", viewer: withReviewAgents(maxim), method: http.MethodPost, path: fixed(feature), body: critic,
			wantStatus: 404, wantCode: "repository.not_found"},
		{name: "a branch the repository doesn't have", viewer: withReviewAgents(olivia), method: http.MethodPost,
			path: fixed("/v1/orgs/acme/repos/website/branches/gone/review"), body: critic, wantStatus: 404, wantCode: "branch.not_found"},
		{name: "main's pushes are never reviewed", viewer: withReviewAgents(olivia), method: http.MethodPost,
			path: fixed("/v1/orgs/acme/repos/website/branches/main/review"), body: critic, wantStatus: 409, wantCode: "review.off"},
		{name: "an agent none of whose reviewers takes the branch", viewer: withReviewAgents(olivia), method: http.MethodPost, path: fixed(feature),
			body: `{"agent": "Scout"}`, wantStatus: 409, wantCode: "review.off"},
		{name: "a name no agent has", viewer: withReviewAgents(olivia), method: http.MethodPost, path: fixed(feature),
			body: `{"agent": "Nobody"}`, wantStatus: 404, wantCode: "agent.not_found"},
		{name: "no name asks the only agent reviewing the head", viewer: withReviewAgents(olivia), method: http.MethodPost, path: fixed(feature),
			body: `{"agent": " "}`, wantStatus: 202, check: queued},
		{name: "no body asks the only agent reviewing the head", viewer: withReviewAgents(olivia), method: http.MethodPost, path: fixed(feature),
			wantStatus: 202, check: queued},
		{name: "no name while several agents review the head", viewer: reviewedBy(olivia, "critic", "scout"), method: http.MethodPost,
			path: fixed(feature), wantStatus: 400, wantCode: "review.agent_required"},
		{name: "no name while no agent reviews the head", viewer: reviewedBy(olivia), method: http.MethodPost, path: fixed(feature),
			wantStatus: 409, wantCode: "review.off"},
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

func TestBranchReviewTasksAPI(t *testing.T) {
	t.Parallel()
	critic, scout := uuid.New(), uuid.New()
	failed := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.ReviewTasks = []code.ReviewTask{
				{Agent: code.Principal{ID: critic, DisplayName: "Critic"}, TaskNumber: 7, State: code.ReviewFailed, Reason: "The model's provider refused the credentials."},
				{Agent: code.Principal{ID: scout, DisplayName: "Scout"}, TaskNumber: 8, State: code.ReviewRunning}}
		})
		return &f.olivia
	}
	runOrgCases(t, []orgCase{
		{name: "a branch lists its agents' review tasks", viewer: failed, method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website/branches/feature"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				b := decode[Branch](t, body)
				if b.ReviewTasks == nil || len(*b.ReviewTasks) != 2 || b.AiReview != nil {
					t.Fatalf("branch = %s", body)
				}
				first, second := (*b.ReviewTasks)[0], (*b.ReviewTasks)[1]
				if first.Agent.Id != critic || first.Agent.DisplayName != "Critic" || first.TaskNumber != 7 || first.State != ReviewTaskStateFailed ||
					first.Reason == nil || *first.Reason != "The model's provider refused the credentials." ||
					second.Agent.Id != scout || second.State != ReviewTaskStateRunning || second.Reason != nil {
					t.Errorf("branch = %s", body)
				}
			}},
		{name: "a branch without any lists none", viewer: olivia, method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website/branches/feature"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if b := decode[Branch](t, body); b.ReviewTasks != nil && len(*b.ReviewTasks) != 0 {
					t.Errorf("branch = %s", body)
				}
			}},
	})
}

func TestBranchReviewerCheckAPI(t *testing.T) {
	t.Parallel()
	security, alice := uuid.New(), uuid.New()
	failed := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
			b.Requirements = &git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: 1, Reviewers: []string{"Security", "Docs"}}}
		})
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.Checks = []code.Check{
				{Kind: code.CheckReviewer, Name: "Security", PrincipalID: security, ReviewerKind: auth.KindAgent, Reviewer: code.ReviewerFailed,
					Reason: "The model's provider refused the credentials."},
				{Kind: code.CheckReviewer, Name: "Docs", Reviewer: code.ReviewerMissing},
				{Kind: code.CheckReviewer, Name: "alice", PrincipalID: alice, ReviewerKind: auth.KindUser, Reviewer: code.ReviewerCannotApprove,
					Reason: code.BarredSuspended},
				{Kind: code.CheckAnnotation, Name: "ci/build"}}
		})
		return &f.olivia
	}
	runOrgCases(t, []orgCase{
		{name: "a required reviewer's check and why it failed", viewer: failed, method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				c := decode[Branch](t, body).Checks
				if len(c) != 4 || c[0].Kind != BranchCheckKindReviewer || c[0].Name == nil || *c[0].Name != "Security" ||
					c[0].AgentID == nil || *c[0].AgentID != security || c[0].PrincipalID == nil || *c[0].PrincipalID != security ||
					c[0].ReviewerKind == nil || *c[0].ReviewerKind != BranchCheckReviewerKindAgent ||
					c[0].ReviewerState == nil || *c[0].ReviewerState != ReviewerCheckStateFailed ||
					c[0].Reason == nil || *c[0].Reason != "The model's provider refused the credentials." || c[0].Count != nil || c[0].AiState != nil ||
					c[1].AgentID != nil || c[1].PrincipalID != nil || c[1].ReviewerState == nil || *c[1].ReviewerState != ReviewerCheckStateMissing ||
					c[2].AgentID != nil || c[2].PrincipalID == nil || *c[2].PrincipalID != alice || c[2].ReviewerKind == nil ||
					*c[2].ReviewerKind != BranchCheckReviewerKindUser || c[2].ReviewerState == nil || *c[2].ReviewerState != ReviewerCheckStateCannotApprove ||
					c[2].Reason == nil || *c[2].Reason != "suspended" || c[3].ReviewerState != nil || c[3].Reason != nil {
					t.Errorf("checks = %s", body)
				}
			}},
		{name: "main requires reviewers' approval", viewer: failed, method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/branches/main"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				r := decode[Branch](t, body).Requirements
				if r == nil || r.Reviews == nil || r.Reviews.RequiresAIReview || r.Reviews.Approvals != 1 ||
					len(r.Reviews.Reviewers) != 2 || r.Reviews.Reviewers[0] != "Security" {
					t.Errorf("requirements = %s", body)
				}
			}},
	})
}

func TestBranchRetiredChecksAPI(t *testing.T) {
	t.Parallel()
	stored := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.Checks = []code.Check{{Kind: checkRetiredAI}, {Kind: checkRetired, Name: "Alice"}}
		})
		return &f.olivia
	}
	runOrgCases(t, []orgCase{
		{name: "checks of the kinds Cobranch no longer works out", viewer: stored, method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				c := decode[Branch](t, body).Checks
				if len(c) != 2 || c[0].Kind != BranchCheckKindAi || c[0].Count != nil || c[0].Name != nil ||
					c[1].Kind != BranchCheckKindChangesRequested || c[1].Name == nil || *c[1].Name != "Alice" {
					t.Errorf("checks = %s", body)
				}
			}},
	})
}

func TestBranchApprovalsWaitAPI(t *testing.T) {
	t.Parallel()
	reviewing := func(f *orgFixture) *auth.Authentication {
		f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
			b.Status = code.StatusProcessing
			b.Checks = []code.Check{{Kind: code.CheckApprovals, Required: 1, Reviewer: code.ReviewerRunning}, {Kind: code.CheckAnnotation, Name: "ci/build"}}
		})
		return &f.olivia
	}
	runOrgCases(t, []orgCase{
		{name: "approvals that wait for an agent's review", viewer: reviewing, method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/branches/feature"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				c := decode[Branch](t, body).Checks
				if len(c) != 2 || c[0].Kind != BranchCheckKindApprovals || c[0].ReviewerState == nil || *c[0].ReviewerState != ReviewerCheckStateRunning ||
					c[0].Count == nil || *c[0].Count != 0 || c[0].Required == nil || *c[0].Required != 1 || c[0].AiState != nil || c[1].ReviewerState != nil {
					t.Errorf("checks = %s", body)
				}
			}},
	})
}
