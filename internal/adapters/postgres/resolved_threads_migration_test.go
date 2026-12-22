package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestResolvedThreadsMigration checks that migration 00151 holds the branches that stood Ready with a review's comment
// open, which would otherwise merge before their statuses are next worked out: each turns Blocked by a threads check
// and leaves the queue, while a Ready branch whose comments are resolved, or whose open thread no review started,
// stays Ready and queued.
func TestResolvedThreadsMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00151")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	repo, review, owner, push := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", owner)
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	exec(ctx, t, pool, "INSERT INTO pushes (id, org_id, repo_id, pusher_id, transport, ref_updates, received_at) VALUES ($1, $2, $3, $4, 'api', '[]', now())", push, org, repo, owner)
	exec(ctx, t, pool, "INSERT INTO commits (repo_id, sha, org_id, tree, parents, message, author_name, author_email, authored_at, author_zone, committer_name, "+
		"committer_email, committed_at, committer_zone, first_push_id) VALUES ($1, $2, $3, $2, '{}', 'Add', 'Olivia', 'olivia@example.com', now(), 0, 'Olivia', "+
		"'olivia@example.com', now(), 0, $4)", repo, shaA, org, push)
	exec(ctx, t, pool, "INSERT INTO reviews (id, org_id, repo_id, sha, reviewer_id, state, body) VALUES ($1, $2, $3, $4, $5, 'approved', '')", review, org, repo, shaA, owner)
	tests := []struct {
		name string
		// base is the branch it merges into, review whether a review started its threads, and open and resolved how
		// many of them there are.
		base           string
		review         bool
		open, resolved int
		want           string
	}{
		{name: "commented", base: "main", review: true, open: 2, resolved: 1, want: `blocked [{"met": false, "kind": "threads", "count": 2}] false`},
		{name: "answered", base: "main", review: true, resolved: 2, want: "ready [] true"},
		{name: "discussed", base: "main", open: 1, want: "ready [] true"},
		{name: "stacked", base: "commented", review: true, open: 1, want: "ready [] true"},
	}
	for _, tt := range tests {
		branch := uuid.Must(uuid.NewV7())
		exec(ctx, t, pool, "INSERT INTO branches (id, org_id, repo_id, name, head, base, created_at, updated_at, status, ahead, checks) "+
			"VALUES ($1, $2, $3, $4, $5, $6, now(), now(), 'ready', 1, '[]')", branch, org, repo, tt.name, shaA, tt.base)
		exec(ctx, t, pool, "INSERT INTO auto_merges (branch_id, org_id, repo_id, principal_id, method, queued_head) VALUES ($1, $2, $3, $4, 'merge', $5)",
			branch, org, repo, owner, shaA)
		for i := range tt.open + tt.resolved {
			var reviewID *uuid.UUID
			if tt.review {
				reviewID = &review
			}
			exec(ctx, t, pool, "INSERT INTO chat_threads (id, org_id, repo_id, branch_id, review_id, resolved_at, sha, path, start_line, end_line) "+
				"VALUES ($1, $2, $3, $4, $5, CASE WHEN $6 THEN now() END, $7, 'README.md', 1, 1)",
				uuid.Must(uuid.NewV7()), org, repo, branch, reviewID, i >= tt.open, shaA)
		}
	}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		var got string
		err := pool.QueryRow(ctx, "SELECT b.status || ' ' || b.checks::text || ' ' || (a.queued_head IS NOT NULL)::text FROM branches b JOIN auto_merges a ON a.branch_id = b.id "+
			"WHERE b.repo_id = $1 AND b.name = $2", repo, tt.name).Scan(&got)
		if err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}
