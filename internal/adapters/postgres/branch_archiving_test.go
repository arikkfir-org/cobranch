package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/git"
)

// insertRefPush writes a push of repo, recorded at when over transport, that made update alone.
func insertRefPush(ctx context.Context, t *testing.T, pool *pgxpool.Pool, org, repo uuid.UUID, when time.Time, transport string, update git.RefUpdate) {
	t.Helper()
	if _, err := pool.Exec(ctx, `INSERT INTO pushes (id, org_id, repo_id, transport, ref_updates, received_at, committed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6)`, uuid.New(), org, repo, transport,
		`[{"name": "`+update.Name+`", "old": "`+update.Old+`", "new": "`+update.New+`"}]`, when); err != nil {
		t.Fatal(err)
	}
}

// TestBranchArchivingMigrationBackfills checks that migration 00082 gives each branch deleted before it the cause of
// its archiving, from the transport of the push that removed its ref at its head, and the default branch's tip from
// the last push that moved it by then; a deletion whose push is gone reads as a push, and a live branch gets neither.
func TestBranchArchivingMigrationBackfills(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00082")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	repo := insertRepositories(ctx, t, pool, map[string][]string{"website": {"website"}})["website"]
	var org uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT org_id FROM repositories WHERE id = $1", repo).Scan(&org); err != nil {
		t.Fatal(err)
	}
	sha := func(c string) string { return strings.Repeat(c, 40) }
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	push := func(when time.Time, transport, ref, oldSHA, newSHA string) {
		t.Helper()
		insertRefPush(ctx, t, pool, org, repo, when, transport, git.RefUpdate{Name: "refs/heads/" + ref, Old: oldSHA, New: newSHA})
	}
	// The default branch moves twice: to a before any deletion, and to b two hours in.
	push(at.Add(-time.Hour), "https", "main", git.ZeroSHA, sha("a"))
	push(at.Add(2*time.Hour), "https", "main", sha("a"), sha("b"))
	tests := []struct {
		name      string
		head      string
		deletedAt *time.Time
		// transport is the transport of the push that removed the ref; "" for a deletion whose push is gone.
		transport string
		wantCause string
		wantBase  string
	}{
		{name: "asked", head: sha("c"), deletedAt: new(at.Add(time.Hour)), transport: "api", wantCause: "request", wantBase: sha("a")},
		{name: "pushed", head: sha("d"), deletedAt: new(at.Add(3 * time.Hour)), transport: "ssh", wantCause: "push", wantBase: sha("b")},
		{name: "orphan", head: sha("e"), deletedAt: new(at.Add(time.Hour)), wantCause: "push", wantBase: sha("a")},
		{name: "live", head: sha("f")},
	}
	ids := make([]uuid.UUID, len(tests))
	for i, tt := range tests {
		ids[i] = uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, deleted_at)
			VALUES ($1, $2, $3, $4, $5, $6, $6, $7)`, ids[i], org, repo, tt.name, tt.head, at, tt.deletedAt); err != nil {
			t.Fatal(err)
		}
		if tt.transport != "" {
			// The row was marked a moment after the database recorded the push.
			push(tt.deletedAt.Add(-time.Millisecond), tt.transport, tt.name, tt.head, git.ZeroSHA)
		}
	}
	// An earlier deletion of the name "pushed" at another head, asked of Cobranch, isn't this branch's.
	push(at, "api", "pushed", sha("9"), git.ZeroSHA)
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cause, base *string
			if err := pool.QueryRow(ctx, "SELECT archive_cause, archived_base FROM branches WHERE id = $1", ids[i]).Scan(&cause, &base); err != nil {
				t.Fatal(err)
			}
			if derefString(cause) != tt.wantCause || derefString(base) != tt.wantBase {
				t.Errorf("archived for %q against %q, want %q against %q", derefString(cause), derefString(base), tt.wantCause, tt.wantBase)
			}
		})
	}
}
