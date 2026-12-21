package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestMergeQueueAlwaysMigration checks that migration 00143 stops main from requiring linear history, which the merge
// queue's merge commits would break, leaves it on a branch besides main, and has an auto-merge turned on for a
// fast-forward merge by a merge commit, as the queue does. A branch Blocked only for being behind main, or for a merge
// commit under main's linear history, loses those checks and turns Ready; one whose required annotation is missing
// stays Blocked.
func TestMergeQueueAlwaysMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00143")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	repo, branch := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	var owner uuid.UUID
	if err := pool.QueryRow(ctx, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia') RETURNING id", uuid.Must(uuid.NewV7())).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	exec(ctx, t, pool, "INSERT INTO merge_requirements (repo_id, branch, org_id, annotations, linear_history) VALUES ($1, 'main', $2, '{}', true), ($1, 'release', $2, '{}', true)", repo, org)
	exec(ctx, t, pool, "INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at) VALUES ($1, $2, $3, 'feature', $4, now(), now())", branch, org, repo, shaA)
	for name, checks := range map[string]string{
		"behind":  `[{"kind": "up_to_date", "count": 2, "met": false}]`,
		"merges":  `[{"kind": "annotation", "name": "ci/build", "status": "successful", "met": true}, {"kind": "linear_history", "count": 1, "met": false}]`,
		"unbuilt": `[{"kind": "annotation", "name": "ci/build", "met": false}, {"kind": "up_to_date", "count": 1, "met": false}]`,
	} {
		exec(ctx, t, pool, "INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, status, ahead, checks) "+
			"VALUES ($1, $2, $3, $4, $5, now(), now(), 'blocked', 1, $6::jsonb)", uuid.Must(uuid.NewV7()), org, repo, name, shaA, checks)
	}
	exec(ctx, t, pool, "INSERT INTO auto_merges (branch_id, org_id, repo_id, principal_id, method) VALUES ($1, $2, $3, $4, 'fast_forward')", branch, org, repo, owner)
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "main's linear history", query: "SELECT linear_history::text FROM merge_requirements WHERE repo_id = $1 AND branch = 'main'", want: "false"},
		{name: "release's linear history", query: "SELECT linear_history::text FROM merge_requirements WHERE repo_id = $1 AND branch = 'release'", want: "true"},
		{name: "the auto-merge's method", query: "SELECT method FROM auto_merges WHERE repo_id = $1", want: "merge"},
		{name: "a branch behind main", query: "SELECT status || ' ' || checks::text FROM branches WHERE repo_id = $1 AND name = 'behind'", want: "ready []"},
		{name: "a branch with a merge commit", query: "SELECT status || ' ' || jsonb_array_length(checks) FROM branches WHERE repo_id = $1 AND name = 'merges'", want: "ready 1"},
		{name: "a branch whose required annotation is missing", query: "SELECT status || ' ' || jsonb_array_length(checks) FROM branches WHERE repo_id = $1 AND name = 'unbuilt'",
			want: "blocked 1"},
	}
	for _, tt := range tests {
		var got string
		if err := pool.QueryRow(ctx, tt.query, repo).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}
