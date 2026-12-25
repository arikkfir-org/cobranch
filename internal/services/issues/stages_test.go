package issues_test

import (
	"context"
	"testing"

	"cobranch.dev/internal/services/issues"
)

func TestStageOf(t *testing.T) {
	for _, tc := range []struct {
		name  string
		facts issues.BranchFacts
		want  issues.Stage
	}{
		{"a new branch", issues.BranchFacts{Head: "a"}, issues.StageActive},
		{"a reviewed branch", issues.BranchFacts{Head: "a", Reviewed: true}, issues.StageReviewed},
		{"a merged branch", issues.BranchFacts{Head: "a", MergedHead: "a"}, issues.StageMerged},
		{"a delivered branch", issues.BranchFacts{Head: "a", MergedHead: "a", Delivered: true}, issues.StageDelivered},
		{"a merged branch with new commits", issues.BranchFacts{Head: "b", MergedHead: "a", Delivered: true}, issues.StageActive},
		{"a merged branch whose new commits got a review", issues.BranchFacts{Head: "b", MergedHead: "a", Reviewed: true}, issues.StageReviewed},
		{"a branch archived unmerged", issues.BranchFacts{Head: "a", Archived: true, Reviewed: true}, issues.StageAbandoned},
		{"a merged branch archived", issues.BranchFacts{Head: "a", MergedHead: "a", Archived: true}, issues.StageMerged},
		{"a merged branch archived with new commits", issues.BranchFacts{Head: "b", MergedHead: "a", Archived: true}, issues.StageMerged},
		{"a delivered branch archived with new commits", issues.BranchFacts{Head: "b", MergedHead: "a", Archived: true, Delivered: true}, issues.StageDelivered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := issues.StageOf(tc.facts); got != tc.want {
				t.Errorf("StageOf(%+v) = %s, want %s", tc.facts, got, tc.want)
			}
		})
	}
}

// followBranch is a branch of a case of TestFollowBranches: its verb, and what its stage follows from.
type followBranch struct {
	verb  issues.Verb
	facts issues.BranchFacts
}

// The facts of a branch at each stage, which TestFollowBranches's cases name.
var (
	activeFacts    = issues.BranchFacts{Head: "a"}
	reviewedFacts  = issues.BranchFacts{Head: "a", Reviewed: true}
	mergedFacts    = issues.BranchFacts{Head: "a", MergedHead: "a"}
	deliveredFacts = issues.BranchFacts{Head: "a", MergedHead: "a", Delivered: true}
	abandonedFacts = issues.BranchFacts{Head: "a", Archived: true}
)

// followCases are the cases of TestFollowBranches: the issue's status, who set it, its branches, and the status it
// takes from them.
var followCases = []struct {
	name     string
	status   issues.Status
	origin   issues.StatusOrigin
	branches []followBranch
	want     issues.Status
}{
	{"one branch, pushed", issues.StatusTodo, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"one branch from Backlog", issues.StatusBacklog, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"one branch, reviewed", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, reviewedFacts}}, issues.StatusInReview},
	{"one branch, merged", issues.StatusInReview, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, mergedFacts}}, issues.StatusMerged},
	{"one branch, delivered", issues.StatusMerged, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, deliveredFacts}}, issues.StatusDelivered},
	{"one branch merged, one still Active", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, mergedFacts}, {issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"one branch merged, one Reviewed", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, mergedFacts}, {issues.VerbFixes, reviewedFacts}}, issues.StatusInReview},
	{"one branch Delivered, one Merged", issues.StatusInReview, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, deliveredFacts}, {issues.VerbFixes, mergedFacts}}, issues.StatusMerged},
	{"a fixes branch merged, one archived unmerged", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, mergedFacts}, {issues.VerbFixes, abandonedFacts}}, issues.StatusMerged},
	{"every branch archived unmerged", issues.StatusInReview, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, abandonedFacts}, {issues.VerbPartOf, abandonedFacts}}, issues.StatusCanceled},
	{"a branch of an issue its branches canceled is restored", issues.StatusCanceled, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"a restored branch that had a review", issues.StatusCanceled, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, reviewedFacts}}, issues.StatusInReview},
	{"a branch of an issue a person canceled is restored", issues.StatusCanceled, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, activeFacts}}, issues.StatusCanceled},
	{"a new branch of an issue a person canceled", issues.StatusCanceled, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, abandonedFacts}, {issues.VerbFixes, activeFacts}}, issues.StatusCanceled},
	{"only part-of branches, all merged", issues.StatusInReview, issues.StatusOriginBranches, []followBranch{{issues.VerbPartOf, mergedFacts}, {issues.VerbPartOf, deliveredFacts}}, issues.StatusInProgress},
	{"a fixes branch and a part-of branch, both merged", issues.StatusInReview, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, mergedFacts}, {issues.VerbPartOf, mergedFacts}}, issues.StatusMerged},
	{"a fixes branch and a part-of branch, both delivered", issues.StatusMerged, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, deliveredFacts}, {issues.VerbPartOf, deliveredFacts}}, issues.StatusDelivered},
	{"a merged branch gets new commits", issues.StatusDelivered, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, issues.BranchFacts{Head: "b", MergedHead: "a", Delivered: true}}},
		issues.StatusInProgress},
	{"a merged branch gets new commits and is then archived", issues.StatusInProgress, issues.StatusOriginBranches,
		[]followBranch{{issues.VerbFixes, issues.BranchFacts{Head: "b", MergedHead: "a", Archived: true, Delivered: true}}}, issues.StatusDelivered},
	{"a new branch names a Delivered issue", issues.StatusDelivered, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, deliveredFacts}, {issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"a new branch names an issue a person delivered", issues.StatusDelivered, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, activeFacts}}, issues.StatusInProgress},
	{"the last branch is unlinked", issues.StatusInReview, issues.StatusOriginBranches, nil, issues.StatusInReview},
	{"a stale branch archived by the repository's policy", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, abandonedFacts}}, issues.StatusCanceled},
	{"a stale branch archived beside a live one", issues.StatusInProgress, issues.StatusOriginBranches, []followBranch{{issues.VerbFixes, abandonedFacts}, {issues.VerbFixes, reviewedFacts}}, issues.StatusInReview},
	{"a duplicate stays", issues.StatusDuplicate, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, mergedFacts}}, issues.StatusDuplicate},
	{"a status set by hand gives way", issues.StatusTodo, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, mergedFacts}}, issues.StatusMerged},
	{"Blocked gives way to a branch that got a review", issues.StatusBlocked, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, reviewedFacts}}, issues.StatusInReview},
	{"Blocked with no branch stays", issues.StatusBlocked, issues.StatusOriginHand, nil, issues.StatusBlocked},
	{"a person's Delivered gives way to a merged branch", issues.StatusDelivered, issues.StatusOriginHand, []followBranch{{issues.VerbFixes, mergedFacts}}, issues.StatusMerged},
}

// TestFollowBranches holds each case of the design's case table
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "How an issue
// follows its branches"), each branch given by what its stage follows from.
func TestFollowBranches(t *testing.T) {
	for _, tc := range followCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			branches := make([]issues.FollowedBranch, 0, len(tc.branches))
			for _, b := range tc.branches {
				branches = append(branches, issues.FollowedBranch{Verb: b.verb, Stage: issues.StageOf(b.facts)})
			}
			if got := issues.Follow(tc.status, tc.origin, branches); got != tc.want {
				t.Errorf("Follow(%s, %s, %+v) = %s, want %s", tc.status, tc.origin, branches, got, tc.want)
			}
		})
	}
}

// TestUpdateSetsStatusByHand checks that a change of the status says a person set it, even when the status is the one
// the branches set, and that a change of anything else leaves who set it as it was.
func TestUpdateSetsStatusByHand(t *testing.T) {
	inProgress, todo, title := issues.StatusInProgress, issues.StatusTodo, "Log in with a passkey"
	for _, tt := range []struct {
		name       string
		patch      issues.Patch
		wantStatus issues.Status
		wantOrigin issues.StatusOrigin
		wantEvents int
	}{
		{name: "another status", patch: issues.Patch{Status: &todo}, wantStatus: todo, wantOrigin: issues.StatusOriginHand, wantEvents: 4},
		{name: "the status the branches set", patch: issues.Patch{Status: &inProgress}, wantStatus: inProgress, wantOrigin: issues.StatusOriginHand, wantEvents: 3},
		{name: "the title", patch: issues.Patch{Title: &title}, wantStatus: inProgress, wantOrigin: issues.StatusOriginBranches, wantEvents: 4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			issue := f.create(t, f.olivia, issues.Input{Title: "Log in"})
			f.store.AddBranch(f.website.ID, "login")
			if _, err := f.service.Link(context.Background(), f.max, f.acme.ID, f.website.ID, "login", issue.Number, ""); err != nil {
				t.Fatal(err)
			}
			got, err := f.service.Update(context.Background(), f.max, f.acme.ID, issue.Number, tt.patch)
			if err != nil || got.Status != tt.wantStatus || got.StatusOrigin != tt.wantOrigin {
				t.Fatalf("Update() = %s set by %s, %v; want %s set by %s", got.Status, got.StatusOrigin, err, tt.wantStatus, tt.wantOrigin)
			}
			if events := f.store.Events[issue.ID]; len(events) != tt.wantEvents {
				t.Errorf("events = %v, want %d", kinds(events), tt.wantEvents)
			}
		})
	}
}
