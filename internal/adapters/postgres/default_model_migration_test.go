package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestDefaultModelMigration checks that migration 00122 gives each organization the default model it had among its own
// models, and none to one that had none.
func TestDefaultModelMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00122")).Migrate(ctx); err != nil {
		t.Fatal(err)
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
	tests := []struct {
		name         string
		org          uuid.UUID
		wantProvider string
		wantModel    string
	}{
		{name: "an organization with a default", org: withDefault, wantProvider: "anthropic", wantModel: "haiku"},
		{name: "an organization without one", org: without},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var provider, model string
			if err := pool.QueryRow(ctx, "SELECT coalesce(default_provider, ''), coalesce(default_model, '') FROM organizations WHERE id = $1", tt.org).
				Scan(&provider, &model); err != nil || provider != tt.wantProvider || model != tt.wantModel {
				t.Errorf("default = %q %q, %v; want %q %q", provider, model, err, tt.wantProvider, tt.wantModel)
			}
		})
	}
}
