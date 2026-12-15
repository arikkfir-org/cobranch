package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestDefaultModelMigration checks that migration 00122 gives each organization the default model it had among its own
// models while the catalog lists it, or while the catalog is still empty, and none to one that had none.
func TestDefaultModelMigration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// catalog is the catalog's models before the migration, by name, each listed or not.
		catalog     map[string]bool
		wantDefault string
	}{
		{name: "a default the catalog lists", catalog: map[string]bool{"haiku": true, "opus": true}, wantDefault: "haiku"},
		{name: "a default the catalog no longer lists", catalog: map[string]bool{"haiku": false, "opus": true}},
		{name: "a default the catalog lacks", catalog: map[string]bool{"opus": true}},
		{name: "a default, before the catalog is seeded", wantDefault: "haiku"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkDefaultModelMigration(t, tt.catalog, tt.wantDefault)
		})
	}
}

// checkDefaultModelMigration migrates a database whose catalog holds catalog, and one organization whose default is
// haiku, and another with none, and checks that the first's default is wantDefault after 00122 and the second's none.
func checkDefaultModelMigration(t *testing.T, catalog map[string]bool, wantDefault string) {
	t.Helper()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00122")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for model, listed := range catalog {
		exec(ctx, t, pool, `INSERT INTO model_catalog (provider, model, input_price, output_price, prices, listed)
			VALUES ('anthropic', $1, 1, 1, '{}', $2)`, model, listed)
	}
	withDefault, without := insertOrganizationWithAgents(ctx, t, pool, nil), insertOrganizationWithAgents(ctx, t, pool, nil)
	for _, org := range []uuid.UUID{withDefault, without} {
		exec(ctx, t, pool, "INSERT INTO model_providers (org_id, provider) VALUES ($1, 'anthropic')", org)
		exec(ctx, t, pool, "INSERT INTO models (org_id, provider, model) VALUES ($1, 'anthropic', 'opus')", org)
	}
	exec(ctx, t, pool, "INSERT INTO models (org_id, provider, model, is_default) VALUES ($1, 'anthropic', 'haiku', true)", withDefault)
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for org, want := range map[uuid.UUID]string{withDefault: wantDefault, without: ""} {
		wantProvider := map[bool]string{true: "anthropic"}[want != ""]
		var provider, model string
		if err := pool.QueryRow(ctx, "SELECT coalesce(default_provider, ''), coalesce(default_model, '') FROM organizations WHERE id = $1", org).
			Scan(&provider, &model); err != nil || provider != wantProvider || model != want {
			t.Errorf("default = %q %q, %v; want %q %q", provider, model, err, wantProvider, want)
		}
	}
}
