package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestIssueStatusesMigration checks that migration 00160 renames an issue's state to its status and makes every Done
// issue Delivered, still closed. It also checks that the activity says the same: a change of the state becomes a
// change of the status, and Done in it becomes Delivered. Other changes stay as they were.
func TestIssueStatusesMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00160")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	done, open, actor := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", actor)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, number, title, state, closed_at) VALUES ($1, $2, 1, 'Done', 'done', now()), "+
		"($3, $2, 2, 'Open', 'in_review', NULL)", done, org, open)
	exec(ctx, t, pool, "INSERT INTO events (actor_id, org_id, kind, subject_id, details) VALUES ($1, $2, 'issue.changed', $3, $4::jsonb), "+
		"($1, $2, 'issue.changed', $5, $6::jsonb)",
		actor, org, done, `{"changes": [{"field": "title", "from": "a", "to": "b"}, {"field": "state", "from": "in_review", "to": "done"}]}`,
		open, `{"changes": [{"field": "priority", "from": "low", "to": "high"}]}`)
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		query string
		id    uuid.UUID
		want  string
	}{
		{name: "a Done issue", query: "SELECT status || ' ' || (closed_at IS NOT NULL)::text FROM issues WHERE id = $1", id: done, want: "delivered true"},
		{name: "an open issue", query: "SELECT status || ' ' || (closed_at IS NOT NULL)::text FROM issues WHERE id = $1", id: open, want: "in_review false"},
		{name: "an issue's estimate", query: "SELECT coalesce(estimate, 'none') FROM issues WHERE id = $1", id: done, want: "none"},
		{name: "a change of the state", query: "SELECT details -> 'changes' ->> 1 FROM events WHERE subject_id = $1", id: done,
			want: `{"to": "delivered", "from": "in_review", "field": "status"}`},
		{name: "a change of another field", query: "SELECT details -> 'changes' ->> 0 FROM events WHERE subject_id = $1", id: done,
			want: `{"to": "b", "from": "a", "field": "title"}`},
		{name: "an event with no change of the state", query: "SELECT details ->> 'changes' FROM events WHERE subject_id = $1", id: open,
			want: `[{"to": "high", "from": "low", "field": "priority"}]`},
	}
	for _, tt := range tests {
		var got string
		if err := pool.QueryRow(ctx, tt.query, tt.id).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
	for _, statement := range []string{
		"UPDATE issues SET status = 'done' WHERE id = '" + open.String() + "'",
		"UPDATE issues SET status = 'merged', closed_at = now() WHERE id = '" + open.String() + "'",
		"UPDATE issues SET estimate = 'xxl' WHERE id = '" + open.String() + "'",
	} {
		if _, err := pool.Exec(ctx, statement); err == nil {
			t.Errorf("%s passed; want a violated check", statement)
		}
	}
}
