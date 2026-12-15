package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
)

// TestOAuthAdministerMigration checks that rolling migration 00124 back ends the grants of apps that run the
// installation, their tokens and their codes with them, keeps the others, and that migrating up again admits them
// again.
func TestOAuthAdministerMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	person := uuid.New()
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Alice')", person)
	grant := func(access string) uuid.UUID {
		id := uuid.New()
		exec(ctx, t, pool, `INSERT INTO oauth_grants (id, principal_id, client_id, client_name, redirect_uri, access, resource, created_at)
			VALUES ($1, $2, 'https://app.example.com/client.json', 'Claude', 'https://app.example.com/callback', $3, 'https://cobranch.example.com/mcp', now())`,
			id, person, access)
		exec(ctx, t, pool, "INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at) VALUES ($1, $2, 'access', now() + interval '1 hour')",
			[]byte(id.String()), id)
		return id
	}
	code := func(access string) {
		exec(ctx, t, pool, `INSERT INTO oauth_authorizations (request_hash, client_id, client_name, redirect_uri, state, code_challenge, resource,
			expires_at, principal_id, access, code_hash) VALUES ($1, 'https://app.example.com/client.json', 'Claude',
			'https://app.example.com/callback', 'xyz', 'challenge', 'https://cobranch.example.com/mcp', now() + interval '1 minute', $2, $3, $1)`,
			[]byte(uuid.NewString()), person, access)
	}
	writer, administrator := grant("write"), grant("administer")
	code("read")
	code("administer")

	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 123); err != nil {
		t.Fatalf("rolling 00124 back = %v", err)
	}
	for _, c := range []struct {
		query string
		args  []any
		want  int
	}{
		{"SELECT count(*) FROM oauth_grants WHERE id = $1", []any{writer}, 1},
		{"SELECT count(*) FROM oauth_grants WHERE id = $1", []any{administrator}, 0},
		{"SELECT count(*) FROM oauth_tokens WHERE grant_id = $1", []any{writer}, 1},
		{"SELECT count(*) FROM oauth_tokens WHERE grant_id = $1", []any{administrator}, 0},
		{"SELECT count(*) FROM oauth_authorizations WHERE access = $1", []any{"read"}, 1},
		{"SELECT count(*) FROM oauth_authorizations WHERE access = $1", []any{"administer"}, 0},
	} {
		if n := count(t, pool, c.query, c.args...); n != c.want {
			t.Errorf("after the roll back, %s %v = %d, want %d", c.query, c.args, n, c.want)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE oauth_grants SET access = 'administer' WHERE id = $1", writer); err == nil {
		t.Error("rolled back, a grant may run the installation")
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	exec(ctx, t, pool, "UPDATE oauth_grants SET access = 'administer' WHERE id = $1", writer)
}
