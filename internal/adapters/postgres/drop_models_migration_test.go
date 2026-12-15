package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
)

// TestDropModelsMigration checks that migration 00123 drops models, and that rolling it back gives each organization
// back, without prices, the models its agents run on and its default, which the release before 00122 reads, and that
// migrating up again drops them again.
func TestDropModelsMigration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// agentModel is the model the organization's agent runs on, or none.
		agentModel string
		// defaultModel is the organization's default model, or none.
		defaultModel string
		// want is the organization's models after the roll back, each with whether it is the default.
		want map[string]bool
	}{
		{name: "an agent's model and another default", agentModel: "opus", defaultModel: "haiku", want: map[string]bool{"opus": false, "haiku": true}},
		{name: "the default an agent runs on", agentModel: "haiku", defaultModel: "haiku", want: map[string]bool{"haiku": true}},
		{name: "an agent's model and no default", agentModel: "opus", want: map[string]bool{"opus": false}},
		{name: "neither", want: map[string]bool{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkDropModelsMigration(t, tt.agentModel, tt.defaultModel, tt.want)
		})
	}
}

// checkDropModelsMigration migrates a database with one organization whose agent runs on agentModel, if any, and whose
// default is defaultModel, if any, rolls 00123 back and checks that the organization's models are want, then migrates
// up again and checks that models is gone.
func checkDropModelsMigration(t *testing.T, agentModel, defaultModel string, want map[string]bool) {
	t.Helper()
	ctx := context.Background()
	pool := testDatabase(t)
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if err := schema.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	checkNoModelsTable(t, pool, "after migrating")
	org := insertOrganizationWithAgents(ctx, t, pool, []string{"Critic"})
	exec(ctx, t, pool, "INSERT INTO model_providers (org_id, provider) VALUES ($1, 'anthropic')", org)
	if agentModel != "" {
		exec(ctx, t, pool, "UPDATE agents SET provider = 'anthropic', model = $2 WHERE org_id = $1", org, agentModel)
	}
	if defaultModel != "" {
		exec(ctx, t, pool, "UPDATE organizations SET default_provider = 'anthropic', default_model = $2 WHERE id = $1", org, defaultModel)
	}
	if _, err := schema.provider.DownTo(ctx, 122); err != nil {
		t.Fatalf("rolling 00123 back = %v", err)
	}
	rows, err := pool.Query(ctx, "SELECT model, is_default FROM models WHERE org_id = $1 AND provider = 'anthropic' AND input_price = 0 AND output_price = 0", org)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var model string
		var isDefault bool
		if err := rows.Scan(&model, &isDefault); err != nil {
			t.Fatal(err)
		}
		got[model] = isDefault
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("models after the roll back = %v, want %v", got, want)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	checkNoModelsTable(t, pool, "after migrating up again")
}

// checkNoModelsTable checks that the database has no table models, when names the moment.
func checkNoModelsTable(t *testing.T, pool *pgxpool.Pool, when string) {
	t.Helper()
	if n := count(t, pool, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'models'"); n != 0 {
		t.Errorf("%s, the database has table models; want it dropped", when)
	}
}
