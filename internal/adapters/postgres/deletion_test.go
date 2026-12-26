package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// archivedSpike has Olivia push spike, which alone brings commit f, and delete it, which archives it; then Max asks
// Scout in its conversation, Scout spends on the task, Max marks a file of it Viewed and links it to an issue, and
// Olivia approves f. It answers spike, f and the task, which works on until it ends.
func (f *agentFixture) archivedSpike(t *testing.T) (chats.Subject, string, agents.Task) {
	t.Helper()
	ctx := context.Background()
	repo, shaF := f.website.ID, strings.Repeat("f", 40)
	for _, p := range []git.Push{
		pushOf(repo, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/spike", Old: git.ZeroSHA, New: shaF}}, commit(shaF, person("Ada", "ada@example.com"), shaA)),
		pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/spike", Old: shaF, New: git.ZeroSHA}}),
	} {
		if err := f.g.Record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	f.process(t)
	spike, err := f.s.Subject(ctx, repo, "spike")
	if err != nil || !spike.Archived {
		t.Fatalf("Subject(spike) = %+v, %v; want the archived branch", spike, err)
	}
	task := f.chatTask(false)
	task.RepoID, task.BranchID, task.Branch, task.SHA = repo, spike.BranchID, spike.Branch, shaF
	if _, task.Number, err = f.ask(ctx, spike, uuid.Nil, task, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.RecordSpend(ctx, task.ID, agents.Usage{ID: uuid.New(), Model: "test-model", InputTokens: 1000}); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, "INSERT INTO viewed_files (org_id, principal_id, branch_id, path, object_sha, viewed_at) VALUES ($1, $2, $3, 'README.md', '', $4)",
		f.acme.ID, f.max, spike.BranchID, now)
	exec(ctx, t, f.pool, "WITH i AS (INSERT INTO issues (id, org_id, repo_id, number, title) VALUES (gen_random_uuid(), $2, $3, 900, 'Spike') RETURNING id) "+
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) SELECT $1, $2, id, 'hand', 'ACME' FROM i", spike.BranchID, f.acme.ID, repo)
	if _, err := f.c.SubmitReview(ctx, f.olivia, repo, shaF, code.ReviewInput{State: code.ReviewApproved}); err != nil {
		t.Fatal(err)
	}
	return spike, shaF, task
}

// TestCodeStoreDeleteArchivedBranch refuses to delete spike at a head it isn't at, while Scout's task works on it, and
// by a live branch's ID or another repository's; once the task ends, Max deletes it. Its row goes, and with it its
// conversation, its issue link and its Viewed marks; Scout's task and its spend stay, naming no branch, and so do f
// and its review, f naming no branch either. The organization's activity names the branch Max deleted and its head.
func TestCodeStoreDeleteArchivedBranch(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	spike, shaF, task := f.archivedSpike(t)
	refusals := []struct {
		name     string
		repoID   uuid.UUID
		branchID uuid.UUID
		head     string
		want     error
	}{
		{name: "at a head it isn't at", repoID: repo, branchID: spike.BranchID, head: shaA, want: code.ErrBranchMoved},
		{name: "while a task works on it", repoID: repo, branchID: spike.BranchID, head: shaF,
			want: &code.TasksAtWorkError{Branch: "spike", Tasks: []code.TaskAtWork{{Number: task.Number}}}},
		{name: "a live branch's ID", repoID: repo, branchID: f.feature.BranchID, want: repos.ErrNotFound},
		{name: "another repository's", repoID: f.secret.ID, branchID: spike.BranchID, want: repos.ErrNotFound},
	}
	for _, tt := range refusals {
		err := f.c.DeleteArchivedBranch(ctx, f.max, tt.repoID, tt.branchID, tt.head)
		var atWork, wantAtWork *code.TasksAtWorkError
		if errors.As(tt.want, &wantAtWork) {
			if !errors.As(err, &atWork) || atWork.Branch != wantAtWork.Branch || !slices.Equal(taskNumbers(atWork.Tasks), taskNumbers(wantAtWork.Tasks)) {
				t.Errorf("DeleteArchivedBranch(%s) = %v, want %v", tt.name, err, tt.want)
			}
		} else if !errors.Is(err, tt.want) {
			t.Errorf("DeleteArchivedBranch(%s) = %v, want %v", tt.name, err, tt.want)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM branches WHERE id = $1", spike.BranchID); n != 1 {
		t.Fatalf("after the refusals, %d branches spike, want 1", n)
	}

	if _, err := f.a.Cancel(ctx, f.max, f.acme.ID, task.Number, agents.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if err := f.c.DeleteArchivedBranch(ctx, f.max, repo, spike.BranchID, shaF); err != nil {
		t.Fatalf("DeleteArchivedBranch() = %v", err)
	}
	f.checkDeleted(t, spike, task)
	c, _, err := f.c.Commit(ctx, repo, shaF)
	if err != nil || c.Branch != nil || len(c.Reviews) != 1 {
		t.Errorf("Commit(f) = branch %+v, %d reviews, %v; want no branch and Olivia's review", c.Branch, len(c.Reviews), err)
	}
	if _, err := f.c.ArchivedBranch(ctx, repo, spike.BranchID); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("ArchivedBranch(spike) = %v, want %v", err, repos.ErrNotFound)
	}
	if err := f.c.DeleteArchivedBranch(ctx, f.max, repo, spike.BranchID, ""); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("DeleteArchivedBranch(again) = %v, want %v", err, repos.ErrNotFound)
	}
	activity, err := f.c.Activity(ctx, f.acme.ID, []uuid.UUID{repo}, code.ActivityCursor{}, 1)
	if err != nil || len(activity) != 1 || activity[0].Kind != code.ActivityBranchDeleted || activity[0].Branch != "spike" || activity[0].SHA != shaF ||
		activity[0].Actor.ID != f.max || activity[0].RepoID != repo {
		t.Errorf("Activity() = %+v, %v; want Max's deletion of spike at f first", activity, err)
	}
}

// checkDeleted checks what went with spike and what stayed: the task and its spend, naming no branch, and its row in
// the audit log.
func (f *agentFixture) checkDeleted(t *testing.T, spike chats.Subject, task agents.Task) {
	t.Helper()
	for what, query := range map[string]string{
		"branches":        "SELECT count(*) FROM branches WHERE id = $1",
		"threads":         "SELECT count(*) FROM chat_threads WHERE branch_id = $1",
		"issue links":     "SELECT count(*) FROM branch_issues WHERE branch_id = $1",
		"Viewed marks":    "SELECT count(*) FROM viewed_files WHERE branch_id = $1",
		"tasks naming it": "SELECT count(*) FROM agent_tasks WHERE branch_id = $1",
	} {
		if n := count(t, f.pool, query, spike.BranchID); n != 0 {
			t.Errorf("after the deletion, %d %s of spike, want none", n, what)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM agent_tasks WHERE id = $1 AND branch_id IS NULL AND repo_id = $2", task.ID, f.website.ID); n != 1 {
		t.Errorf("after the deletion, %d of Scout's task in website naming no branch, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM task_spend WHERE task_id = $1", task.ID); n != 1 {
		t.Errorf("after the deletion, %d calls of Scout's task, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'branch.deleted' AND actor_id = $1 AND subject_id = $2 AND details ->> 'branch' = 'spike'",
		f.max, f.website.ID); n != 1 {
		t.Errorf("after the deletion, %d events of Max's deleting spike, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'branches' AND action = 'delete' AND principal_id = $1 AND before ->> 'id' = $2::text "+
		"AND before ->> 'name' = 'spike' AND before ->> 'archived_at' IS NOT NULL", f.max, spike.BranchID); n != 1 {
		t.Errorf("after the deletion, the audit log keeps %d rows of spike as Max deleted it, want 1", n)
	}
}

// taskNumbers is the numbers of tasks, in order.
func taskNumbers(tasks []code.TaskAtWork) []int64 {
	numbers := make([]int64, len(tasks))
	for i, t := range tasks {
		numbers[i] = t.Number
	}
	return numbers
}
