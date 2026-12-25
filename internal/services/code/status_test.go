package code_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

func TestEvaluate(t *testing.T) {
	build := func(s code.AnnotationStatus) []code.Annotation {
		return []code.Annotation{{Name: "ci/build", Status: s}}
	}
	requireBuild := git.Requirements{Branch: "main", Annotations: []string{"ci/build"}}
	resolved := git.Requirements{Branch: "main", ResolvedThreads: true}
	tests := []struct {
		name       string
		in         code.Standing
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "waiting for the push worker", in: code.Standing{Waiting: true, Facts: git.Facts{Ahead: 1}},
			want: code.StatusProcessing, wantChecks: []code.Check{}},
		{name: "a required annotation pending", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationPending)},
			want: code.StatusProcessing, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationPending}}},
		{name: "a required annotation in progress, even with nothing to merge", in: code.Standing{Requirements: requireBuild, Annotations: build(code.AnnotationInProgress)},
			want: code.StatusProcessing, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationInProgress}}},
		{name: "a required annotation missing", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build"}}},
		{name: "a required annotation failed", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationFailed)},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationFailed}}},
		{name: "an annotation nothing requires, pending", in: code.Standing{Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationPending)},
			want: code.StatusReady, wantChecks: []code.Check{}},
		{name: "behind its base, which the merge queue brings in", in: code.Standing{Facts: git.Facts{Ahead: 1, Behind: 4}},
			want: code.StatusReady, wantChecks: []code.Check{}},
		{name: "behind with nothing to merge", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Behind: 4}},
			want: code.StatusEmpty, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build"}}},
		{name: "merged", in: code.Standing{Facts: git.Facts{Behind: 2}, Merged: true},
			want: code.StatusMerged, wantChecks: []code.Check{}},
		{name: "ready", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 2}, Annotations: build(code.AnnotationSuccessful)},
			want: code.StatusReady, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationSuccessful, Met: true}}},
		{name: "a required annotation pending on a branch behind its base", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1, Behind: 1},
			Annotations: build(code.AnnotationPending)},
			want: code.StatusProcessing, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationPending}}},
		{name: "every review comment resolved", in: code.Standing{Requirements: resolved, Facts: git.Facts{Ahead: 1}},
			want: code.StatusReady, wantChecks: []code.Check{{Kind: code.CheckThreads, Met: true}}},
		{name: "review comments open", in: code.Standing{Requirements: resolved, Facts: git.Facts{Ahead: 1}, OpenThreads: 2},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckThreads, Count: 2}}},
		{name: "review comments open with nothing to merge", in: code.Standing{Requirements: resolved, OpenThreads: 1},
			want: code.StatusEmpty, wantChecks: []code.Check{{Kind: code.CheckThreads, Count: 1}}},
		{name: "review comments open where the base doesn't require them resolved", in: code.Standing{Facts: git.Facts{Ahead: 1}, OpenThreads: 2},
			want: code.StatusReady, wantChecks: []code.Check{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkEvaluate(t, tt.in, tt.want, tt.wantChecks) })
	}
}

func TestEvaluateLinkedIssue(t *testing.T) {
	linked := git.Requirements{Branch: "main", LinkedIssue: true}
	tests := []struct {
		name       string
		in         code.Standing
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "an issue linked", in: code.Standing{Requirements: linked, Facts: git.Facts{Ahead: 1}, LinkedIssue: true},
			want: code.StatusReady, wantChecks: []code.Check{{Kind: code.CheckIssue, Met: true}}},
		{name: "no issue linked", in: code.Standing{Requirements: linked, Facts: git.Facts{Ahead: 1}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckIssue}}},
		{name: "no issue linked with nothing to merge", in: code.Standing{Requirements: linked},
			want: code.StatusEmpty, wantChecks: []code.Check{{Kind: code.CheckIssue}}},
		{name: "no issue linked where the base doesn't require one", in: code.Standing{Facts: git.Facts{Ahead: 1}},
			want: code.StatusReady, wantChecks: []code.Check{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkEvaluate(t, tt.in, tt.want, tt.wantChecks) })
	}
}

func TestEvaluateReviews(t *testing.T) {
	alice, bob, carol, agent := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, agent)}
	}
	two := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: 2}}
	none := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{}}
	approvals := func(n int) code.Check {
		return code.Check{Kind: code.CheckApprovals, Count: n, Required: 2, Met: n >= 2}
	}
	tests := []struct {
		name       string
		in         code.Standing
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "no reviews where two approvals are required", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(0)}},
		{name: "two people approve", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2)}},
		{name: "the author's and the pusher's approvals don't count", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved), by(carol, "Carol", code.ReviewApproved)},
			Authors: []uuid.UUID{alice, bob}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1)}},
		{name: "an agent's approval counts", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(agent, "Critic", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2)}},
		{name: "a reviewer's latest review counts", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved), by(alice, "Alice", code.ReviewNeutral)}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1)}},
		{name: "a gone reviewer's approval doesn't count", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), {ID: uuid.New(), State: code.ReviewApproved, ReviewerKind: auth.KindUser}}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1)}},
		{name: "changes requested by anyone but a required reviewer don't block", in: code.Standing{Requirements: none, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(agent, "Critic", code.ReviewChangesRequested), by(alice, "Alice", code.ReviewChangesRequested)}},
			want: code.StatusReady, wantChecks: []code.Check{}},
		{name: "changes requested, then approved", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewChangesRequested), by(bob, "Bob", code.ReviewApproved), by(alice, "Alice", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2)}},
		{name: "reviews with no approvals required and none requesting changes", in: code.Standing{Requirements: none, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewNeutral)}},
			want: code.StatusReady, wantChecks: []code.Check{}},
		{name: "changes requested where the base requires no reviews", in: code.Standing{Requirements: git.Requirements{Branch: "main"}, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewChangesRequested)}},
			want: code.StatusReady, wantChecks: []code.Check{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, checks := code.Evaluate(tt.in)
			if got != tt.want {
				t.Errorf("Evaluate() = %s, want %s", got, tt.want)
			}
			if !reflect.DeepEqual(checks, tt.wantChecks) {
				t.Errorf("checks = %+v, want %+v", checks, tt.wantChecks)
			}
		})
	}
}

func TestEvaluateRequiredReviewer(t *testing.T) {
	alice, security := uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, security)}
	}
	approved, changes := by(security, "Security", code.ReviewApproved), by(security, "Security", code.ReviewChangesRequested)
	required := func(state code.ReviewTaskState, reason string) code.RequiredReviewer {
		return code.RequiredReviewer{Name: "Security", PrincipalID: security, Kind: auth.KindAgent, Reviews: true,
			Task: &code.ReviewTask{Agent: code.Principal{ID: security, DisplayName: "Security"}, TaskNumber: 7, State: state, Reason: reason}}
	}
	reviewers := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Reviewers: []string{"Security"}}}
	check := func(state code.ReviewerState, reason string) code.Check {
		return code.Check{Kind: code.CheckReviewer, Name: "Security", PrincipalID: security, ReviewerKind: auth.KindAgent, Reviewer: state, Reason: reason, Met: state == code.ReviewerApproved}
	}
	tests := []struct {
		name       string
		reviews    []code.Review
		required   code.RequiredReviewer
		authors    []uuid.UUID
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "a review task waiting for a member", required: required(code.ReviewWaiting, "outside"), want: code.StatusProcessing,
			wantChecks: []code.Check{check(code.ReviewerWaiting, "")}},
		{name: "a queued review task", required: required(code.ReviewQueued, ""), want: code.StatusProcessing,
			wantChecks: []code.Check{check(code.ReviewerQueued, "")}},
		{name: "a review asked for again after an approval", reviews: []code.Review{approved}, required: required(code.ReviewRunning, ""),
			want: code.StatusProcessing, wantChecks: []code.Check{check(code.ReviewerRunning, "")}},
		{name: "the reviewer approves", reviews: []code.Review{approved}, required: required(code.ReviewSucceeded, ""), want: code.StatusReady,
			wantChecks: []code.Check{check(code.ReviewerApproved, "")}},
		{name: "a person's approval isn't the reviewer's", reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			required: required(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerNotApproved, "")}},
		{name: "the reviewer requests changes", reviews: []code.Review{changes, by(alice, "Alice", code.ReviewChangesRequested)},
			required: required(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerChangesRequested, "")}},
		{name: "the reviewer only comments", reviews: []code.Review{by(security, "Security", code.ReviewNeutral)},
			required: required(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerNotApproved, "")}},
		{name: "the reviewer behind the head can't approve it", reviews: []code.Review{approved}, authors: []uuid.UUID{security},
			required: required(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerCannotApprove, code.BarredAuthor)}},
		{name: "its review task failed", required: required(code.ReviewFailed, "The model's provider refused the credentials."),
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerFailed, "The model's provider refused the credentials.")}},
		{name: "its review task was cancelled", required: required(code.ReviewCancelled, "Cancelled"), want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.ReviewerCancelled, "Cancelled")}},
		{name: "no review task and no review", required: code.RequiredReviewer{Name: "Security", PrincipalID: security, Kind: auth.KindAgent, Reviews: true},
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerUnreviewed, "")}},
		{name: "none of its reviewers takes the head", required: code.RequiredReviewer{Name: "Security", PrincipalID: security, Kind: auth.KindAgent},
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerNotReviewing, "")}},
		{name: "nobody has the username", required: code.RequiredReviewer{Name: "Security"}, want: code.StatusBlocked,
			wantChecks: []code.Check{{Kind: code.CheckReviewer, Name: "Security", Reviewer: code.ReviewerMissing}}},
		{name: "an approval stands once none of its reviewers takes the head", reviews: []code.Review{approved},
			required: code.RequiredReviewer{Name: "Security", PrincipalID: security, Kind: auth.KindAgent}, want: code.StatusReady,
			wantChecks: []code.Check{check(code.ReviewerApproved, "")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := code.Standing{Requirements: reviewers, Facts: git.Facts{Ahead: 1}, Reviews: tt.reviews, Authors: tt.authors,
				Required: []code.RequiredReviewer{tt.required}}
			checkEvaluate(t, in, tt.want, tt.wantChecks)
		})
	}
}

// TestEvaluateOtherOrganizationsAgent checks that a username an agent of another organization holds, which the
// branch learns only as taken, can't approve, whoever wrote the head, rather than being nobody's.
func TestEvaluateOtherOrganizationsAgent(t *testing.T) {
	in := code.Standing{Requirements: git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Reviewers: []string{"Security"}}},
		Facts: git.Facts{Ahead: 1}, Authors: []uuid.UUID{uuid.Nil}, Required: []code.RequiredReviewer{{Name: "Security", Barred: code.BarredPermission}}}
	checkEvaluate(t, in, code.StatusBlocked, []code.Check{{Kind: code.CheckReviewer, Name: "Security", Reviewer: code.ReviewerCannotApprove,
		Reason: code.BarredPermission}})
}

func TestEvaluateRequiredPerson(t *testing.T) {
	alice, bob, security := uuid.New(), uuid.New(), uuid.New()
	by := func(id uuid.UUID, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id}, ReviewerKind: kindOf(id, security)}
	}
	person := func(barred string) code.RequiredReviewer {
		return code.RequiredReviewer{Name: "alice", PrincipalID: alice, Kind: auth.KindUser, Barred: barred}
	}
	check := func(state code.ReviewerState, reason string) code.Check {
		return code.Check{Kind: code.CheckReviewer, Name: "alice", PrincipalID: alice, ReviewerKind: auth.KindUser, Reviewer: state,
			Reason: reason, Met: state == code.ReviewerApproved}
	}
	reviewing := code.RequiredReviewer{Name: "security", PrincipalID: security, Kind: auth.KindAgent, Reviews: true,
		Task: &code.ReviewTask{Agent: code.Principal{ID: security}, TaskNumber: 7, State: code.ReviewRunning}}
	tests := []struct {
		name       string
		reviews    []code.Review
		authors    []uuid.UUID
		required   []code.RequiredReviewer
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "waiting for the person blocks", required: []code.RequiredReviewer{person("")}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.ReviewerUnreviewed, "")}},
		{name: "another's approval isn't theirs", reviews: []code.Review{by(bob, code.ReviewApproved)}, required: []code.RequiredReviewer{person("")},
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerUnreviewed, "")}},
		{name: "the person approves", reviews: []code.Review{by(alice, code.ReviewApproved)}, required: []code.RequiredReviewer{person("")},
			want: code.StatusReady, wantChecks: []code.Check{check(code.ReviewerApproved, "")}},
		{name: "the person requests changes", reviews: []code.Review{by(alice, code.ReviewChangesRequested)},
			required: []code.RequiredReviewer{person("")}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.ReviewerChangesRequested, "")}},
		{name: "the person only comments", reviews: []code.Review{by(alice, code.ReviewNeutral)}, required: []code.RequiredReviewer{person("")},
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerNotApproved, "")}},
		{name: "the person pushed the head", reviews: []code.Review{by(alice, code.ReviewApproved)}, authors: []uuid.UUID{alice},
			required: []code.RequiredReviewer{person("")}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.ReviewerCannotApprove, code.BarredAuthor)}},
		{name: "the person may not review in the repository", required: []code.RequiredReviewer{person(code.BarredPermission)},
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.ReviewerCannotApprove, code.BarredPermission)}},
		{name: "the person is suspended", reviews: []code.Review{by(alice, code.ReviewChangesRequested)},
			required: []code.RequiredReviewer{person(code.BarredSuspended)}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.ReviewerCannotApprove, code.BarredSuspended)}},
		{name: "an approval stands once the person may no longer review", reviews: []code.Review{by(alice, code.ReviewApproved)},
			required: []code.RequiredReviewer{person(code.BarredPermission)}, want: code.StatusReady,
			wantChecks: []code.Check{check(code.ReviewerApproved, "")}},
		{name: "an agent reviewing beside the person keeps the branch processing", required: []code.RequiredReviewer{person(""), reviewing},
			want: code.StatusProcessing, wantChecks: []code.Check{check(code.ReviewerUnreviewed, ""), {Kind: code.CheckReviewer, Name: "security",
				PrincipalID: security, ReviewerKind: auth.KindAgent, Reviewer: code.ReviewerRunning}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := code.Standing{Requirements: git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Reviewers: []string{"alice"}}},
				Facts: git.Facts{Ahead: 1}, Reviews: tt.reviews, Authors: tt.authors, Required: tt.required}
			checkEvaluate(t, in, tt.want, tt.wantChecks)
		})
	}
}

// checkEvaluate checks that Evaluate finds in at status want, for the checks want.
func checkEvaluate(t *testing.T, in code.Standing, want code.BranchStatus, wantChecks []code.Check) {
	t.Helper()
	got, checks := code.Evaluate(in)
	if got != want {
		t.Errorf("Evaluate() = %s, want %s", got, want)
	}
	if !reflect.DeepEqual(checks, wantChecks) {
		t.Errorf("checks = %+v, want %+v", checks, wantChecks)
	}
}

func TestEvaluateApprovalsWhileReviewed(t *testing.T) {
	alice, bob, critic := uuid.New(), uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, critic, bob)}
	}
	approved := by(critic, "Critic", code.ReviewApproved)
	task := func(state code.ReviewTaskState) []code.ReviewTask {
		return []code.ReviewTask{{Agent: code.Principal{ID: critic, DisplayName: "Critic"}, TaskNumber: 7, State: state}}
	}
	reviews := func(approvals int) git.Requirements {
		return git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: approvals}}
	}
	approvals := func(n, required int, state code.ReviewerState) code.Check {
		return code.Check{Kind: code.CheckApprovals, Count: n, Required: required, Reviewer: state, Met: n >= required}
	}
	tests := []struct {
		name         string
		requirements git.Requirements
		reviews      []code.Review
		tasks        []code.ReviewTask
		want         code.BranchStatus
		wantChecks   []code.Check
	}{
		{name: "an agent's approval is the one required", requirements: reviews(1), reviews: []code.Review{approved},
			tasks: task(code.ReviewSucceeded), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "a person's approval is the one required", requirements: reviews(1), reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			tasks: task(code.ReviewSucceeded), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "an agent's approval beside a person's", requirements: reviews(2),
			reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), approved}, tasks: task(code.ReviewSucceeded),
			want: code.StatusReady, wantChecks: []code.Check{approvals(2, 2, "")}},
		{name: "an agent's approval counts once", requirements: reviews(2), reviews: []code.Review{approved, approved},
			tasks: task(code.ReviewSucceeded), want: code.StatusBlocked, wantChecks: []code.Check{approvals(1, 2, "")}},
		{name: "another agent's approval counts while one reviews", requirements: reviews(1),
			reviews: []code.Review{by(bob, "Bot", code.ReviewApproved)},
			tasks:   task(code.ReviewRunning), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "an agent still reviewing keeps the branch processing", requirements: reviews(1),
			tasks: task(code.ReviewRunning), want: code.StatusProcessing, wantChecks: []code.Check{approvals(0, 1, code.ReviewerRunning)}},
		{name: "a review task waiting for a member keeps the branch processing", requirements: reviews(1),
			tasks: task(code.ReviewWaiting), want: code.StatusProcessing, wantChecks: []code.Check{approvals(0, 1, code.ReviewerWaiting)}},
		{name: "a person's approval while an agent reviews", requirements: reviews(1), reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			tasks: task(code.ReviewQueued), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "a review asked for again after its approval", requirements: reviews(1), reviews: []code.Review{approved},
			tasks: task(code.ReviewRunning), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "a failed review task leaves the count short", requirements: reviews(1),
			tasks: []code.ReviewTask{{Agent: code.Principal{ID: critic}, TaskNumber: 7, State: code.ReviewFailed, Reason: "Timed out"}},
			want:  code.StatusBlocked, wantChecks: []code.Check{approvals(0, 1, "")}},
		{name: "an agent's request for changes doesn't block unless it's required", requirements: reviews(1),
			reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(critic, "Critic", code.ReviewChangesRequested)},
			tasks:   task(code.ReviewSucceeded), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, "")}},
		{name: "a required reviewer's approval counts toward approvals", requirements: git.Requirements{Branch: "main",
			Reviews: &git.ReviewRequirements{Approvals: 1, Reviewers: []string{"Critic"}}}, reviews: []code.Review{approved},
			tasks: task(code.ReviewSucceeded), want: code.StatusReady,
			wantChecks: []code.Check{approvals(1, 1, ""), {Kind: code.CheckReviewer, Name: "Critic", PrincipalID: critic, ReviewerKind: auth.KindAgent, Reviewer: code.ReviewerApproved, Met: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkReviewed(t, critic, tt.requirements, tt.reviews, tt.tasks, tt.want, tt.wantChecks)
		})
	}
}

// checkReviewed checks that Evaluate finds a branch one commit ahead, whose head has reviews and the review tasks
// tasks, at status want, for the checks want: every agent requirements name is the agent critic, with the first task.
func checkReviewed(t *testing.T, critic uuid.UUID, requirements git.Requirements, reviews []code.Review, tasks []code.ReviewTask,
	want code.BranchStatus, wantChecks []code.Check) {
	t.Helper()
	in := code.Standing{Requirements: requirements, Facts: git.Facts{Ahead: 1}, Reviews: reviews, Tasks: tasks}
	for _, name := range in.Requirements.Reviews.Reviewers {
		in.Required = append(in.Required, code.RequiredReviewer{Name: name, PrincipalID: critic, Kind: auth.KindAgent, Reviews: true, Task: &tasks[0]})
	}
	checkEvaluate(t, in, want, wantChecks)
}

func TestEvaluateApprovalKinds(t *testing.T) {
	one := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: 1}}
	tests := []struct {
		name      string
		kind      auth.Kind
		authored  bool
		want      code.BranchStatus
		wantCount int
	}{
		{name: "a person's approval counts", kind: auth.KindUser, want: code.StatusReady, wantCount: 1},
		{name: "an agent's approval counts", kind: auth.KindAgent, want: code.StatusReady, wantCount: 1},
		{name: "an API key's approval counts", kind: auth.KindAPIKey, want: code.StatusReady, wantCount: 1},
		{name: "a job's approval doesn't count", kind: auth.KindJob, want: code.StatusBlocked},
		{name: "a delivery target's approval doesn't count", kind: auth.KindTarget, want: code.StatusBlocked},
		{name: "an agent behind the head doesn't count", kind: auth.KindAgent, authored: true, want: code.StatusBlocked},
		{name: "an API key behind the head doesn't count", kind: auth.KindAPIKey, authored: true, want: code.StatusBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := uuid.New()
			in := code.Standing{Requirements: one, Facts: git.Facts{Ahead: 1},
				Reviews: []code.Review{{ID: uuid.New(), State: code.ReviewApproved, Reviewer: &code.Principal{ID: id}, ReviewerKind: tt.kind}}}
			if tt.authored {
				in.Authors = []uuid.UUID{id}
			}
			checkEvaluate(t, in, tt.want, []code.Check{{Kind: code.CheckApprovals, Count: tt.wantCount, Required: 1, Met: tt.wantCount == 1}})
		})
	}
}

// kindOf is the kind of the principal id: an agent where agents hold it, a person otherwise.
func kindOf(id uuid.UUID, agents ...uuid.UUID) auth.Kind {
	if slices.Contains(agents, id) {
		return auth.KindAgent
	}
	return auth.KindUser
}
