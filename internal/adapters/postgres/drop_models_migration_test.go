package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
)

// restoredModel is one of an organization's models as rolling 00123 back gives it back.
type restoredModel struct {
	isDefault               bool
	inputPrice, outputPrice int64
}

// TestDropModelsMigration checks that migration 00123 drops models, and that rolling it back gives each organization
// back the models its agents run on and its default, which the release before 00122 reads, at the catalog's prices
// where the catalog holds them, and that migrating up again drops them again.
func TestDropModelsMigration(t *testing.T) {
	t.Parallel()
	opus := restoredModel{inputPrice: 15000000, outputPrice: 75000000}
	tests := []struct {
		name string
		// agentModel is the model the organization's agent runs on, or none.
		agentModel string
		// defaultModel is the organization's default model, or none.
		defaultModel string
		// want is the organization's models after the roll back, by name; the catalog holds opus alone.
		want map[string]restoredModel
	}{
		{name: "an agent's model and another default", agentModel: "opus", defaultModel: "haiku",
			want: map[string]restoredModel{"opus": opus, "haiku": {isDefault: true}}},
		{name: "the default an agent runs on", agentModel: "opus", defaultModel: "opus",
			want: map[string]restoredModel{"opus": {isDefault: true, inputPrice: opus.inputPrice, outputPrice: opus.outputPrice}}},
		{name: "a model the catalog lacks and no default", agentModel: "haiku", want: map[string]restoredModel{"haiku": {}}},
		{name: "neither", want: map[string]restoredModel{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checkDropModelsMigration(t, tt.agentModel, tt.defaultModel, tt.want)
		})
	}
}

// checkDropModelsMigration takes a database at Cobranch's schema with one organization whose agent runs on agentModel,
// if any, and whose default is defaultModel, if any, rolls 00123 back and checks that the organization's models are
// want, then migrates up again and checks that models is gone.
func checkDropModelsMigration(t *testing.T, agentModel, defaultModel string, want map[string]restoredModel) {
	t.Helper()
	ctx := context.Background()
	pool := schemaDatabase(t)
	checkNoModelsTable(t, pool, "at Cobranch's schema")
	exec(ctx, t, pool, `INSERT INTO model_catalog (provider, model, input_price, output_price, prices, listed)
		VALUES ('anthropic', 'opus', 15000000, 75000000, '{}', true)`)
	org := insertOrganizationWithAgents(ctx, t, pool, []string{"Critic"})
	exec(ctx, t, pool, "INSERT INTO model_providers (org_id, provider) VALUES ($1, 'anthropic')", org)
	if agentModel != "" {
		exec(ctx, t, pool, "UPDATE agents SET provider = 'anthropic', model = $2 WHERE org_id = $1", org, agentModel)
	}
	if defaultModel != "" {
		exec(ctx, t, pool, "UPDATE organizations SET default_provider = 'anthropic', default_model = $2 WHERE id = $1", org, defaultModel)
	}
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 122); err != nil {
		t.Fatalf("rolling 00123 back = %v", err)
	}
	if got := restoredModels(ctx, t, pool); !reflect.DeepEqual(got, want) {
		t.Errorf("models after the roll back = %+v, want %+v", got, want)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	checkNoModelsTable(t, pool, "after migrating up again")
}

// restoredModels reads the models of anthropic that rolling 00123 back gave back, by name.
func restoredModels(ctx context.Context, t *testing.T, pool *pgxpool.Pool) map[string]restoredModel {
	t.Helper()
	rows, err := pool.Query(ctx, "SELECT model, is_default, input_price, output_price FROM models WHERE provider = 'anthropic'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	models := map[string]restoredModel{}
	for rows.Next() {
		var name string
		var m restoredModel
		if err := rows.Scan(&name, &m.isDefault, &m.inputPrice, &m.outputPrice); err != nil {
			t.Fatal(err)
		}
		models[name] = m
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return models
}

// checkNoModelsTable checks that the database has no table models, when names the moment.
func checkNoModelsTable(t *testing.T, pool *pgxpool.Pool, when string) {
	t.Helper()
	if n := count(t, pool, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = 'models'"); n != 0 {
		t.Errorf("%s, the database has table models; want it dropped", when)
	}
}
