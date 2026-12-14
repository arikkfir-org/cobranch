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
	zero, two := 0, 2
	build := func(s code.AnnotationStatus) []code.Annotation {
		return []code.Annotation{{Name: "ci/build", Status: s}}
	}
	requireBuild := git.Requirements{Branch: "main", Annotations: []string{"ci/build"}}
	linear := git.Requirements{Branch: "main", LinearHistory: true}
	upToDate := code.Check{Kind: code.CheckUpToDate, Met: true}
	tests := []struct {
		name       string
		in         code.Standing
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "waiting for the push worker", in: code.Standing{Waiting: true, Facts: git.Facts{Ahead: 1}},
			want: code.StatusProcessing, wantChecks: []code.Check{upToDate}},
		{name: "a required annotation pending", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationPending)},
			want: code.StatusProcessing, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationPending}, upToDate}},
		{name: "a required annotation in progress, even with nothing to merge", in: code.Standing{Requirements: requireBuild, Annotations: build(code.AnnotationInProgress)},
			want: code.StatusProcessing, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationInProgress}, upToDate}},
		{name: "a required annotation missing", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build"}, upToDate}},
		{name: "a required annotation failed", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationFailed)},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationFailed}, upToDate}},
		{name: "an annotation nothing requires, pending", in: code.Standing{Facts: git.Facts{Ahead: 1}, Annotations: build(code.AnnotationPending)},
			want: code.StatusReady, wantChecks: []code.Check{upToDate}},
		{name: "merges where linear history is required", in: code.Standing{Requirements: linear, Facts: git.Facts{Ahead: 3, Merges: &two}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckLinearHistory, Count: 2}, upToDate}},
		{name: "merges nobody counted where linear history is required", in: code.Standing{Requirements: linear, Facts: git.Facts{Ahead: 1}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckLinearHistory}, upToDate}},
		{name: "nothing to merge where linear history is required", in: code.Standing{Requirements: linear},
			want: code.StatusEmpty, wantChecks: []code.Check{{Kind: code.CheckLinearHistory, Met: true}, upToDate}},
		{name: "linear", in: code.Standing{Requirements: linear, Facts: git.Facts{Ahead: 1, Merges: &zero}},
			want: code.StatusReady, wantChecks: []code.Check{{Kind: code.CheckLinearHistory, Met: true}, upToDate}},
		{name: "behind its base", in: code.Standing{Facts: git.Facts{Ahead: 1, Behind: 4}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckUpToDate, Count: 4}}},
		{name: "behind with nothing to merge", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Behind: 4}},
			want: code.StatusEmpty, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build"}, {Kind: code.CheckUpToDate, Count: 4}}},
		{name: "merged", in: code.Standing{Facts: git.Facts{Behind: 2}, Merged: true},
			want: code.StatusMerged, wantChecks: []code.Check{{Kind: code.CheckUpToDate, Count: 2}}},
		{name: "ready", in: code.Standing{Requirements: requireBuild, Facts: git.Facts{Ahead: 2}, Annotations: build(code.AnnotationSuccessful)},
			want: code.StatusReady, wantChecks: []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationSuccessful, Met: true}, upToDate}},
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

func TestEvaluateReviews(t *testing.T) {
	alice, bob, carol, agent := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, agent)}
	}
	two := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: 2}}
	none := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{}}
	upToDate := code.Check{Kind: code.CheckUpToDate, Met: true}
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
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(0), upToDate}},
		{name: "two people approve", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2), upToDate}},
		{name: "the author's and the pusher's approvals don't count", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved), by(carol, "Carol", code.ReviewApproved)},
			Authors: []uuid.UUID{alice, bob}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1), upToDate}},
		{name: "an agent's approval counts", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(agent, "AI reviewer", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2), upToDate}},
		{name: "a reviewer's latest review counts", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), by(bob, "Bob", code.ReviewApproved), by(alice, "Alice", code.ReviewNeutral)}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1), upToDate}},
		{name: "a gone reviewer's approval doesn't count", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), {ID: uuid.New(), State: code.ReviewApproved, ReviewerKind: auth.KindUser}}},
			want: code.StatusBlocked, wantChecks: []code.Check{approvals(1), upToDate}},
		{name: "changes requested by anyone block, an agent's too", in: code.Standing{Requirements: none, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(agent, "AI reviewer", code.ReviewChangesRequested), by(alice, "Alice", code.ReviewChangesRequested)}},
			want: code.StatusBlocked, wantChecks: []code.Check{{Kind: code.CheckChangesRequested, Name: "AI reviewer"},
				{Kind: code.CheckChangesRequested, Name: "Alice"}, upToDate}},
		{name: "changes requested, then approved", in: code.Standing{Requirements: two, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewChangesRequested), by(bob, "Bob", code.ReviewApproved), by(alice, "Alice", code.ReviewApproved)}},
			want: code.StatusReady, wantChecks: []code.Check{approvals(2), upToDate}},
		{name: "reviews with no approvals required and none requesting changes", in: code.Standing{Requirements: none, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewNeutral)}},
			want: code.StatusReady, wantChecks: []code.Check{upToDate}},
		{name: "changes requested where the base requires no reviews", in: code.Standing{Requirements: git.Requirements{Branch: "main"}, Facts: git.Facts{Ahead: 1},
			Reviews: []code.Review{by(alice, "Alice", code.ReviewChangesRequested)}},
			want: code.StatusReady, wantChecks: []code.Check{upToDate}},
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

func TestEvaluateAI(t *testing.T) {
	alice, reviewer := uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, reviewer)}
	}
	approved, changes := by(reviewer, "AI reviewer", code.ReviewApproved), by(reviewer, "AI reviewer", code.ReviewChangesRequested)
	task := func(state code.ReviewTaskState, reason string) code.AIReviewer {
		return code.AIReviewer{ID: reviewer, Task: &code.AIReview{TaskNumber: 7, State: state, Reason: reason}}
	}
	ai := git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{AI: true}}
	upToDate := code.Check{Kind: code.CheckUpToDate, Met: true}
	check := func(state code.AIState, reason string) code.Check {
		return code.Check{Kind: code.CheckAI, AI: state, Reason: reason, Met: state == code.AIApproved}
	}
	tests := []struct {
		name       string
		reviews    []code.Review
		reviewer   code.AIReviewer
		want       code.BranchStatus
		wantChecks []code.Check
	}{
		{name: "a review task waiting for a member", reviewer: task(code.ReviewWaiting, "outside"), want: code.StatusProcessing,
			wantChecks: []code.Check{check(code.AIWaiting, ""), upToDate}},
		{name: "a queued review task", reviewer: task(code.ReviewQueued, ""), want: code.StatusProcessing,
			wantChecks: []code.Check{check(code.AIQueued, ""), upToDate}},
		{name: "a review asked for again after an approval", reviews: []code.Review{approved}, reviewer: task(code.ReviewRunning, ""),
			want: code.StatusProcessing, wantChecks: []code.Check{check(code.AIRunning, ""), upToDate}},
		{name: "the reviewer approves", reviews: []code.Review{approved}, reviewer: task(code.ReviewSucceeded, ""), want: code.StatusReady,
			wantChecks: []code.Check{check(code.AIApproved, ""), upToDate}},
		{name: "a person's approval isn't the reviewer's", reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			reviewer: task(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.AINotApproved, ""), upToDate}},
		{name: "the reviewer requests changes, once among the checks", reviews: []code.Review{changes, by(alice, "Alice", code.ReviewChangesRequested)},
			reviewer: task(code.ReviewSucceeded, ""), want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AIChangesRequested, ""), {Kind: code.CheckChangesRequested, Name: "Alice"}, upToDate}},
		{name: "the reviewer only comments", reviews: []code.Review{by(reviewer, "AI reviewer", code.ReviewNeutral)},
			reviewer: task(code.ReviewSucceeded, ""), want: code.StatusBlocked, wantChecks: []code.Check{check(code.AINotApproved, ""), upToDate}},
		{name: "its review task failed", reviewer: task(code.ReviewFailed, "The model's provider refused the credentials."),
			want: code.StatusBlocked, wantChecks: []code.Check{check(code.AIFailed, "The model's provider refused the credentials."), upToDate}},
		{name: "its review task was cancelled", reviewer: task(code.ReviewCancelled, "Cancelled"), want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AICancelled, "Cancelled"), upToDate}},
		{name: "no review task and no review", reviewer: code.AIReviewer{ID: reviewer}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AIUnreviewed, ""), upToDate}},
		{name: "a reviewer without a model", reviewer: code.AIReviewer{ID: reviewer, OffErr: code.ErrReviewerNoModel}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AINoModel, ""), upToDate}},
		{name: "a suspended reviewer", reviewer: code.AIReviewer{ID: reviewer, OffErr: code.ErrReviewerSuspended}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AISuspended, ""), upToDate}},
		{name: "settings that leave the branch out", reviewer: code.AIReviewer{ID: reviewer, OffErr: code.ErrReviewOff}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AIOff, ""), upToDate}},
		{name: "an organization without its reviewer", reviewer: code.AIReviewer{OffErr: code.ErrNoReviewer}, want: code.StatusBlocked,
			wantChecks: []code.Check{check(code.AIMissing, ""), upToDate}},
		{name: "an approval stands once the reviewer lost its model", reviews: []code.Review{approved},
			reviewer: code.AIReviewer{ID: reviewer, OffErr: code.ErrReviewerNoModel}, want: code.StatusReady,
			wantChecks: []code.Check{check(code.AIApproved, ""), upToDate}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkEvaluate(t, code.Standing{Requirements: ai, Facts: git.Facts{Ahead: 1}, Reviews: tt.reviews, Reviewer: tt.reviewer}, tt.want, tt.wantChecks)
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

func TestEvaluateReviewerApproval(t *testing.T) {
	alice, bob, reviewer := uuid.New(), uuid.New(), uuid.New()
	by := func(id uuid.UUID, name string, state code.ReviewState) code.Review {
		return code.Review{ID: uuid.New(), State: state, Reviewer: &code.Principal{ID: id, DisplayName: name}, ReviewerKind: kindOf(id, reviewer, bob)}
	}
	approved := by(reviewer, "AI reviewer", code.ReviewApproved)
	task := func(state code.ReviewTaskState) code.AIReviewer {
		return code.AIReviewer{ID: reviewer, Task: &code.AIReview{TaskNumber: 7, State: state}}
	}
	reviews := func(approvals int, ai bool) git.Requirements {
		return git.Requirements{Branch: "main", Reviews: &git.ReviewRequirements{Approvals: approvals, AI: ai}}
	}
	upToDate := code.Check{Kind: code.CheckUpToDate, Met: true}
	approvals := func(n, required int, state code.AIState) code.Check {
		return code.Check{Kind: code.CheckApprovals, Count: n, Required: required, AI: state, Met: n >= required}
	}
	tests := []struct {
		name         string
		requirements git.Requirements
		reviews      []code.Review
		reviewer     code.AIReviewer
		want         code.BranchStatus
		wantChecks   []code.Check
	}{
		{name: "the reviewer's approval is the one required", requirements: reviews(1, false), reviews: []code.Review{approved},
			reviewer: task(code.ReviewSucceeded), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, ""), upToDate}},
		{name: "a person's approval is the one required", requirements: reviews(1, false), reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			reviewer: task(code.ReviewSucceeded), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, ""), upToDate}},
		{name: "the reviewer's approval beside a person's", requirements: reviews(2, false),
			reviews: []code.Review{by(alice, "Alice", code.ReviewApproved), approved}, reviewer: task(code.ReviewSucceeded),
			want: code.StatusReady, wantChecks: []code.Check{approvals(2, 2, ""), upToDate}},
		{name: "the reviewer's approval counts once", requirements: reviews(2, false), reviews: []code.Review{approved, approved},
			reviewer: task(code.ReviewSucceeded), want: code.StatusBlocked, wantChecks: []code.Check{approvals(1, 2, ""), upToDate}},
		{name: "another agent's approval counts while the reviewer reviews", requirements: reviews(1, false),
			reviews:  []code.Review{by(bob, "Bot", code.ReviewApproved)},
			reviewer: task(code.ReviewRunning), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, ""), upToDate}},
		{name: "the reviewer still reviewing keeps the branch processing", requirements: reviews(1, false),
			reviewer: task(code.ReviewRunning), want: code.StatusProcessing, wantChecks: []code.Check{approvals(0, 1, code.AIRunning), upToDate}},
		{name: "a review task waiting for a member keeps the branch processing", requirements: reviews(1, false),
			reviewer: task(code.ReviewWaiting), want: code.StatusProcessing, wantChecks: []code.Check{approvals(0, 1, code.AIWaiting), upToDate}},
		{name: "a person's approval while the reviewer reviews", requirements: reviews(1, false), reviews: []code.Review{by(alice, "Alice", code.ReviewApproved)},
			reviewer: task(code.ReviewQueued), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, ""), upToDate}},
		{name: "a review asked for again after its approval", requirements: reviews(1, false), reviews: []code.Review{approved},
			reviewer: task(code.ReviewRunning), want: code.StatusReady, wantChecks: []code.Check{approvals(1, 1, ""), upToDate}},
		{name: "a failed review task leaves the count short", requirements: reviews(1, false),
			reviewer: code.AIReviewer{ID: reviewer, Task: &code.AIReview{TaskNumber: 7, State: code.ReviewFailed, Reason: "Timed out"}},
			want:     code.StatusBlocked, wantChecks: []code.Check{approvals(0, 1, ""), upToDate}},
		{name: "the reviewer's request for changes blocks as anyone's", requirements: reviews(1, false),
			reviews:  []code.Review{by(alice, "Alice", code.ReviewApproved), by(reviewer, "AI reviewer", code.ReviewChangesRequested)},
			reviewer: task(code.ReviewSucceeded), want: code.StatusBlocked,
			wantChecks: []code.Check{approvals(1, 1, ""), {Kind: code.CheckChangesRequested, Name: "AI reviewer"}, upToDate}},
		{name: "with ai required too, its approval meets both", requirements: reviews(1, true), reviews: []code.Review{approved},
			reviewer: task(code.ReviewSucceeded), want: code.StatusReady,
			wantChecks: []code.Check{approvals(1, 1, ""), {Kind: code.CheckAI, AI: code.AIApproved, Met: true}, upToDate}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkEvaluate(t, code.Standing{Requirements: tt.requirements, Facts: git.Facts{Ahead: 1}, Reviews: tt.reviews, Reviewer: tt.reviewer}, tt.want, tt.wantChecks)
		})
	}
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
			checkEvaluate(t, in, tt.want, []code.Check{{Kind: code.CheckApprovals, Count: tt.wantCount, Required: 1, Met: tt.wantCount == 1},
				{Kind: code.CheckUpToDate, Met: true}})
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
