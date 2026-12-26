package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestBlockedStatusMigration checks that migration 00172 lets an issue be Blocked, and renames the property blocked of
// a saved view to blocked_by, in its place.
func TestBlockedStatusMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00172")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	exec(ctx, t, pool, "INSERT INTO issue_views (id, org_id, shared, name, definition) VALUES ($1, $2, true, 'Mine', $3::jsonb)",
		uuid.Must(uuid.NewV7()), org, `{"properties": ["identifier", "blocked", "updated"]}`)
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, title, status) VALUES ($1, $2, $3, 1, 'Wait', 'blocked')", uuid.Must(uuid.NewV7()), org,
		insertRepository(ctx, t, pool, org))
	var properties string
	if err := pool.QueryRow(ctx, "SELECT definition ->> 'properties' FROM issue_views").Scan(&properties); err != nil ||
		properties != `["identifier", "blocked_by", "updated"]` {
		t.Errorf("the view's properties = %s, %v; want blocked_by in blocked's place", properties, err)
	}
}

// TestBlockedStatusMigrationDown checks that rolling migration 00172 back makes a Blocked issue In progress, has its
// activity say the same, and names the property of a saved view blocked again.
func TestBlockedStatusMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	blocked, actor := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", actor)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, title, status) VALUES ($1, $2, $3, 1, 'Wait', 'blocked')", blocked, org, insertRepository(ctx, t, pool, org))
	exec(ctx, t, pool, "INSERT INTO events (actor_id, org_id, kind, subject_id, details) VALUES ($1, $2, 'issue.changed', $3, $4::jsonb)",
		actor, org, blocked, `{"changes": [{"field": "title", "from": "blocked", "to": "Wait"}, {"field": "status", "from": "todo", "to": "blocked"}]}`)
	exec(ctx, t, pool, "INSERT INTO issue_views (id, org_id, shared, name, definition) VALUES ($1, $2, true, 'Mine', $3::jsonb)",
		uuid.Must(uuid.NewV7()), org, `{"properties": ["identifier", "blocked_by"]}`)
	if _, err := newSchema(t, pool, migrations.FS, migrations.Go...).provider.DownTo(ctx, 171); err != nil {
		t.Fatalf("rolling 00172 back = %v", err)
	}
	for _, tt := range []struct{ name, query, want string }{
		{"the issue's status", "SELECT status FROM issues", "in_progress"},
		{"the change to Blocked", "SELECT details -> 'changes' ->> 1 FROM events", `{"to": "in_progress", "from": "todo", "field": "status"}`},
		{"the change of the title", "SELECT details -> 'changes' ->> 0 FROM events", `{"to": "Wait", "from": "blocked", "field": "title"}`},
		{"the view's properties", "SELECT definition ->> 'properties' FROM issue_views", `["identifier", "blocked"]`},
	} {
		var got string
		if err := pool.QueryRow(ctx, tt.query).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE issues SET status = 'blocked'"); err == nil {
		t.Error("an issue turned Blocked after the rollback; want a violated check")
	}
}
