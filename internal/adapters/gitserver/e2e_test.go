package gitserver_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"
	gocloudblob "gocloud.dev/blob"

	"cobranch.dev/db/migrations"
	"cobranch.dev/db/seeds"
	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// hookEnv marks the test binary's run as a push's hook.
const hookEnv = "COBRANCH_TEST_GIT_HOOK"

// quickExit is the variable that stops the test binary, when built with -race, sleeping a second as it exits (the race
// detector's atexit_sleep_ms) each time it runs as a push's hook or Git's SSH client: seven in eight of a push's time.
const quickExit = "GORACE=atexit_sleep_ms=0"

// TestMain runs the test binary as a push's pre-receive hook when the Git server's hook script runs it, as the
// cobranch binary runs as git-hook, and as Git's SSH client when a test's core.sshCommand runs it.
func TestMain(m *testing.M) {
	if dir := os.Getenv(sshClientEnv); dir != "" {
		os.Exit(runSSHClient(dir, os.Args[1:]))
	}
	if os.Getenv(hookEnv) == "1" {
		os.Exit(gitserver.RunHook(context.Background(), gitserver.HookEnv{
			URL: os.Getenv(gitserver.HookURLEnv), Token: os.Getenv(gitserver.HookTokenEnv), Quarantine: os.Getenv("GIT_QUARANTINE_PATH"),
			ObjectDirectory: os.Getenv("GIT_OBJECT_DIRECTORY"), Alternates: os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES"),
		}, os.Stdin, os.Stderr))
	}
	os.Exit(postgrestest.Main(m))
}

// The seeds' principals and repositories the tests use: Olivia maintains Acme's website, Gwen reads it, and Max alone
// reaches Globex's ledger.
var (
	olivia  = uuid.MustParse("00000000-0000-7000-8000-00000000d001")
	gwen    = uuid.MustParse("00000000-0000-7000-8000-00000000d003")
	website = uuid.MustParse("00000000-0000-7000-8000-00000000d201")
)

// stack is a Git server in process over a database with the seeds and an object store, and the push worker's
// processing, which a test runs when it wants it.
type stack struct {
	t *testing.T
	// databaseURL is the database's URL, which pool connects to.
	databaseURL string
	pool        *pgxpool.Pool
	bucket      *gocloudblob.Bucket
	// bucketDir is the directory that holds the objects of a file:// store, empty for the database's.
	bucketDir string
	base      string
	store     git.Store
	// record, when set, stands between the Git server's domain and its store's Record.
	record func(ctx context.Context, push git.Push, next git.Store) error
	// quotas, when set, hold the pushes of the servers served after to their organizations' Git data limits.
	quotas git.Quotas
	// meter, when set, makes the metrics of the Git servers the stack starts from then on.
	meter metric.MeterProvider
}

// The object stores a stack's packs may live in: the database's large objects, the default, or a directory.
const (
	inDatabase = "the database"
	inFiles    = "files"
)

// newStack returns a stack whose packs live in the database, as an installation's do by default.
func newStack(t *testing.T) *stack {
	t.Helper()
	return newStackIn(t, inDatabase)
}

// newStackIn returns a stack whose packs live in store, inDatabase or inFiles.
func newStackIn(t *testing.T, store string) *stack {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("these tests drive the git CLI, which isn't installed")
	}
	databaseURL := postgrestest.FromTemplate(t, "Cobranch's schema and seeds", migrate)
	pool := connect(t, databaseURL)
	s := &stack{t: t, databaseURL: databaseURL, pool: pool, store: postgres.NewGitStore(pool)}
	url := ""
	if store == inFiles {
		s.bucketDir = t.TempDir()
		url = "file://" + s.bucketDir
	}
	s.bucket = openStore(t, url, pool)
	s.base = s.serve(t.TempDir())
	return s
}

// connect returns a pool connected to the database at databaseURL, closed when the test ends.
func connect(t *testing.T, databaseURL string) *pgxpool.Pool {
	t.Helper()
	pool, err := postgres.Connect(context.Background(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// openStore opens the object store url names, the database's when it is empty, closed when the test ends.
func openStore(t *testing.T, url string, pool *pgxpool.Pool) *gocloudblob.Bucket {
	t.Helper()
	bucket, err := blob.Open(context.Background(), url, pool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bucket.Close() })
	return bucket
}

// migrate brings the database at url to the schema and adds the seeds.
func migrate(ctx context.Context, url string) error {
	pool, err := postgres.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", url, err)
	}
	defer pool.Close()
	schema, err := postgres.NewSchema(pool, migrations.FS, migrations.Go...)
	if err != nil {
		return fmt.Errorf("reading the schema's migrations: %w", err)
	}
	defer func() { _ = schema.Close() }() // holds nothing once migrated
	demo, err := postgres.NewSeeds(pool, seeds.Go...)
	if err != nil {
		return fmt.Errorf("reading the seeds: %w", err)
	}
	defer func() { _ = demo.Close() }() // holds nothing once seeded
	if err := schema.Migrate(ctx); err != nil {
		return fmt.Errorf("migrating: %w", err)
	}
	if err := demo.Migrate(ctx); err != nil {
		return fmt.Errorf("seeding: %w", err)
	}
	return nil
}

// serve starts a Git server with its own cache in dataDir, and returns its URL.
func (s *stack) serve(dataDir string) string {
	s.t.Helper()
	server := httptest.NewServer(s.server(dataDir).Handler())
	s.t.Cleanup(server.Close)
	return server.URL
}

// server prepares a Git server with its own cache in dataDir.
func (s *stack) server(dataDir string) *gitserver.Server {
	s.t.Helper()
	self, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	orgStore := postgres.NewOrgStore(s.pool)
	domain := git.NewService(hookedStore{s})
	if s.quotas != nil {
		domain.WithQuotas(s.quotas)
	}
	srv, err := gitserver.New(context.Background(), gitserver.Config{DataDir: dataDir, CacheSize: 1 << 30, MaxPushSize: 1 << 30, Hook: []string{"env", hookEnv + "=1", quickExit, self}, Meter: s.meter},
		auth.NewService(postgres.NewAuthStore(s.pool), nil, auth.Settings{}), orgs.NewService(orgStore, auth.NewAuthorizer(orgStore)),
		repos.NewService(postgres.NewRepoStore(s.pool), auth.NewAuthorizer(orgStore)),
		domain, domain, publication.NewGuard(secrets.NewService(postgres.NewSecretStore(s.pool), auth.NewAuthorizer(orgStore), authtest.Sealer{})), s.bucket)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// hookedStore is the stack's store, with its record hook in front of Record.
type hookedStore struct{ s *stack }

func (h hookedStore) Snapshot(ctx context.Context, repoID uuid.UUID) (git.Snapshot, error) {
	snapshot, err := h.s.store.Snapshot(ctx, repoID)
	if err != nil {
		return snapshot, fmt.Errorf("the store's snapshot: %w", err)
	}
	return snapshot, nil
}

func (h hookedStore) Record(ctx context.Context, push git.Push) error {
	record := func(ctx context.Context, push git.Push, next git.Store) error { return next.Record(ctx, push) }
	if h.s.record != nil {
		record = h.s.record
	}
	if err := record(ctx, push, h.s.store); err != nil {
		return fmt.Errorf("the store's record: %w", err)
	}
	return nil
}

func (h hookedStore) Process(ctx context.Context, retry func(attempts int) time.Duration) (uuid.UUID, error) {
	id, err := h.s.store.Process(ctx, retry)
	if err != nil {
		return id, fmt.Errorf("the store's process: %w", err)
	}
	return id, nil
}

// process runs the push worker's processing until no push waits.
func (s *stack) process() {
	s.t.Helper()
	domain := git.NewService(s.store)
	for {
		processed, err := domain.Process(context.Background())
		if err != nil {
			s.t.Fatal(err)
		}
		if !processed {
			return
		}
	}
}

// token makes a personal token of user's holding permissions, and returns its secret.
func (s *stack) token(user uuid.UUID, permissions ...string) string {
	s.t.Helper()
	if len(permissions) == 0 {
		permissions = auth.DefaultTokenPermissions
	}
	secret := auth.NewSecret(auth.PrefixPersonalToken)
	now := time.Now()
	if err := postgres.NewAuthStore(s.pool).CreateToken(context.Background(), auth.Credential{
		ID: uuid.Must(uuid.NewV7()), Kind: auth.CredentialPersonalToken, PrincipalID: user, Hint: auth.Hint(secret), CreatedAt: now, CreatedBy: user,
		ExpiresAt: now.Add(time.Hour), Name: "test", Permissions: permissions, Issuer: "https://idp.example.com", Subject: user.String(),
	}, auth.Hash(secret)); err != nil {
		s.t.Fatal(err)
	}
	return secret
}

// url is the Git URL of path on the stack's server, with secret as the password.
func (s *stack) url(base, secret, path string) string {
	u, err := url.Parse(base + "/" + path)
	if err != nil {
		s.t.Fatal(err)
	}
	if secret != "" {
		u.User = url.UserPassword("git", secret)
	}
	return u.String()
}

// gitCmd runs the git CLI in dir as a client would, isolated from the machine's configuration, and returns its
// combined output and error.
func gitCmd(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	return gitCmdAt(t, dir, "2026-10-31T12:30:00+02:00", args...)
}

// gitCmdAt is gitCmd with the committer's clock reading committed, so a test can make a commit whose clock ran ahead
// of its children's.
func gitCmdAt(t *testing.T, dir, committed string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Ada Author", "GIT_AUTHOR_EMAIL=Ada@Example.com", "GIT_COMMITTER_NAME=Olivia Owner", "GIT_COMMITTER_EMAIL=olivia@cobranch.example",
		"GIT_AUTHOR_DATE=2026-10-31T12:00:00+02:00", "GIT_COMMITTER_DATE="+committed)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// mustGit runs gitCmd and fails the test when git fails.
func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitCmd(t, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// clone clones repoURL into a new directory and returns it.
func clone(t *testing.T, repoURL string) string {
	t.Helper()
	parent := t.TempDir()
	mustGit(t, parent, "clone", "-q", repoURL, "repo")
	dir := filepath.Join(parent, "repo")
	mustGit(t, dir, "config", "user.useConfigOnly", "false")
	return dir
}

// commit writes file with content in dir and commits it.
func commit(t *testing.T, dir, file, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", file)
	mustGit(t, dir, "commit", "-q", "-m", "Add "+file)
	return strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

// query returns one value a query of the stack's database reads.
func query[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) T {
	t.Helper()
	var v T
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func TestStatusCodes(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	reader, narrow := s.token(gwen), s.token(olivia, "repo.read")
	tests := []struct {
		name, secret, path string
		bearer             bool
		want               int
	}{
		{name: "no credential", path: "acme/website.git/info/refs?service=git-upload-pack", want: http.StatusUnauthorized},
		{name: "a credential that acts as nobody", secret: auth.NewSecret(auth.PrefixPersonalToken), path: "acme/website.git/info/refs?service=git-upload-pack", want: http.StatusUnauthorized},
		{name: "a session's token", secret: auth.NewSecret(auth.PrefixSession), path: "acme/website.git/info/refs?service=git-upload-pack", want: http.StatusUnauthorized},
		{name: "a reader fetches", secret: reader, path: "acme/website.git/info/refs?service=git-upload-pack", want: http.StatusOK},
		{name: "as a bearer token", secret: reader, bearer: true, path: "acme/website/info/refs?service=git-upload-pack", want: http.StatusOK},
		{name: "a reader pushes", secret: reader, path: "acme/website.git/info/refs?service=git-receive-pack", want: http.StatusForbidden},
		{name: "a token that only reads pushes", secret: narrow, path: "acme/website.git/info/refs?service=git-receive-pack", want: http.StatusForbidden},
		{name: "a repository the token can't read", secret: reader, path: "globex/ledger.git/info/refs?service=git-upload-pack", want: http.StatusNotFound},
		{name: "a repository that isn't there", secret: reader, path: "acme/nothing.git/info/refs?service=git-upload-pack", want: http.StatusNotFound},
		{name: "the dumb protocol", secret: reader, path: "acme/website.git/info/refs", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, s.base+"/"+tt.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tt.bearer:
				req.Header.Set("Authorization", "Bearer "+tt.secret)
			case tt.secret != "":
				req.SetBasicAuth("anyone", tt.secret)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want == http.StatusUnauthorized && !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic ") {
				t.Errorf("WWW-Authenticate = %q, want a Basic challenge", resp.Header.Get("WWW-Authenticate"))
			}
		})
	}
}
