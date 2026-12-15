package code_test

import (
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

func TestViolations(t *testing.T) {
	head := "9f3c2e1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	feature := git.Head{Branch: "feature/login", SHA: head}
	at := func(status code.BranchStatus, checks ...code.Check) map[string]code.Incoming {
		return map[string]code.Incoming{"feature/login": {Head: head, Base: "main", Status: status, Checks: checks}}
	}
	tests := []struct {
		name    string
		linear  bool
		brought *git.Brought
		live    map[string]code.Incoming
		want    []string
	}{
		{name: "a deletion", want: []string{"main requires repo.bypass to delete it"}},
		{name: "a Ready branch", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(code.StatusReady)},
		{name: "nothing brought", brought: &git.Brought{}},
		{name: "commits no branch holds", brought: &git.Brought{Orphans: 3},
			want: []string{"main requires its commits to come from Ready branches: 3 commits come from none"}},
		{name: "one commit no branch holds", brought: &git.Brought{Orphans: 1},
			want: []string{"main requires its commits to come from Ready branches: 1 commit comes from none"}},
		{name: "a failed annotation", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckAnnotation, Name: "ci/build", Status: code.AnnotationSuccessful, Met: true},
				code.Check{Kind: code.CheckAnnotation, Name: "ci/test", Status: code.AnnotationFailed}),
			want: []string{"main requires feature/login to be Ready: ci/test failed on 9f3c2e1"}},
		{name: "a missing annotation", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckAnnotation, Name: "ci/build"}),
			want: []string{"main requires feature/login to be Ready: ci/build isn't on 9f3c2e1"}},
		{name: "merge commits", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckLinearHistory, Count: 2}),
			want: []string{"main requires feature/login to be Ready: 2 merge commits among its commits"}},
		{name: "behind its base", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckUpToDate, Count: 1}),
			want: []string{"main requires feature/login to be Ready: it is 1 commit behind main"}},
		{name: "Processing", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(code.StatusProcessing),
			want: []string{"main requires feature/login to be Ready: it is Processing"}},
		{name: "never worked out", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(""),
			want: []string{"main requires feature/login to be Ready: it is Processing"}},
		{name: "moved by the same push", brought: &git.Brought{Heads: []git.Head{{Branch: "feature/login", SHA: "b"}}}, live: at(code.StatusReady),
			want: []string{"main requires feature/login to be Ready: it moves in this push"}},
		{name: "created by the same push", brought: &git.Brought{Heads: []git.Head{feature}},
			want: []string{"main requires feature/login to be Ready: it moves in this push"}},
		{name: "a merge commit with changes of its own", brought: &git.Brought{Merges: 1, Unclean: []string{head}},
			want: []string{"main requires merge commits to merge cleanly: 9f3c2e1 holds changes of its own; make them in a Ready branch"}},
		{name: "several", brought: &git.Brought{Merges: 3, Unclean: []string{head, "b", "c"}},
			want: []string{"main requires merge commits to merge cleanly: 9f3c2e1 and 2 more hold changes of their own; make them in a Ready branch"}},
		{name: "a merge commit where linear history is required", linear: true, brought: &git.Brought{Merges: 1},
			want: []string{"main requires linear history: the push adds 1 merge commit"}},
		{name: "merge commits where it isn't", brought: &git.Brought{Merges: 2}},
		{name: "each break, commits first", brought: &git.Brought{Orphans: 2, Heads: []git.Head{feature}}, live: at(code.StatusProcessing),
			want: []string{"main requires its commits to come from Ready branches: 2 commits come from none",
				"main requires feature/login to be Ready: it is Processing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code.Violations("main", tt.linear, tt.brought, tt.live); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Violations() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestViolationsOfReviews(t *testing.T) {
	head := "9f3c2e1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	feature := git.Head{Branch: "feature/login", SHA: head}
	at := func(status code.BranchStatus, checks ...code.Check) map[string]code.Incoming {
		return map[string]code.Incoming{"feature/login": {Head: head, Base: "main", Status: status, Checks: checks}}
	}
	reviewer := func(state code.ReviewerState, reason string) code.Check {
		return code.Check{Kind: code.CheckReviewer, Name: "Security", Reviewer: state, Reason: reason}
	}
	tests := []struct {
		name    string
		brought *git.Brought
		live    map[string]code.Incoming
		want    []string
	}{
		{name: "approvals missing", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckApprovals, Count: 1, Required: 2}),
			want: []string{"main requires feature/login to be Ready: 1 approval of 2 on 9f3c2e1"}},
		{name: "changes requested", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, code.Check{Kind: code.CheckApprovals, Count: 2, Required: 2, Met: true}, reviewer(code.ReviewerChangesRequested, "")),
			want: []string{"main requires feature/login to be Ready: Security requested changes on 9f3c2e1"}},
		{name: "not approved", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(code.StatusBlocked, reviewer(code.ReviewerNotApproved, "")),
			want: []string{"main requires feature/login to be Ready: Security didn't approve 9f3c2e1"}},
		{name: "unreviewed", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(code.StatusBlocked, reviewer(code.ReviewerUnreviewed, "")),
			want: []string{"main requires feature/login to be Ready: Security hasn't reviewed 9f3c2e1"}},
		{name: "its review failed", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, reviewer(code.ReviewerFailed, "The model's provider refused the credentials.")),
			want: []string{"main requires feature/login to be Ready: Security's review of 9f3c2e1 failed: The model's provider refused the credentials."}},
		{name: "its review was cancelled", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, reviewer(code.ReviewerCancelled, "A newer push to the branch superseded it.")),
			want: []string{"main requires feature/login to be Ready: Security's review of 9f3c2e1 was cancelled: A newer push to the branch superseded it."}},
		{name: "none of its reviewers takes the head", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, reviewer(code.ReviewerNotReviewing, "")),
			want: []string{"main requires feature/login to be Ready: none of Security's reviewers takes 9f3c2e1"}},
		{name: "no one has the username", brought: &git.Brought{Heads: []git.Head{feature}}, live: at(code.StatusBlocked, reviewer(code.ReviewerMissing, "")),
			want: []string{"main requires feature/login to be Ready: no one has the username Security"}},
		{name: "the reviewer can't approve the head", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusBlocked, reviewer(code.ReviewerCannotApprove, code.BarredAuthor)),
			want: []string{"main requires feature/login to be Ready: Security can't approve 9f3c2e1: wrote or pushed this head"}},
		{name: "its review running", brought: &git.Brought{Heads: []git.Head{feature}},
			live: at(code.StatusProcessing, reviewer(code.ReviewerRunning, "")),
			want: []string{"main requires feature/login to be Ready: it is Processing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := code.Violations("main", false, tt.brought, tt.live); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Violations() = %q, want %q", got, tt.want)
			}
		})
	}
}
