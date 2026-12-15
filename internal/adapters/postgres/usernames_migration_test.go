package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
)

// usernameRow is a principal as migration 00117 finds it: its kind, its name (an agent's, or a person's display name),
// its emails and whether they verified them, whether they ever signed in, and for an agent its repository and whether
// it is retired.
type usernameRow struct {
	name     string
	kind     string
	repo     string
	retired  bool
	emails   map[string]bool
	signedIn bool
	// want is the username the migration gives it, empty for none.
	want string
}

// TestUsernamesMigration checks that migration 00117 gives everyone who exists a username, the oldest first within
// each kind, by the design's table: repository agents their names, people the names of their emails, organization
// agents their names or those after their organization's slug, each numbered when taken.
func TestUsernamesMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00117")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	repos := insertRepositories(ctx, t, pool, map[string][]string{"website": {"website"}, "docs": {"docs"}})
	rows := []usernameRow{
		{name: "site-checker", kind: "agent", repo: "website", want: "site-checker"},
		{name: "site-checker", kind: "agent", repo: "docs"},
		{name: "Docs_Bot", kind: "agent", repo: "docs", want: "docs-bot"},
		{name: "old-bot", kind: "agent", repo: "website", retired: true},
		{name: "Dana", kind: "user", emails: map[string]bool{"dana.smith@example.com": true}, signedIn: true, want: "dana-smith"},
		{name: "Dana", kind: "user", emails: map[string]bool{"old@example.com": false, "dana.smith@example.org": true}, signedIn: true, want: "dana-smith-2"},
		{name: "Checker", kind: "user", emails: map[string]bool{"site-checker@example.com": true}, signedIn: true, want: "site-checker-2"},
		{name: "Root", kind: "user", emails: map[string]bool{"admin@example.com": true}, signedIn: true, want: "admin-2"},
		{name: "Lee Ross", kind: "user", emails: map[string]bool{"_@example.com": true}, signedIn: true, want: "lee-ross"},
		{name: "Commit author", kind: "user", emails: map[string]bool{"author@example.com": false}},
		{name: "Scout", kind: "agent", want: "scout"},
		{name: "Dana Smith", kind: "agent", want: "acme-dana-smith"},
		{name: "Scout", kind: "api_key"},
	}
	ids := make([]uuid.UUID, len(rows))
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, r := range rows {
		ids[i] = insertUsernameRow(ctx, t, pool, r, repos, at.Add(time.Duration(i)*time.Minute))
	}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		var got *string
		if err := pool.QueryRow(ctx, "SELECT username FROM principals WHERE id = $1", ids[i]).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if derefString(got) != r.want {
			t.Errorf("%s %q (row %d): username %q, want %q", r.kind, r.name, i, derefString(got), r.want)
		}
	}
}

// insertUsernameRow inserts r, created at createdAt, in the organization of repos, and answers its principal's ID.
func insertUsernameRow(ctx context.Context, t *testing.T, pool *pgxpool.Pool, r usernameRow, repos map[string]uuid.UUID, createdAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var org uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT org_id FROM repositories WHERE id = $1", repos["website"]).Scan(&org); err != nil {
		t.Fatal(err)
	}
	var orgID *uuid.UUID
	if r.kind != "user" {
		orgID = &org
	}
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name, org_id, created_at) VALUES ($1, $2, $3, $4, $5)", id, r.kind, r.name, orgID, createdAt)
	if r.kind == "agent" {
		var repo *uuid.UUID
		var retiredAt *time.Time
		if r.repo != "" {
			repo = new(repos[r.repo])
		}
		if r.retired {
			retiredAt = &createdAt
		}
		exec(ctx, t, pool, "INSERT INTO agents (principal_id, org_id, repo_id, name, retired_at, created_at) VALUES ($1, $2, $3, $4, $5, $6)",
			id, org, repo, r.name, retiredAt, createdAt)
	}
	for email, verified := range r.emails {
		exec(ctx, t, pool, "INSERT INTO principal_emails (email, principal_id, verified) VALUES ($1, $2, $3)", email, id, verified)
	}
	if r.signedIn {
		exec(ctx, t, pool, "INSERT INTO identities (issuer, subject, principal_id) VALUES ('https://accounts.example.com', $1, $2)", id.String(), id)
	}
	return id
}
