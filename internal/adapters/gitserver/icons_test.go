package gitserver_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
)

// TestRepositoryIcons checks that a Git server picks a repository's icon from its README as main moves, with its
// organization's default model: the folder before the organization has one, the model's pick once it does, and the
// folder again once the README is gone.
func TestRepositoryIcons(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	srv := s.server(t.TempDir())
	smart := httptest.NewServer(srv.Handler())
	t.Cleanup(smart.Close)
	secretID := uuid.New()
	model := &pickingModel{answer: "rocket"}
	icons := code.NewService(postgres.NewCodeStore(s.pool), nil, nil, nil).WithIcons(srv, staticKeys{secretID: "sk-test"}, model)
	orgID := query[uuid.UUID](t, s.pool, "SELECT org_id FROM repositories WHERE id = $1", website)
	dir := clone(t, s.websiteURL(smart.URL, olivia))
	steps := []struct {
		name      string
		files     map[string]string
		removed   []string
		sql       string
		wantFound string // sha's place taken by "HEAD"
		wantAsks  int
	}{
		{name: "a README before the organization has a default model", files: map[string]string{"README.md": "# Website\n\nThe launch site.\n"},
			wantFound: "HEAD  ", wantAsks: 0},
		{name: "a default model set", sql: `
			INSERT INTO secrets (id, org_id, name, sealed_value) VALUES ($2, $1, 'DEEPSEEK', 'sealed');
			INSERT INTO model_providers (org_id, provider, secret_id) VALUES ($1, 'deepseek', $2);
			INSERT INTO model_catalog (provider, model, input_price, output_price, prices)
				VALUES ('deepseek', 'flash', 3, 15, '{"input_cost_per_token": 3e-06, "output_cost_per_token": 1.5e-05}')
				ON CONFLICT (provider, model) DO UPDATE SET prices = EXCLUDED.prices, listed = true;
			UPDATE organizations SET default_provider = 'deepseek', default_model = 'flash' WHERE id = $1`,
			wantFound: "HEAD rocket deepseek/flash", wantAsks: 1},
		{name: "a commit that keeps the README", files: map[string]string{"index.html": "<h1>Website</h1>\n"},
			wantFound: "HEAD rocket deepseek/flash", wantAsks: 1},
		{name: "the README gone", removed: []string{"README.md"}, wantFound: "HEAD  ", wantAsks: 1},
	}
	for _, step := range steps {
		if step.sql != "" {
			execStatements(t, s.pool, step.sql, orgID, secretID)
		} else {
			commitToMain(t, dir, step.name, step.files, step.removed)
		}
		if err := icons.RefreshIcons(t.Context()); err != nil {
			t.Fatalf("%s: RefreshIcons() = %v", step.name, err)
		}
		head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
		got := query[string](t, s.pool, "SELECT sha || ' ' || icon || ' ' || picked_by FROM repository_icons WHERE repo_id = $1", website)
		if want := strings.Replace(step.wantFound, "HEAD", head, 1); got != want {
			t.Errorf("%s: found %q, want %q", step.name, got, want)
		}
		if asks := model.count(); asks != step.wantAsks {
			t.Errorf("%s: asked the model %d times in all, want %d", step.name, asks, step.wantAsks)
		}
	}
	if spent := query[int64](t, s.pool, "SELECT coalesce(sum(cost), 0)::bigint FROM icon_spend WHERE repo_id = $1", website); spent != 3150 {
		t.Errorf("recorded %d spent, want 3150 for the one pick", spent)
	}
}

// execStatements runs each of sql's statements, split at semicolons, each with the arguments it names: orgID as $1
// and secretID as $2.
func execStatements(t *testing.T, pool *pgxpool.Pool, sql string, orgID, secretID uuid.UUID) {
	t.Helper()
	for _, stmt := range strings.Split(sql, ";") {
		args := []any{orgID, secretID}
		switch {
		case !strings.Contains(stmt, "$1"):
			args = nil
		case !strings.Contains(stmt, "$2"):
			args = args[:1]
		}
		if _, err := pool.Exec(t.Context(), stmt, args...); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// commitToMain commits files and the removal of removed in the clone at dir, with message, and pushes it to main.
func commitToMain(t *testing.T, dir, message string, files map[string]string, removed []string) {
	t.Helper()
	for name, content := range files {
		write(t, dir, name, content)
	}
	if len(removed) > 0 {
		mustGit(t, dir, append([]string{"rm", "-q"}, removed...)...)
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "-m", message)
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
}

// staticKeys opens the secrets it holds (code.SecretOpener).
type staticKeys map[uuid.UUID]string

func (k staticKeys) Open(_ context.Context, id uuid.UUID) ([]byte, error) {
	v, ok := k[id]
	if !ok {
		return nil, errors.New("no such secret")
	}
	return []byte(v), nil
}

// pickingModel answers answer to every question, having read 1000 tokens and written 10, and counts the questions
// (code.ModelAsker).
type pickingModel struct {
	mu     sync.Mutex
	answer string
	asks   int
}

func (m *pickingModel) Ask(_ context.Context, _, model string, _ []byte, _, _ string) (string, agents.Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asks++
	return m.answer, agents.Usage{Model: model, InputTokens: 1000, OutputTokens: 10}, nil
}

func (m *pickingModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asks
}

// TestRunIcons checks that RunIcons works out the icons at once and again on each wake, until its context ends.
func TestRunIcons(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	refreshes := &countedIcons{}
	wake := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		gitserver.RunIcons(ctx, refreshes, wake, time.Hour)
	}()
	wake <- struct{}{}
	wake <- struct{}{} // taken only once the first wake's pass started
	cancel()
	<-done
	if got := refreshes.count(); got != 3 {
		t.Errorf("RunIcons made %d passes, want 3: one at once and one for each wake", got)
	}
}

// countedIcons counts the passes asked of it.
type countedIcons struct {
	mu     sync.Mutex
	passes int
}

func (c *countedIcons) RefreshIcons(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.passes++
	return nil
}

func (c *countedIcons) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.passes
}
