package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestEpicsMigrationDown checks that rolling migration 00174 back makes an epic an issue in Todo by hand, and takes the
// epics out of the activity and the saved views.
func TestEpicsMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	epic, issue, actor := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	repo := insertRepository(ctx, t, pool, org)
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", actor)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, kind, title, status, status_origin) VALUES ($1, $2, $3, 1, 'epic', 'Accounts', 'todo', 'issues')", epic, org, repo)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, epic_id, title) VALUES ($1, $2, $4, 2, $3, 'Log in')", issue, org, epic, repo)
	for _, e := range []struct {
		subject uuid.UUID
		details string
	}{
		{issue, `{"changes": [{"field": "epic", "to": "ACME-1"}]}`},
		{issue, `{"changes": [{"field": "title", "from": "In", "to": "Log in"}, {"field": "epic", "to": "ACME-1"}]}`},
		{epic, `{"changes": [{"field": "status", "from": "backlog", "to": "todo"}], "statusOrigin": "issues", "cause": {"number": 2, "event": "joined"}}`},
	} {
		exec(ctx, t, pool, "INSERT INTO events (actor_id, org_id, kind, subject_id, details) VALUES ($1, $2, 'issue.changed', $3, $4::jsonb)",
			actor, org, e.subject, e.details)
	}
	exec(ctx, t, pool, "INSERT INTO issue_views (id, org_id, shared, name, definition) VALUES ($1, $2, true, 'Mine', $3::jsonb)", uuid.Must(uuid.NewV7()), org,
		`{"layout": "table", "filter": {"match": "all", "conditions": [{"property": "kind", "operator": "is", "values": ["epic"]},
			{"property": "status", "operator": "is", "values": ["todo"]}]}, "groupBy": ["epic", "status"], "sort": ["-epic", "title"], "properties": ["epic", "progress", "updated"]}`)
	if _, err := newSchema(t, pool, migrations.FS, migrations.Go...).provider.DownTo(ctx, 173); err != nil {
		t.Fatalf("rolling 00174 back = %v", err)
	}
	for _, tt := range []struct{ name, query, want string }{
		{"the epic", "SELECT status || ' by ' || status_origin FROM issues WHERE number = 1", "todo by hand"},
		{"the issue's activity", "SELECT jsonb_agg(details -> 'changes')::text FROM events WHERE subject_id <> '" + epic.String() + "'",
			`[[{"to": "Log in", "from": "In", "field": "title"}]]`},
		{"the epic's activity", "SELECT details::text FROM events WHERE subject_id = '" + epic.String() + "'",
			`{"changes": [{"to": "todo", "from": "backlog", "field": "status"}], "statusOrigin": "hand"}`},
		{"the view", "SELECT definition::text FROM issue_views", `{"sort": ["title"], "filter": {"match": "all", "conditions": [{"values": ["todo"], "operator": "is", ` +
			`"property": "status"}]}, "layout": "table", "groupBy": ["status"], "properties": ["updated"]}`},
		{"the groups by status", "SELECT string_agg(g.value, ',' ORDER BY i.number) FROM issues i, issue_groups(i, 'status', '{}') g", "todo,backlog"},
	} {
		var got string
		if err := pool.QueryRow(ctx, tt.query).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Errorf("migrating up again = %v", err)
	}
}
