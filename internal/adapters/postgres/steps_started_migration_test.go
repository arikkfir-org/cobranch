package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestStepsStartedMigration checks that migration 00168 gives each run that kept its steps the time its earliest step
// started. A run that kept no steps, or none that started, keeps none.
func TestStepsStartedMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00168")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org, repo, job, owner, push := insertOrganizationWithAgents(ctx, t, pool, nil), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", owner)
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	exec(ctx, t, pool, "INSERT INTO pushes (id, org_id, repo_id, pusher_id, transport, ref_updates, received_at) VALUES ($1, $2, $3, $4, 'api', '[]', now())", push, org, repo, owner)
	exec(ctx, t, pool, "INSERT INTO commits (repo_id, sha, org_id, tree, parents, message, author_name, author_email, authored_at, author_zone, committer_name, "+
		"committer_email, committed_at, committer_zone, first_push_id) VALUES ($1, $2, $3, $2, '{}', 'Add', 'Olivia', 'olivia@example.com', now(), 0, 'Olivia', "+
		"'olivia@example.com', now(), 0, $4)", repo, shaA, org, push)
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name, created_at, org_id) VALUES ($1, 'job', 'build', now(), $2)", job, org)
	exec(ctx, t, pool, "INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'build')", job, org, repo)
	start := time.Date(2026, 12, 25, 12, 4, 5, 0, time.UTC)
	runs := map[string]uuid.UUID{}
	for i, name := range []string{"steps", "waiting steps", "no steps"} {
		runs[name] = uuid.New()
		exec(ctx, t, pool, `INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state, started_at, ended_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'refs/heads/main', '{}', '{}', 'succeeded', $7, $8)`,
			runs[name], org, repo, i+1, job, shaA, start.Add(-time.Minute), start.Add(time.Minute))
	}
	step := "INSERT INTO job_run_steps (run_id, position, name, state, exit_code, reason, started_at) VALUES ($1, $2, $3, $4, 0, '', $5)"
	exec(ctx, t, pool, step, runs["steps"], 0, "cobranch-checkout", "succeeded", start.Add(10*time.Second))
	exec(ctx, t, pool, step, runs["steps"], 1, "postgres", "succeeded", start)
	exec(ctx, t, pool, step, runs["steps"], 2, "main", "waiting", nil)
	exec(ctx, t, pool, step, runs["waiting steps"], 0, "main", "waiting", nil)
	if err := newSchema(t, pool, migrations.FS).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]*time.Time{"steps": &start, "waiting steps": nil, "no steps": nil} {
		var got *time.Time
		if err := pool.QueryRow(ctx, "SELECT steps_started_at FROM job_runs WHERE id = $1", runs[name]).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == nil) || (got != nil && !got.Equal(*want)) {
			t.Errorf("run with %s: steps started at %v, want %v", name, got, want)
		}
	}
}
