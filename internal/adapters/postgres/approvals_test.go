package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// TestApprovalsWaitForReviews checks that approvals that fall short wait for any open review task of the head, whose
// approval would count, and that once they are met nothing waits for it.
func TestApprovalsWaitForReviews(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	s := newReviewing(t, f, "Critic", false, git.ReviewRequirements{Approvals: 1})
	shaD, failure := strings.Repeat("d", 40), "The model's provider refused the credentials."
	approve := func(sha string) func() {
		return func() {
			if _, err := f.c.SubmitReview(context.Background(), f.max, f.website.ID, sha, code.ReviewInput{State: code.ReviewApproved}); err != nil {
				t.Fatal(err)
			}
		}
	}
	steps := []struct {
		name string
		do   []func()
		want string
	}{
		{name: "a review of the push keeps it Processing", do: []func(){s.push(git.ZeroSHA, shaC, 1)}, want: "processing 0/1 queued"},
		{name: "its task starts running", do: []func(){s.run}, want: "processing 0/1 running"},
		{name: "the reviewer's approval is the one required", do: []func(){s.review(shaC, code.ReviewApproved)}, want: "ready 1/1"},
		{name: "its task succeeds", do: []func(){s.end(agents.StateChange{State: agents.TaskSucceeded, Summary: "Approved"})}, want: "ready 1/1"},
		{name: "the reviewer requests changes, which only takes its approval away", do: []func(){s.review(shaC, code.ReviewChangesRequested)}, want: "blocked 0/1"},
		{name: "a newer push queues its review", do: []func(){s.push(shaC, shaD, 2)}, want: "processing 0/1 queued"},
		{name: "its review fails", do: []func(){s.run, s.end(agents.StateChange{State: agents.TaskFailed, Reason: failure})}, want: "blocked 0/1"},
		{name: "a person's approval is the one required", do: []func(){approve(shaD)}, want: "ready 1/1"},
		{name: "a review that can't change the outcome holds nothing", do: []func(){s.request}, want: "ready 1/1"},
	}
	for _, step := range steps {
		for _, do := range step.do {
			do()
		}
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

func TestApprovalKinds(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Approvals: 1})
	job, key, agent := uuid.New(), uuid.New(), uuid.New()
	for id, kind := range map[uuid.UUID]string{job: "job", key: "api_key", agent: "agent"} {
		exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, $2, $2, $3)", id, kind, f.acme.ID)
	}
	approve := func(by uuid.UUID, sha string) func() {
		return func() {
			if _, err := f.c.SubmitReview(ctx, by, f.website.ID, sha, code.ReviewInput{State: code.ReviewApproved}); err != nil {
				t.Fatal(err)
			}
		}
	}
	shaD := strings.Repeat("d", 40)
	steps := []struct {
		name string
		do   func()
		want string
	}{
		{name: "nobody approved", do: s.push(git.ZeroSHA, shaC, 1), want: "blocked 0/1"},
		{name: "a job's approval doesn't count", do: approve(job, shaC), want: "blocked 0/1"},
		{name: "an API key's approval counts", do: approve(key, shaC), want: "ready 1/1"},
		{name: "a newer push starts the count again", do: s.push(shaC, shaD, 2), want: "blocked 0/1"},
		{name: "an agent's approval counts", do: approve(agent, shaD), want: "ready 1/1"},
	}
	for _, step := range steps {
		step.do()
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}
