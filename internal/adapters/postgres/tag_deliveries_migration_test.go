package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestTagDeliveriesMigrationDown checks that rolling migration 00154 back forgets the environments of tags, with their
// deliveries, and keeps the environments of branches, whose branch is required again.
func TestTagDeliveriesMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	repo, production, release, branchEnv, tagEnv := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	for target, name := range map[uuid.UUID]string{production: "production", release: "release"} {
		exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'target', $3, $2)", target, org, name)
		exec(ctx, t, pool, "INSERT INTO delivery_targets (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, $4)", target, org, repo, name)
	}
	exec(ctx, t, pool, "INSERT INTO environments (id, org_id, repo_id, target_id, branch, namespace, service_account) VALUES ($1, $2, $3, $4, 'main', 'shop', 'website')",
		branchEnv, org, repo, production)
	exec(ctx, t, pool, `INSERT INTO environments (id, org_id, repo_id, target_id, namespace, service_account, tag, tag_commit)
		VALUES ($1, $2, $3, $4, 'shop-release', 'website', 'v1.0.0', 'abc')`, tagEnv, org, repo, release)
	exec(ctx, t, pool, `INSERT INTO deliveries (id, org_id, repo_id, number, environment_id, kind, tag, trigger, state)
		VALUES (uuidv7(), $1, $2, 1, $3, 'teardown', 'v1.0.0', 'push', 'queued')`, org, repo, tagEnv)
	if _, err := schema.provider.DownTo(ctx, 153); err != nil {
		t.Fatalf("rolling 00154 back = %v", err)
	}
	var environments, deliveries int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM environments WHERE repo_id = $1), (SELECT count(*) FROM deliveries WHERE repo_id = $1)",
		repo).Scan(&environments, &deliveries); err != nil {
		t.Fatal(err)
	}
	if environments != 1 || deliveries != 0 {
		t.Errorf("once rolled back, %d environments and %d deliveries, want main's environment alone", environments, deliveries)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
}
