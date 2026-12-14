package postgres

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// archivedWork is a feature branch of website with work on it, as archiving finds it: runs of job build at its head,
// running, queued and ended, and one on main; Builder's tasks on it, running, queued and private to Olivia, and ended;
// and Critic's review of its head, queued, as task 5.
type archivedWork struct {
	*jobsFixture
	builder, job, critic uuid.UUID
}

func newArchivedWork(t *testing.T) *archivedWork {
	t.Helper()
	ctx := context.Background()
	f := &archivedWork{jobsFixture: newJobsFixture(t), builder: v7(), job: v7(), critic: v7()}
	ada := person("Ada Author", "ada@example.com")
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}}, commit(shaA, ada), commit(shaB, ada, shaA)))
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Builder', $2)", f.builder, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO agents (principal_id, org_id, name) VALUES ($1, $2, 'Builder')", f.builder, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Critic', $2)", f.critic, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO agents (principal_id, org_id, name) VALUES ($1, $2, 'Critic')", f.critic, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'job', 'build', $2)", f.job, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'build')", f.job, f.acme.ID, f.website.ID)
	for number, run := range []struct{ ref, state string }{{"feature", "running"}, {"feature", "queued"}, {"feature", "succeeded"}, {"main", "running"}} {
		f.run(t, number+1, run.ref, run.state)
	}
	for number, task := range []struct {
		state   string
		private bool
	}{{"running", false}, {"queued", true}, {"succeeded", false}} {
		f.task(t, number+1, task.state, task.private)
	}
	exec(ctx, t, f.pool, `INSERT INTO agent_tasks (id, org_id, number, agent_id, title, state, repo_id, branch_id, kind, sha, assigned_by)
		SELECT $1, b.org_id, 5, $3, 'Review it', 'queued', b.repo_id, b.id, 'review', b.head, $3
		FROM branches b WHERE b.repo_id = $2 AND b.name = 'feature'`, v7(), f.website.ID, f.critic)
	return f
}

// run queues run number of build on website's ref at its head, in state.
func (f *archivedWork) run(t *testing.T, number int, ref, state string) {
	t.Helper()
	sha := map[string]string{"feature": shaB, "main": shaA}[ref]
	exec(context.Background(), t, f.pool, `INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state, started_at,
		ended_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, '{}', '{}', $8, CASE WHEN $8 <> 'queued' THEN now() END, CASE WHEN $8 = 'succeeded' THEN now() END)`, v7(), f.acme.ID, f.website.ID, number, f.job, sha, "refs/heads/"+ref, state)
}

// task assigns Builder task number on website's feature branch, live or archived, in state, private to Olivia if
// private.
func (f *archivedWork) task(t *testing.T, number int, state string, private bool) {
	t.Helper()
	exec(context.Background(), t, f.pool, `INSERT INTO agent_tasks (id, org_id, number, agent_id, title, state, ended_at, repo_id, branch_id, private,
		assigned_by)
		SELECT $1, org_id, $2, $3, 'Build it', $4, CASE WHEN $4 = 'succeeded' THEN now() END, repo_id, id, $5, $6 FROM branches
		WHERE repo_id = $7 AND name = 'feature'
		ORDER BY archived_at DESC NULLS FIRST LIMIT 1`, v7(), number, f.builder, state, private, f.olivia, f.website.ID)
}

// tasks lists website's tasks by number, as "#n state: reason by canceller", archiver's cancellations as "by the
// archiver".
func (f *archivedWork) tasks(t *testing.T, archiver uuid.UUID) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT '#' || t.number || ' ' || t.state || coalesce(': ' || nullif(t.reason, ''), '')
		|| CASE WHEN t.cancelled_by = $2 THEN ' by the archiver' ELSE coalesce(' by ' || p.display_name, '') END
		FROM agent_tasks t LEFT JOIN principals p ON p.id = t.cancelled_by WHERE t.repo_id = $1 ORDER BY t.number`, f.website.ID, archiver)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestGitStoreEndsArchivedWork checks that the push worker ends the work on a branch a push archived: the runs on its
// ref that hadn't ended, its job's annotation and its tasks, a review task included, each for whoever archived it,
// but their own; and that it keeps the work that came after the archiving, a namesake's run and a task asked in the
// archived branch's chat.
func TestGitStoreEndsArchivedWork(t *testing.T) {
	t.Parallel()
	const archived = "cancelled: The branch was archived."
	for _, tc := range []struct {
		name string
		// pusher is who archives: a person or the agent Builder.
		pusher    func(f *archivedWork) uuid.UUID
		wantTasks []string
	}{
		{name: "a person", pusher: func(f *archivedWork) uuid.UUID { return f.olivia },
			wantTasks: []string{"#1 " + archived + " by the archiver", "#2 " + archived + " by the archiver", "#3 succeeded", "#4 queued",
				"#5 " + archived + " by the archiver"}},
		{name: "the agent at work", pusher: func(f *archivedWork) uuid.UUID { return f.builder },
			wantTasks: []string{"#1 running", "#2 queued", "#3 succeeded", "#4 queued", "#5 " + archived + " by the archiver"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newArchivedWork(t)
			ctx := context.Background()
			archive := pushOf(f.website.ID, tc.pusher(f), "", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: git.ZeroSHA}})
			archive.Transport = git.TransportAPI
			if err := f.g.Record(ctx, archive); err != nil {
				t.Fatal(err)
			}
			f.run(t, 5, "feature", "queued")
			f.task(t, 4, "queued", false)
			f.process(t)
			f.checkEnded(t, archive.PusherID, tc.wantTasks)
		})
	}
}

// checkEnded checks the work on feature once archiver archived it: its runs, build's annotation at its head, and its
// tasks, the events of what was cancelled naming archiver.
func (f *archivedWork) checkEnded(t *testing.T, archiver uuid.UUID, wantTasks []string) {
	t.Helper()
	const archived = "cancelled: The branch was archived."
	wantRuns := []string{"#1 build feature@b " + archived, "#2 build feature@b " + archived, "#3 build feature@b succeeded",
		"#4 build main@a running", "#5 build feature@b queued"}
	if got := f.runs(t, f.website.ID); !reflect.DeepEqual(got, wantRuns) {
		t.Errorf("runs = %q, want %q", got, wantRuns)
	}
	if got, want := f.note(t, f.website.ID, shaB, "build"), "failed: The branch was archived. by build"; got != want {
		t.Errorf("build's annotation = %q, want %q", got, want)
	}
	if got := f.tasks(t, archiver); !reflect.DeepEqual(got, wantTasks) {
		t.Errorf("tasks = %q, want %q", got, wantTasks)
	}
	cancelled := 0
	for _, task := range wantTasks {
		if strings.Contains(task, archived) {
			cancelled++
		}
	}
	for kind, want := range map[string]int{"run.cancelled": 2, "task.cancelled": cancelled} {
		if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = $1 AND actor_id = $2", kind, archiver); n != want {
			t.Errorf("%d %s events by the archiver, want %d", n, kind, want)
		}
	}
}

// TestCodeStoreTasksAtWork checks the tasks a person's archive of a live branch names: those at work, a review task
// included, but the archiving agent's own, with whether each is private and who assigned it.
func TestCodeStoreTasksAtWork(t *testing.T) {
	t.Parallel()
	f := newArchivedWork(t)
	ctx := context.Background()
	var branchID uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature' AND archived_at IS NULL",
		f.website.ID).Scan(&branchID); err != nil {
		t.Fatal(err)
	}
	review := code.TaskAtWork{Number: 5, Title: "Review it", Agent: "Critic", State: "queued", AssignedBy: &f.critic}
	for _, tc := range []struct {
		name  string
		agent uuid.UUID
		want  []code.TaskAtWork
	}{
		{name: "for a person", agent: f.olivia, want: []code.TaskAtWork{
			{Number: 1, Title: "Build it", Agent: "Builder", State: "running", AssignedBy: &f.olivia},
			{Number: 2, Title: "Build it", Agent: "Builder", State: "queued", Private: true, AssignedBy: &f.olivia}, review}},
		{name: "for the agent at work", agent: f.builder, want: []code.TaskAtWork{review}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.c.TasksAtWork(ctx, branchID, tc.agent)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("TasksAtWork() = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
}
