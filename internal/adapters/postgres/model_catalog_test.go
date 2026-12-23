package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/services/modelcatalog"
)

// catalogModel is a model of the catalog at input millionths of a dollar per million tokens.
func catalogModel(provider, name string, input int64) modelcatalog.Model {
	return modelcatalog.Model{Provider: provider, Model: name, InputPrice: input, OutputPrice: 5 * input, Listed: true,
		Prices: json.RawMessage(`{"input_cost_per_token": 1e-06}`), MaxInputTokens: 200_000,
		DeprecationDate: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)}
}

// catalogModels reads the catalog's models, by provider and name.
func catalogModels(t *testing.T, pool *pgxpool.Pool) []modelcatalog.Model {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT provider, model, input_price, output_price, prices, coalesce(max_input_tokens, 0),
		coalesce(max_output_tokens, 0), coalesce(deprecation_date, '0001-01-01'), listed FROM model_catalog ORDER BY provider, model`)
	if err != nil {
		t.Fatalf("reading the catalog: %v", err)
	}
	defer rows.Close()
	var models []modelcatalog.Model
	for rows.Next() {
		var m modelcatalog.Model
		if err := rows.Scan(&m.Provider, &m.Model, &m.InputPrice, &m.OutputPrice, &m.Prices, &m.MaxInputTokens, &m.MaxOutputTokens,
			&m.DeprecationDate, &m.Listed); err != nil {
			t.Fatalf("reading the catalog: %v", err)
		}
		m.Prices = json.RawMessage(`{"input_cost_per_token": 1e-06}`) // jsonb rewrites it; its keys are what matter
		models = append(models, m)
	}
	return models
}

// runOn puts a new agent of the seeds' first organization on provider's model, as its organization's provider.
func runOn(t *testing.T, pool *pgxpool.Pool, provider, model string) {
	t.Helper()
	ctx, id := context.Background(), uuid.New()
	const org = "(SELECT id FROM organizations ORDER BY created_at LIMIT 1)"
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO model_providers (org_id, provider) VALUES (" + org + ", $1)", []any{provider}},
		{"INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Builder', " + org + ")", []any{id}},
		{"INSERT INTO agents (principal_id, org_id, name, provider, model) VALUES ($1, " + org + ", 'Builder', $2, $3)", []any{id, provider, model}},
	} {
		if _, err := pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("putting an agent on %s/%s: %v", provider, model, err)
		}
	}
}

func TestModelCatalogStoreReplace(t *testing.T) {
	t.Parallel()
	pool := seededDatabase(t)
	s := NewModelCatalogStore(pool)
	ctx := context.Background()
	if state, err := s.State(ctx); err != nil || state.Source != "" || state.Providers != nil {
		t.Fatalf("State() of a new installation = %+v, %v, want no source and no models", state, err)
	}

	takenAt := time.Date(2026, 12, 15, 9, 6, 40, 0, time.UTC)
	bundled := modelcatalog.Origin{Source: modelcatalog.SourceBundled, LiteLLMCommit: "b8de3d1474db57d36b2cf0e43b79af6f20cf1503", SyncedAt: takenAt}
	first := []modelcatalog.Model{catalogModel("anthropic", "claude-dropped", 1), catalogModel("anthropic", "claude-kept", 2),
		catalogModel("google", "gemini-3-pro", 3)}
	if err := s.Replace(ctx, first, bundled); err != nil {
		t.Fatalf("Replace() = %v", err)
	}
	if got := catalogModels(t, pool); !reflect.DeepEqual(got, first) {
		t.Errorf("the catalog holds %+v, want %+v", got, first)
	}

	// The next file drops two models and reprices one: the one an agent runs on stays, unlisted.
	runOn(t, pool, "anthropic", "claude-kept")
	synced := modelcatalog.Origin{Source: "https://catalog.example/models.json", ETag: `"v2"`, SyncedAt: takenAt.Add(time.Hour)}
	if err := s.Fail(ctx, "the source answered 503", takenAt.Add(time.Minute)); err != nil {
		t.Fatalf("Fail() = %v", err)
	}
	if err := s.Replace(ctx, []modelcatalog.Model{catalogModel("google", "gemini-3-pro", 4)}, synced); err != nil {
		t.Fatalf("Replace() = %v", err)
	}
	kept := catalogModel("anthropic", "claude-kept", 2)
	kept.Listed = false
	if got, want := catalogModels(t, pool), []modelcatalog.Model{kept, catalogModel("google", "gemini-3-pro", 4)}; !reflect.DeepEqual(got, want) {
		t.Errorf("the catalog holds %+v, want %+v", got, want)
	}
	state, err := s.State(ctx)
	wantCounts := []modelcatalog.ProviderCount{{Provider: "anthropic", UnlistedCount: 1}, {Provider: "google", ListedCount: 1}}
	if err != nil || state.Source != synced.Source || state.ETag != synced.ETag || state.LiteLLMCommit != "" ||
		!state.SyncedAt.Equal(synced.SyncedAt) || state.Failure != "" || !state.FailedAt.IsZero() || !reflect.DeepEqual(state.Providers, wantCounts) {
		t.Errorf("State() = %+v, %v; want the URL's origin, no failure and counts %+v", state, err, wantCounts)
	}

	// A file that lists it again lists it again.
	if err := s.Replace(ctx, first[1:], synced); err != nil {
		t.Fatalf("Replace() = %v", err)
	}
	if got := catalogModels(t, pool); !reflect.DeepEqual(got, first[1:]) {
		t.Errorf("the catalog holds %+v, want %+v", got, first[1:])
	}
}

// TestModelCatalogStoreClearsDefaults checks that a replace of the catalog leaves an organization whose default model
// it drops or unlists with no default, and one whose default it didn't list with none even once it lists it again.
func TestModelCatalogStoreClearsDefaults(t *testing.T) {
	t.Parallel()
	a, b := catalogModel("anthropic", "claude-a", 1), catalogModel("anthropic", "claude-b", 2)
	tests := []struct {
		name string
		// agentOnIt puts an agent on claude-a, which keeps it unlisted once a file drops it.
		agentOnIt bool
		// before are the files the catalog holds in turn before the organization's default is claude-a.
		before      [][]modelcatalog.Model
		next        []modelcatalog.Model
		wantDefault string
	}{
		{name: "a file that keeps it", before: [][]modelcatalog.Model{{a, b}}, next: []modelcatalog.Model{a}, wantDefault: "claude-a"},
		{name: "the first file, which lists it", next: []modelcatalog.Model{a, b}, wantDefault: "claude-a"},
		{name: "the first file, which lacks it", next: []modelcatalog.Model{b}},
		{name: "a file that drops it", before: [][]modelcatalog.Model{{a, b}}, next: []modelcatalog.Model{b}},
		{name: "a file that drops it, an agent on it", agentOnIt: true, before: [][]modelcatalog.Model{{a, b}}, next: []modelcatalog.Model{b}},
		{name: "a file that lists it again", agentOnIt: true, before: [][]modelcatalog.Model{{a, b}, {b}}, next: []modelcatalog.Model{a, b}},
	}
	const org = "(SELECT id FROM organizations ORDER BY id LIMIT 1)"
	origin := modelcatalog.Origin{Source: modelcatalog.SourceBundled, SyncedAt: time.Date(2026, 12, 15, 9, 6, 40, 0, time.UTC)}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, pool := context.Background(), seededDatabase(t)
			s := NewModelCatalogStore(pool)
			if tt.agentOnIt {
				runOn(t, pool, "anthropic", "claude-a")
			}
			for _, file := range tt.before {
				if err := s.Replace(ctx, file, origin); err != nil {
					t.Fatalf("Replace() = %v", err)
				}
			}
			exec(ctx, t, pool, "UPDATE organizations SET default_provider = 'anthropic', default_model = 'claude-a' WHERE id = "+org)
			if err := s.Replace(ctx, tt.next, origin); err != nil {
				t.Fatalf("Replace() = %v", err)
			}
			var model string
			if err := pool.QueryRow(ctx, "SELECT coalesce(default_model, '') FROM organizations WHERE id = "+org).Scan(&model); err != nil || model != tt.wantDefault {
				t.Errorf("default model = %q, %v; want %q", model, err, tt.wantDefault)
			}
		})
	}
}

func TestModelCatalogStoreSyncs(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	s := NewModelCatalogStore(pool)
	ctx := context.Background()
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	origin := modelcatalog.Origin{Source: "https://catalog.example/models.json", ETag: `"v1"`, SyncedAt: at}
	if err := s.Replace(ctx, []modelcatalog.Model{catalogModel("openai", "gpt-5", 1)}, origin); err != nil {
		t.Fatalf("Replace() = %v", err)
	}

	if err := s.Fail(ctx, "the source answered 503", at.Add(time.Hour)); err != nil {
		t.Fatalf("Fail() = %v", err)
	}
	state, err := s.State(ctx)
	if err != nil || state.Source != origin.Source || state.ETag != origin.ETag || !state.SyncedAt.Equal(at) || state.Failure != "the source answered 503" || !state.FailedAt.Equal(at.Add(time.Hour)) {
		t.Errorf("State() after a failed sync = %+v, %v; want the catalog's origin and the failure", state, err)
	}
	if err := s.Confirm(ctx, at.Add(2*time.Hour)); err != nil {
		t.Fatalf("Confirm() = %v", err)
	}
	state, err = s.State(ctx)
	if err != nil || state.ETag != origin.ETag || !state.SyncedAt.Equal(at.Add(2*time.Hour)) || state.Failure != "" || !state.FailedAt.IsZero() {
		t.Errorf("State() after an unchanged file = %+v, %v; want the new sync's time and no failure", state, err)
	}
	if len(state.Providers) != 1 || state.Providers[0] != (modelcatalog.ProviderCount{Provider: "openai", ListedCount: 1}) {
		t.Errorf("the catalog counts %+v, want openai's model", state.Providers)
	}
}
