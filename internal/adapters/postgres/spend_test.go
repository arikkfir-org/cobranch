package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/modelcatalog"
	"cobranch.dev/internal/services/orgs"
)

// listed is a model of the catalog of provider at input and output millionths of a dollar per million tokens, as
// LiteLLM's per-token fields name them; its cache reads and writes then cost what fresh input does.
func listed(provider, name string, input, output agents.USD) modelcatalog.Model {
	prices := `{"input_cost_per_token": ` + perToken(input) + `, "output_cost_per_token": ` + perToken(output) + `}`
	return modelcatalog.Model{Provider: provider, Model: name, InputPrice: int64(input), OutputPrice: int64(output), Listed: true,
		Prices: json.RawMessage(prices), MaxInputTokens: 200_000}
}

// cachedAt is m with its cache reads and writes at read and write millionths of a dollar per million tokens.
func cachedAt(m modelcatalog.Model, read, write agents.USD) modelcatalog.Model {
	m.Prices = json.RawMessage(strings.TrimSuffix(string(m.Prices), "}") + `, "cache_read_input_token_cost": ` + perToken(read) +
		`, "cache_creation_input_token_cost": ` + perToken(write) + `}`)
	return m
}

// perToken is what one token costs at u per million, as LiteLLM writes it.
func perToken(u agents.USD) string { return strconv.FormatFloat(float64(u)/1e12, 'g', -1, 64) }

// catalogued makes models the installation's catalog, as a sync would: a model it held that models lack stays, unlisted,
// while an agent runs on it.
func catalogued(t *testing.T, pool *pgxpool.Pool, models ...modelcatalog.Model) {
	t.Helper()
	origin := modelcatalog.Origin{Source: "https://catalog.example/models.json", SyncedAt: time.Now()}
	if err := NewModelCatalogStore(pool).Replace(context.Background(), models, origin); err != nil {
		t.Fatal(err)
	}
}

func TestModelStore(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	if _, _, err := f.a.SetModelProvider(ctx, f.olivia, f.acme.ID, "anthropic", f.addSecret(t, uuid.Nil, "key"), agents.NoVersion); err != nil {
		t.Fatal(err)
	}
	catalogued(t, f.pool, cachedAt(listed("anthropic", "a-model", 3_000_000, 15_000_000), 300_000, 3_750_000),
		listed("anthropic", "b-model", 800_000, 4_000_000), listed("openai", "c-model", 1_000_000, 2_000_000))
	list, err := f.a.Models(ctx, f.acme.ID)
	want := agents.ListPrices{Input: 3_000_000, CacheRead: 300_000, CacheWrite: 3_750_000, Output: 15_000_000}
	if err != nil || len(list) != 2 || list[0].Name != "a-model" || list[0].Prices != want || list[0].MaxInputTokens != 200_000 || !list[0].Listed ||
		list[0].IsDefault || list[0].Version != 1 || list[1].Name != "b-model" {
		t.Fatalf("Models() = %+v, %v; want a-model and b-model, of the provider Acme added, none the default", list, err)
	}
	checkSetDefaultModel(t, f)
	finder := f.created(t, "Finder")
	if finder.Provider != "anthropic" || finder.Model != "b-model" {
		t.Errorf("a new agent runs on %q %q, want the default, anthropic b-model", finder.Provider, finder.Model)
	}
	catalogued(t, f.pool, cachedAt(listed("anthropic", "a-model", 3_000_000, 15_000_000), 300_000, 3_750_000), listed("openai", "c-model", 1_000_000, 2_000_000))
	checkUnlistedModel(t, f, finder.ID)
}

// TestModelLocks checks that what puts an agent on a model, or names the organization's default, waits while a sync
// replaces the catalog or a removal takes the provider, so neither drops what it is about to name.
func TestModelLocks(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	if _, _, err := f.a.SetModelProvider(ctx, f.olivia, f.acme.ID, "anthropic", f.addSecret(t, uuid.Nil, "key"), agents.NoVersion); err != nil {
		t.Fatal(err)
	}
	catalogued(t, f.pool, listed("anthropic", "a-model", 3_000_000, 15_000_000))
	if _, err := f.a.SetDefaultModel(ctx, f.olivia, f.acme.ID, "anthropic", "a-model", true, agents.AtVersion(agents.AnyVersion)); err != nil {
		t.Fatal(err)
	}
	const syncing = "SELECT pg_advisory_xact_lock(hashtextextended('cobranch.model_catalog', 0))"
	const removing = "SELECT version FROM model_providers WHERE org_id = $1 AND provider = 'anthropic' FOR UPDATE"
	newAgent := func(ctx context.Context) error {
		return f.a.CreateAgent(ctx, f.olivia, agents.Agent{ID: v7(), OrgID: f.acme.ID, Name: "Agent " + v7().String()[28:], CreatedBy: &agents.Principal{ID: f.olivia}})
	}
	setDefault := func(ctx context.Context) error {
		_, err := f.a.SetDefaultModel(ctx, f.olivia, f.acme.ID, "anthropic", "a-model", true, agents.AtVersion(agents.AnyVersion))
		return err
	}
	tests := []struct {
		name, holder string
		args         []any
		run          func(context.Context) error
	}{
		{name: "a new agent, while a sync replaces the catalog", holder: syncing, run: newAgent},
		{name: "a new agent, while its default's provider goes", holder: removing, args: []any{f.acme.ID}, run: newAgent},
		{name: "the default, while its provider goes", holder: removing, args: []any{f.acme.ID}, run: setDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkWaits(t, f.pool, tt.run, tt.holder, tt.args...) })
	}
}

// checkWaits checks that run waits while another transaction holds what holder takes, and succeeds once it lets go.
func checkWaits(t *testing.T, pool *pgxpool.Pool, run func(context.Context) error, holder string, args ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, holder, args...); err != nil {
		t.Fatal(err)
	}
	waiting, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	err = run(waiting)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("while held: %v, want it to wait", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx); err != nil {
		t.Errorf("once released: %v", err)
	}
}

// checkSetDefaultModel checks that Olivia makes a-model, then b-model, Acme's default, in her name, and that neither a
// stale version nor a model Acme lacks is made one.
func checkSetDefaultModel(t *testing.T, f *agentFixture) {
	t.Helper()
	ctx := context.Background()
	steps := []struct {
		name, provider, model string
		version               int64
		want                  error
	}{
		{name: "a-model", provider: "anthropic", model: "a-model", version: 1},
		{name: "from a stale version", provider: "anthropic", model: "a-model", version: 2, want: agents.ErrChanged},
		{name: "b-model, at any version", provider: "anthropic", model: "b-model", version: agents.AnyVersion},
		{name: "of a provider not added", provider: "openai", model: "c-model", version: agents.AnyVersion, want: orgs.ErrNotFound},
		{name: "one the catalog lacks", provider: "anthropic", model: "z-model", version: agents.AnyVersion, want: orgs.ErrNotFound},
	}
	for _, s := range steps {
		m, err := f.a.SetDefaultModel(ctx, f.olivia, f.acme.ID, s.provider, s.model, true, agents.AtVersion(s.version))
		if !errors.Is(err, s.want) || (err == nil && (!m.IsDefault || m.Name != s.model || m.Version != 1)) {
			t.Fatalf("%s: SetDefaultModel() = %+v, %v; want %v", s.name, m, err, s.want)
		}
	}
	if m, err := f.a.Model(ctx, f.acme.ID, "anthropic", "a-model"); err != nil || m.IsDefault {
		t.Errorf("Model(a-model) = %+v, %v; want it no longer the default", m, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'model.default_set' AND org_id = $1", f.acme.ID); n != 2 {
		t.Errorf("model events = %d, want 2", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'organizations' AND action = 'update' AND after ? 'default_model' "+
		"AND principal_id = $1", f.olivia); n != 2 {
		t.Errorf("audited changes of Acme's default model in Olivia's name = %d, want 2", n)
	}
}

// checkUnlistedModel checks Acme's default, b-model, once the catalog no longer lists it: it stays, unlisted, for
// finderID, which runs on it, it is no longer the default, so a new agent runs on none, and no agent newly picks it.
func checkUnlistedModel(t *testing.T, f *agentFixture, finderID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	list, err := f.a.Models(ctx, f.acme.ID)
	if err != nil || len(list) != 2 || list[1].Name != "b-model" || list[1].Listed || list[1].IsDefault || len(list[1].Agents) != 1 ||
		list[1].Agents[0].ID != finderID {
		t.Fatalf("Models() = %+v, %v; want b-model unlisted, not the default, with Finder on it", list, err)
	}
	var verr *orgs.ValidationError
	if _, err := f.a.SetDefaultModel(ctx, f.olivia, f.acme.ID, "anthropic", "b-model", true, agents.AtVersion(agents.AnyVersion)); !errors.As(err, &verr) ||
		verr.Code != "model.unlisted" {
		t.Errorf("SetDefaultModel(b-model) once unlisted = %v, want model.unlisted", err)
	}
	if seeker := f.created(t, "Seeker"); seeker.Provider != "" || seeker.Model != "" {
		t.Errorf("a new agent runs on %q %q, want none while the default is unlisted", seeker.Provider, seeker.Model)
	}
	if _, err := f.a.SetModel(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, "anthropic", "b-model"); !errors.As(err, &verr) ||
		verr.Code != "agent.model_unknown" {
		t.Errorf("SetModel(b-model) once unlisted = %v, want agent.model_unknown", err)
	}
	if a, err := f.a.SetModel(ctx, f.olivia, f.acme.ID, finderID, agents.AnyVersion, "anthropic", "b-model"); err != nil || a.Model != "b-model" {
		t.Errorf("SetModel(b-model) of the agent on it = %+v, %v; want it kept", a, err)
	}
}

func TestAgentCapStore(t *testing.T) {
	t.Parallel()
	f := newTaskPodFixture(t)
	ctx := context.Background()
	if f.scout, _ = f.a.Agent(ctx, f.acme.ID, f.scout.ID); f.scout.Cap != 1_000_000 {
		t.Fatalf("Agent() = cap %d, want $1", f.scout.Cap)
	}
	task := f.assigned(t, "Look around", false, uuid.Nil)
	steps := []struct {
		name    string
		cap     *agents.USD
		wantCap agents.USD
	}{
		{name: "change it", cap: new(agents.USD(250_000)), wantCap: 250_000},
		{name: "a name alone leaves it", wantCap: 250_000},
		{name: "clear it", cap: new(agents.USD(0)), wantCap: 0},
	}
	for _, s := range steps {
		name := "Scout"
		a, err := f.a.UpdateAgent(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, agents.Change{Name: &name, Cap: s.cap})
		if err != nil || a.Cap != s.wantCap {
			t.Fatalf("%s: UpdateAgent() = cap %d, %v; want %d", s.name, a.Cap, err, s.wantCap)
		}
		if got, err := f.a.Task(ctx, f.acme.ID, task.Number); err != nil || got.Cap != s.wantCap {
			t.Errorf("%s: Task() = cap %d, %v; want %d", s.name, got.Cap, err, s.wantCap)
		}
	}
}

func TestRecordSpendStore(t *testing.T) {
	t.Parallel()
	f := newTaskPodFixture(t)
	ctx := context.Background()
	task := f.assigned(t, "Look around", false, uuid.Nil)
	f.claim(t, task.ID)
	if _, err := f.s.MarkRunning(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	// small-model's catalog entry names fresh input's price alone, which its cache reads and writes then cost too.
	catalogued(t, f.pool, listed("anthropic", "test-model", 3_000_000, 15_000_000), catalogModel("anthropic", "small-model", 1_000_000))
	first := uuid.New()
	steps := []struct {
		name  string
		task  uuid.UUID
		usage agents.Usage
		want  error
		spend agents.Spend
	}{
		{name: "a call", task: task.ID, usage: agents.Usage{ID: first, Model: "test-model", InputTokens: 100_000, OutputTokens: 10_000},
			spend: agents.Spend{Spent: 450_000, InputTokens: 100_000, OutputTokens: 10_000, Cap: 1_000_000}},
		{name: "a repeat counts once", task: task.ID, usage: agents.Usage{ID: first, Model: "test-model", InputTokens: 100_000, OutputTokens: 10_000},
			spend: agents.Spend{Spent: 450_000, InputTokens: 100_000, OutputTokens: 10_000, Cap: 1_000_000}},
		{name: "another model of the catalog, at its prices", task: task.ID, usage: agents.Usage{ID: uuid.New(), Model: "small-model", InputTokens: 50_000,
			CacheReadTokens: 20_000, CacheWriteTokens: 10_000},
			spend: agents.Spend{Spent: 500_000, InputTokens: 150_000, CacheReadTokens: 20_000, CacheWriteTokens: 10_000, OutputTokens: 10_000, Cap: 1_000_000}},
		{name: "a model the catalog lacks, at its agent's model's", task: task.ID, usage: agents.Usage{ID: uuid.New(), Model: "other-model", OutputTokens: 20_000},
			spend: agents.Spend{Spent: 800_000, InputTokens: 150_000, CacheReadTokens: 20_000, CacheWriteTokens: 10_000, OutputTokens: 30_000, Cap: 1_000_000}},
		{name: "the call that reaches the cap ends the task", task: task.ID, usage: agents.Usage{ID: uuid.New(), Model: "test-model", InputTokens: 70_000},
			spend: agents.Spend{Spent: 1_010_000, InputTokens: 220_000, CacheReadTokens: 20_000, CacheWriteTokens: 10_000, OutputTokens: 30_000, Cap: 1_000_000, Ended: true}},
		{name: "a call once it ended", task: task.ID, usage: agents.Usage{ID: uuid.New(), Model: "test-model", InputTokens: 1}, want: agents.ErrEnded},
		{name: "a task that isn't there", task: uuid.New(), usage: agents.Usage{ID: uuid.New(), Model: "test-model", InputTokens: 1}, want: orgs.ErrNotFound},
	}
	for _, s := range steps {
		got, err := f.a.RecordSpend(ctx, s.task, s.usage)
		if !errors.Is(err, s.want) || (err == nil && got != s.spend) {
			t.Fatalf("%s: RecordSpend() = %+v, %v; want %+v, %v", s.name, got, err, s.spend, s.want)
		}
	}
	ended, err := f.a.Task(ctx, f.acme.ID, task.Number)
	if err != nil || ended.State != agents.TaskFailed || ended.Reason != "It spent $1.01, reaching its cap of $1.00 a task." ||
		ended.Spent != 1_010_000 || ended.InputTokens != 220_000 || ended.CacheReadTokens != 20_000 || ended.CacheWriteTokens != 10_000 || ended.OutputTokens != 30_000 ||
		ended.Cap != 1_000_000 {
		t.Errorf("Task() = %+v, %v; want it failed at its cap, with what it spent", ended, err)
	}
	entries, err := f.a.Entries(ctx, task.ID, 0, 10)
	if err != nil || len(entries) == 0 {
		t.Fatalf("Entries() = %+v, %v", entries, err)
	}
	var change agents.StateChange
	last := entries[len(entries)-1]
	if err := json.Unmarshal(last.Body, &change); err != nil || last.Kind != agents.EntryState || change.State != agents.TaskFailed || change.Reason != ended.Reason {
		t.Errorf("the transcript ends %+v, want the failure", last)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'task.failed' AND subject_id = $1 AND actor_id = $2", task.ID, f.scout.ID); n != 1 {
		t.Errorf("task.failed events in Scout's name = %d, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM task_spend WHERE task_id = $1", task.ID); n != 4 {
		t.Errorf("calls recorded = %d, want 4", n)
	}
}
