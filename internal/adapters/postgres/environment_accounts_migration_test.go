package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/delivery"
)

// TestEnvironmentAccountsMigration checks that migration 00130 has every environment that exists deliver as the
// account named after its repository, as delivery.ServiceAccountOf names it for a target that names none.
func TestEnvironmentAccountsMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 129); err != nil {
		t.Fatalf("rolling 00130 back = %v", err)
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	slugs := []string{"website", "web.site_2", "a-repository-whose-slug-runs-longer-than-a-namespace-would-take." + strings.Repeat("x", 30)}
	environments := map[uuid.UUID]string{}
	for _, slug := range slugs {
		repo, target, env := uuid.New(), uuid.New(), uuid.New()
		exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, $3, $3)", repo, org, slug)
		exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'target', 'production', $2)", target, org)
		exec(ctx, t, pool, "INSERT INTO delivery_targets (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'production')", target, org, repo)
		exec(ctx, t, pool, "INSERT INTO environments (id, org_id, repo_id, target_id, branch, namespace) VALUES ($1, $2, $3, $4, 'main', $5)",
			env, org, repo, target, "ns-"+env.String()[:8])
		environments[env] = slug
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up = %v", err)
	}
	for env, slug := range environments {
		var account string
		if err := pool.QueryRow(ctx, "SELECT service_account FROM environments WHERE id = $1", env).Scan(&account); err != nil {
			t.Fatal(err)
		}
		if want := delivery.Slug(slug); account != want {
			t.Errorf("repository %s's environment's account = %q, want %q", slug, account, want)
		}
	}
}
