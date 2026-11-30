// Package stacktest gives the API adapters' tests the domain's services over a real database, migrated and seeded with
// the demo data, wired as the API servers wire them, with demo organization Acme and its repository website public: for
// the tests of what crosses every layer, such as what a visitor reads, which the database holds to public rows. The
// Git server's reads are an in-memory fake (codetest.Objects); its own tests read real repositories.
package stacktest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/db/seeds"
	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/adapters/models"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/overview"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// The demo data's people, organizations and repositories (db/seeds), by the IDs its seeds give them. Olivia owns Acme;
// Max is a Member of Acme and owns Globex; Gwen is Acme's Guest; Nia belongs to neither.
var (
	Olivia   = uuid.MustParse("00000000-0000-7000-8000-00000000d001")
	Max      = uuid.MustParse("00000000-0000-7000-8000-00000000d002")
	Gwen     = uuid.MustParse("00000000-0000-7000-8000-00000000d003")
	Nia      = uuid.MustParse("00000000-0000-7000-8000-00000000d004")
	Acme     = uuid.MustParse("00000000-0000-7000-8000-00000000d101")
	Globex   = uuid.MustParse("00000000-0000-7000-8000-00000000d102")
	Website  = uuid.MustParse("00000000-0000-7000-8000-00000000d201")
	Handbook = uuid.MustParse("00000000-0000-7000-8000-00000000d202")
	Ledger   = uuid.MustParse("00000000-0000-7000-8000-00000000d203")
	// LinkedIssue is ACME-2, an issue of website's that PushCode links feature and old to.
	LinkedIssue = uuid.MustParse("00000000-0000-7000-8000-00000000d302")
)

// Stack is the domain's services over a seeded database of a test's own.
type Stack struct {
	Pool        *pgxpool.Pool
	Objects     *codetest.Objects
	Sessions    *auth.Service
	Orgs        *orgs.Service
	Repos       *repos.Service
	Code        *code.Service
	Issues      *issues.Service
	Chats       *chats.Service
	Agents      *agents.Service
	Secrets     *secrets.Service
	Mirrors     *mirrors.Service
	Publication *publication.Service
	Artifacts   *artifacts.Service
	Overview    *overview.Service
}

// New returns the services over a copy of the seeded database, with public access allowed and Acme and website
// public; handbook, Acme's other repository, and Globex stay private. Their live updates follow the database's
// notifications until the test ends. The package's TestMain runs its tests through postgrestest.Main.
func New(t *testing.T) *Stack {
	t.Helper()
	url := postgrestest.FromTemplate(t, "Cobranch's schema and seeds", migrate)
	pool, err := postgres.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &Stack{Pool: pool, Objects: codetest.NewObjects()}
	s.wire(t.Context())
	s.Exec(t, "UPDATE installation_settings SET public_access = 'allowed'")
	s.Exec(t, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant'), ($1, $4, 'repository', $5, 'grant')",
		auth.AnonymousID, auth.RoleVisitor, Acme, auth.RolePublicReader, Website)
	return s
}

// wire builds the services over the stack's pool, as the API servers build them.
func (s *Stack) wire(ctx context.Context) {
	renderer := markdown.New(nil, nil)
	orgStore := postgres.NewOrgStore(s.Pool)
	authorizer := auth.NewAuthorizer(orgStore)
	changes := postgres.ListenChanges(ctx, s.Pool)
	s.Sessions = auth.NewService(postgres.NewAuthStore(s.Pool), nil, auth.Settings{})
	s.Orgs = orgs.NewService(orgStore, authorizer).WithNotifier(postgres.ListenOrganizations(ctx, s.Pool)).WithChanges(changes)
	s.Repos = repos.NewService(postgres.NewRepoStore(s.Pool), authorizer).WithNotifier(changes)
	s.Code = code.NewService(postgres.NewCodeStore(s.Pool), s.Objects, renderer, authorizer)
	s.Code.WithNotifier(changes)
	agentStore := postgres.NewAgentStore(s.Pool)
	s.Agents = agents.NewService(agentStore, authorizer).WithProviders(models.Providers()...).WithNotifier(changes)
	s.Issues = issues.NewService(postgres.NewIssueStore(s.Pool), renderer, authorizer).WithAgents(s.Agents, agentStore).WithNotifier(changes)
	s.Chats = chats.NewService(postgres.NewChatStore(s.Pool), postgres.ListenChats(ctx, s.Pool), renderer, authorizer).WithAgents(s.Agents, agentStore)
	s.Secrets = secrets.NewService(postgres.NewSecretStore(s.Pool), authorizer, nil).WithNotifier(changes)
	s.Publication = publication.NewService(postgres.NewPublicationStore(s.Pool), authorizer).WithNotifier(changes)
	s.Mirrors = mirrors.NewService(postgres.NewMirrorStore(s.Pool), authorizer).WithChecks(s.Publication).WithNotifier(changes)
	s.Artifacts = artifacts.NewService(postgres.NewArtifactStore(s.Pool), authorizer, renderer).WithNotifier(changes)
	s.Overview = overview.NewService(postgres.NewOverviewStore(s.Pool), authorizer).WithNotifier(changes)
}

// migrate brings the database at url to Cobranch's schema, then adds the demo data.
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

// Exec runs statement with args as the database's owner, failing the test if it fails.
func (s *Stack) Exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(), statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// Token makes a personal token of user's that lists every permission a token may, and returns its secret.
func (s *Stack) Token(t *testing.T, user uuid.UUID) string {
	t.Helper()
	secret := auth.NewSecret(auth.PrefixPersonalToken)
	now := time.Now()
	if err := postgres.NewAuthStore(s.Pool).CreateToken(context.Background(), auth.Credential{
		ID: uuid.Must(uuid.NewV7()), Kind: auth.CredentialPersonalToken, PrincipalID: user, Hint: auth.Hint(secret), CreatedAt: now, CreatedBy: user,
		ExpiresAt: now.Add(time.Hour), Name: "test", Permissions: orgs.RolePermissions(), Issuer: "https://idp.example.com", Subject: user.String(),
	}, auth.Hash(secret)); err != nil {
		t.Fatal(err)
	}
	return secret
}

// SHA is a commit's SHA made of letter, which names it in the stack's pushes.
func SHA(letter string) string {
	return strings.Repeat(letter, 40)
}

// Push records Olivia's push into repo of branches, each set to the commit its letter names, bringing those commits
// (each child of the one before), and lets the push worker process it, so that the repository's branches and commits
// read as a push made them.
func (s *Stack) Push(t *testing.T, repo uuid.UUID, branches map[string]string, letters ...string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	push := git.Push{ID: uuid.Must(uuid.NewV7()), RepoID: repo, PusherID: Olivia, Transport: git.TransportHTTPS, ReceivedAt: now}
	parent := ""
	for _, letter := range letters {
		c := git.Commit{SHA: SHA(letter), Tree: SHA("f"), Message: "Change " + letter + "\n",
			Author:    git.Person{Name: "Ada Author", Email: "ada@example.com", At: now, Zone: "+0000"},
			Committer: git.Person{Name: "Olivia Owner", Email: "olivia@cobranch.example", At: now, Zone: "+0000"}}
		if parent != "" {
			c.Parents = []string{parent}
		}
		push.Commits, parent = append(push.Commits, c), c.SHA
	}
	for name, letter := range branches {
		push.Updates = append(push.Updates, git.RefUpdate{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: SHA(letter)})
	}
	s.record(t, push)
}

// Remove records Olivia's push into repo that removes branch, at the commit letter names, and lets the push worker
// process it, which archives the branch.
func (s *Stack) Remove(t *testing.T, repo uuid.UUID, branch, letter string) {
	t.Helper()
	s.record(t, git.Push{ID: uuid.Must(uuid.NewV7()), RepoID: repo, PusherID: Olivia, Transport: git.TransportHTTPS,
		ReceivedAt: time.Now().UTC().Truncate(time.Second),
		Updates:    []git.RefUpdate{{Name: "refs/heads/" + branch, Old: SHA(letter), New: git.ZeroSHA}}})
}

// Archived are the IDs of website's archived branches that PushCode leaves: old, whose head a live branch reaches, and
// gone, whose head none does.
type Archived struct {
	Old, Gone uuid.UUID
}

// PushCode gives each repository's main a commit of its own, website's feature a commit ahead of its main and old,
// archived, where feature is, and website's gone, archived, at a commit that no live ref reaches, as a deleted branch
// leaves one, which the Git server's fake doesn't hold either: its internal call answers a visitor so for such a commit.
// The fake holds every repository's objects alike, so its branches name website's commits: handbook's and ledger's
// reads stop at their repositories, before any reaches it. Feature and old work on LinkedIssue, linked by hand.
// PushCode returns the IDs of old and gone.
func (s *Stack) PushCode(t *testing.T) Archived {
	t.Helper()
	s.Push(t, Website, map[string]string{"main": "a", "feature": "b", "old": "b"}, "a", "b")
	s.Push(t, Handbook, map[string]string{"main": "c"}, "c")
	s.Push(t, Ledger, map[string]string{"main": "d"}, "d")
	s.Push(t, Website, map[string]string{"gone": "e"}, "e")
	for _, letter := range []string{"a", "b", "c", "d"} {
		s.Objects.Commit(SHA(letter), map[string]string{"README.md": "# Read me " + letter + "\n"})
		s.Objects.History(SHA(letter), []code.LogEntry{{SHA: SHA(letter)}})
	}
	s.Objects.Refs["main"], s.Objects.Refs["feature"] = SHA("a"), SHA("b")
	s.Remove(t, Website, "old", "b")
	s.Remove(t, Website, "gone", "e")
	s.Exec(t, `INSERT INTO branch_issues (branch_id, org_id, issue_id, link_method)
		SELECT id, org_id, $1, 'hand' FROM branches WHERE repo_id = $2 AND name IN ('feature', 'old')`, LinkedIssue, Website)
	return Archived{Old: s.archived(t, "old"), Gone: s.archived(t, "gone")}
}

// archived is the ID of website's archived branch name.
func (s *Stack) archived(t *testing.T, name string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := s.Pool.QueryRow(t.Context(), "SELECT id FROM branches WHERE repo_id = $1 AND name = $2 AND archived_at IS NOT NULL", Website, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// record records push and lets the push worker process every push recorded.
func (s *Stack) record(t *testing.T, push git.Push) {
	t.Helper()
	ctx := context.Background()
	store := postgres.NewGitStore(s.Pool)
	if err := store.Record(ctx, push); err != nil {
		t.Fatal(err)
	}
	for {
		id, err := store.Process(ctx, git.RetryAfter)
		if err != nil {
			t.Fatal(err)
		}
		if id == uuid.Nil {
			return
		}
	}
}
