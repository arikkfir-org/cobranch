package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/issues"
)

// TestIssueRepositoryRequiredMigration checks that migration 00184 stops while an issue has no repository, saying how
// many have none, and changes nothing. Once each has one, it refuses an issue without one, and deletes a repository's
// issues with the repository's row. Rolled back, an issue may have none again, and outlives its repository.
func TestIssueRepositoryRequiredMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00184")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	repo := insertRepository(ctx, t, pool, org)
	insertIssues(ctx, t, pool, org, repo, 3)
	exec(ctx, t, pool, "UPDATE issues SET repo_id = NULL WHERE number > 1")
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if err := schema.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "2 issues and epics have no repository") {
		t.Fatalf("Migrate() = %v, want it to count the 2 issues without a repository", err)
	}
	if n := count(t, pool, "SELECT count(*) FROM issues WHERE repo_id IS NULL"); n != 2 {
		t.Errorf("issues without a repository after the refusal = %d, want both kept as they were", n)
	}
	exec(ctx, t, pool, "UPDATE issues SET repo_id = $1", repo)
	if err := schema.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE issues SET repo_id = NULL WHERE number = 1"); err == nil {
		t.Error("an issue lost its repository; want a violated constraint")
	}
	exec(ctx, t, pool, "DELETE FROM repositories WHERE id = $1", repo)
	if n := count(t, pool, "SELECT count(*) FROM issues"); n != 0 {
		t.Errorf("issues after their repository's row went = %d, want none", n)
	}
	if _, err := schema.provider.DownTo(ctx, 183); err != nil {
		t.Fatalf("rolling 00184 back = %v", err)
	}
	insertIssues(ctx, t, pool, org, insertRepository(ctx, t, pool, org), 1)
	exec(ctx, t, pool, "DELETE FROM repositories")
	if n := count(t, pool, "SELECT count(*) FROM issues WHERE repo_id IS NULL"); n != 1 {
		t.Errorf("issues that outlived their repository after the rollback = %d, want 1", n)
	}
}

// TestIssuesOfADeletedRepository checks that no issue is created in a repository deleted meanwhile, or moved there.
func TestIssuesOfADeletedRepository(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	kept := f.newIssue("Fix the footer")
	kept.Repository = &issues.Repository{ID: f.secret.ID}
	kept = f.create(t, kept)
	exec(ctx, t, f.pool, "UPDATE repositories SET deleting_at = now(), deleted_by = $1 WHERE id = $2", f.olivia, f.website.ID)
	if _, err := f.is.Create(ctx, f.olivia, f.newIssue("Too late")); !errors.Is(err, issues.ErrRepositoryDeleted) {
		t.Errorf("Create() = %v, want %v", err, issues.ErrRepositoryDeleted)
	}
	moved := kept
	moved.Repository = &issues.Repository{ID: f.website.ID}
	changes := []issues.Change{{Field: "repository", From: "secret", FromID: f.secret.ID, To: "website", ToID: f.website.ID}}
	if _, err := f.is.Update(ctx, f.olivia, moved, moved.Version, changes); !errors.Is(err, issues.ErrRepositoryDeleted) {
		t.Errorf("Update() = %v, want %v", err, issues.ErrRepositoryDeleted)
	}
}
