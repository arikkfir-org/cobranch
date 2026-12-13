package harness_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cobranch.dev/internal/services/harness"
)

// describeCall is a task on branch tidy that calls describe_branch once with args, then finishes.
func describeCall(name, args string, check func(t *testing.T, c *cobranch, m *model)) chatCase {
	repo, threads := website()
	return chatCase{name: name, branch: "tidy", repo: repo, threads: threads, turns: []harness.Turn{calling(call("a", "describe_branch", args)), done}, check: check}
}

// described checks that tidy's description is want.
func described(want string) func(t *testing.T, c *cobranch, m *model) {
	return func(t *testing.T, c *cobranch, _ *model) {
		t.Helper()
		if got := c.repo.branches[1].Description; got != want {
			t.Errorf("tidy's description is %q, want %q", got, want)
		}
	}
}

// offered checks whether the model is offered describe_branch.
func offered(want bool) func(t *testing.T, c *cobranch, m *model) {
	return func(t *testing.T, _ *cobranch, m *model) {
		t.Helper()
		if names := toolNames(m.requests[0]); slices.Contains(names, "describe_branch") != want {
			t.Errorf("the model is offered %v, want describe_branch offered: %v", names, want)
		}
	}
}

// describeCases are TestChat's cases of describe_branch, and of the branches tool's read of a description.
func describeCases() []chatCase {
	refused := describeCall("a description the API refuses", `{"description":"Sweeps the hall."}`,
		resultAtChat(2, "describe_branch failed: describing branch tidy: the API answered 403", true))
	refused.repo.err = errors.New("the API answered 403, forbidden")
	read := branchesCall("a live branch's description", `{"action":"read","name":"tidy"}`,
		answered(false, "Never merged into main.\nDescription, in Markdown:\nSweeps the hall.\n\nIt keeps the corridor clear.\n"))
	read.repo.branches[1].Description = "Sweeps the hall.\n\nIt keeps the corridor clear."
	cleared := describeCall("an empty description, which clears it", `{"description":""}`,
		both(resultAtChat(2, "Branch tidy has no description now.", false), described("")))
	cleared.repo.branches[1].Description = "Sweeps the hall."
	return []chatCase{
		{name: "a task on a branch is offered describe_branch", branch: "tidy", turns: []harness.Turn{done}, check: offered(true)},
		{name: "a task on no branch is offered no describe_branch", turns: []harness.Turn{done}, check: offered(false)},
		{name: "a task on an archived branch is offered no describe_branch", branch: "tidy", archived: true, turns: []harness.Turn{done}, check: offered(false)},
		{name: "a review is offered no describe_branch", branch: "tidy", kind: &kind{kit: harness.Kit{Quiet: true}}, turns: []harness.Turn{done}, check: offered(false)},
		describeCall("a description", `{"description":"Sweeps the hall."}`,
			both(resultAtChat(2, "Branch tidy's description is now yours: its page shows it.", false), described("Sweeps the hall."))),
		cleared,
		describeCall("no description", `{}`, both(resultAtChat(2, "describe_branch failed: description is missing", true), described(""))),
		refused,
		read,
	}
}

func (c *cobranch) DescribeBranch(_ context.Context, org, repo, name, markdown string) error {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(r.branches, func(b harness.Branch) bool { return !b.Archived && b.Name == name })
	if i < 0 {
		return harness.ErrNotFound
	}
	r.branches[i].Description = markdown
	return nil
}
