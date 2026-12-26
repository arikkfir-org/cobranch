// Package stacktest gives the API adapters' tests the domain's services over a real database, migrated and seeded with
// the demo data, wired as the API servers wire them, with demo organization Acme and its repository website public: for
// the tests of what crosses every layer, such as what a visitor reads, which the database holds to public rows. The
// Git server's reads are an in-memory fake (codetest.Objects); its own tests read real repositories.
package stacktest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"gocloud.dev/blob/memblob"

	"cobranch.dev/db/migrations"
	"cobranch.dev/db/seeds"
	"cobranch.dev/internal/adapters/blob"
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

// ClusterSecretID is the ID that the stack's /cobranch.yaml gives target previews as the secret of its cluster.
var ClusterSecretID = uuid.MustParse("00000000-0000-7000-8000-00000000e001")

// settingsFile is the /cobranch.yaml at every branch tip the stack pushes: job build runs on every push, target
// production delivers main to the installation's own cluster, and target previews delivers the other branches PushCode
// pushes to the cluster of ClusterSecretID.
var settingsFile = `jobs:
  build:
    on: {push: }
    script: make
delivery:
  targets:
    production:
      branches: [main]
      namespace: ${repository}
      url: https://${repository}.example.com
    previews:
      branches: [feature, old, gone]
      clusterSecretID: ` + ClusterSecretID.String() + `
      namespace: ${repository}-${branch.slug}
  roots:
    - path: deploy
`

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
	renderer := markdown.New(nil, nil).WithReferences(postgres.NewReferenceStore(s.Pool))
	orgStore := postgres.NewOrgStore(s.Pool)
	authorizer := auth.NewAuthorizer(orgStore)
	changes := postgres.ListenChanges(ctx, s.Pool)
	s.Sessions = auth.NewService(postgres.NewAuthStore(s.Pool), nil, auth.Settings{})
	s.Orgs = orgs.NewService(orgStore, authorizer).WithNotifier(postgres.ListenOrganizations(ctx, s.Pool)).WithChanges(changes)
	s.Repos = repos.NewService(postgres.NewRepoStore(s.Pool), authorizer).WithNotifier(changes)
	s.Code = code.NewService(postgres.NewCodeStore(s.Pool), s.Objects, renderer, authorizer)
	s.Code.WithNotifier(changes)
	s.Code.WithRunLogs(archivedLogs{}, nil, 0)
	agentStore := postgres.NewAgentStore(s.Pool)
	s.Agents = agents.NewService(agentStore, authorizer).WithProviders(models.Providers()...).WithNotifier(changes).WithMarkdown(renderer)
	s.Artifacts = artifacts.NewService(postgres.NewArtifactStore(s.Pool), authorizer, renderer).WithNotifier(changes).WithFiles(blob.Files{Bucket: memblob.OpenBucket(nil)})
	s.Issues = issues.NewService(postgres.NewIssueStore(s.Pool), renderer, authorizer).WithAgents(s.Agents, agentStore).WithNotifier(changes).WithFiles(s.Artifacts)
	s.Repos.WithIssues(s.Issues)
	s.Chats = chats.NewService(postgres.NewChatStore(s.Pool), postgres.ListenChats(ctx, s.Pool), renderer, authorizer).WithLines(s.Code).WithAgents(s.Agents, agentStore)
	s.Secrets = secrets.NewService(postgres.NewSecretStore(s.Pool), authorizer, nil).WithNotifier(changes)
	s.Publication = publication.NewService(postgres.NewPublicationStore(s.Pool), authorizer).WithNotifier(changes)
	s.Mirrors = mirrors.NewService(postgres.NewMirrorStore(s.Pool), authorizer).WithChecks(s.Publication).WithNotifier(changes)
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

// Push records Olivia's push into repo of branches, each set to the commit its letter names and holding the stack's
// /cobranch.yaml, bringing those commits (each child of the one before), and lets the push worker process it, so that
// the repository's branches, commits, runs and deliveries read as a push made them.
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
	settings, err := code.ParseSettings([]byte(settingsFile))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	for name, letter := range branches {
		push.Updates = append(push.Updates, git.RefUpdate{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: SHA(letter)})
		push.Settings = append(push.Settings, git.TipSettings{Branch: name, Blob: SHA("9"), Settings: encoded})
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

// RunLog is what the log of each ended run's step main says, in the stack's archive of runs' logs.
const RunLog = "Built\n"

// archivedLogs is the stack's archive of runs' logs, which the object store keeps: every run logged RunLog from its one
// step, main.
type archivedLogs struct{}

// Read reads a run's logs, by container (code.ArchivedLogs).
func (archivedLogs) Read(context.Context, uuid.UUID, uuid.UUID) (map[string][]byte, error) {
	return map[string][]byte{"main": []byte(RunLog)}, nil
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
// Each push runs job build at each commit it sets a branch to and delivers each branch (Push), and PushCode ends each
// run still queued, with one step, main, whose log is RunLog. It returns the IDs of old and gone.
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
	s.Exec(t, `INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key)
		SELECT b.id, b.org_id, $1, 'hand', o.issue_key FROM branches b JOIN organizations o ON o.id = b.org_id
		WHERE b.repo_id = $2 AND b.name IN ('feature', 'old')`, LinkedIssue, Website)
	s.Exec(t, "UPDATE job_runs SET state = 'succeeded', started_at = queued_at, ended_at = queued_at WHERE state = 'queued'")
	s.Exec(t, `INSERT INTO job_run_steps (run_id, position, name, state, started_at, ended_at)
		SELECT id, 0, 'main', 'succeeded', started_at, ended_at FROM job_runs WHERE state = 'succeeded'`)
	return Archived{Old: s.archived(t, "old"), Gone: s.archived(t, "gone")}
}

// The reasons Cobranch writes of a run whose job may not read a repository's secret and of a delivery whose target may
// not read the organization's secret that holds its cluster's kubeconfig (FailOnSecrets), and what a visitor reads of
// the run's: no secret's name, nor the repository a grant may be made on.
const (
	RunReason        = `job build may not read repository website's secret "npm-token", which it takes as NPM_TOKEN: grant it Secret reader on the secret or on repository website`
	UnnamedRunReason = `job build may not read one of a repository's secrets, which it takes as NPM_TOKEN: grant it Secret reader on the secret or on its repository`
	DeliveryReason   = `target production may not read the organization's secret "prod-kubeconfig", which holds its cluster's kubeconfig: grant it Secret reader on the secret`
)

// FailOnSecrets fails website's run of build at main's commit, a, for RunReason, and main's delivery of it for
// DeliveryReason, with the job's and the target's annotations on a failed and saying so, capitalized, as the runner
// and the deliverer write them. It returns the run's and the delivery's numbers.
func (s *Stack) FailOnSecrets(t *testing.T) (run, delivery int64) {
	t.Helper()
	run, delivery = s.Run(t, Website, "a"), s.Delivery(t, Website, "main", "a")
	s.Exec(t, "UPDATE job_runs SET state = 'failed', reason = $1 WHERE repo_id = $2 AND number = $3", RunReason, Website, run)
	s.Exec(t, "UPDATE deliveries SET state = 'failed', reason = $1 WHERE repo_id = $2 AND number = $3", DeliveryReason, Website, delivery)
	s.Exec(t, `UPDATE annotations SET status = 'failed', summary = CASE WHEN name LIKE 'delivery/%' THEN $1 ELSE $2 END
		WHERE repo_id = $3 AND sha = $4`, Capitalized(DeliveryReason), Capitalized(RunReason), Website, SHA("a"))
	return run, delivery
}

// Capitalized is reason as an annotation's summary says it: starting with a capital letter.
func Capitalized(reason string) string {
	return strings.ToUpper(reason[:1]) + reason[1:]
}

// Agent makes an agent of the organization of repo, named name, with no model, and returns its ID.
func (s *Stack) Agent(t *testing.T, repo uuid.UUID, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	s.Exec(t, `INSERT INTO principals (id, kind, display_name, org_id) SELECT $1, 'agent', $2, org_id FROM repositories WHERE id = $3`, id, name, repo)
	s.Exec(t, `INSERT INTO agents (principal_id, org_id, name) SELECT $1, org_id, $2 FROM repositories WHERE id = $3`, id, name, repo)
	return id
}

// BranchThread starts a thread of Olivia's on the chat of repo's live branch, whose one message asks an agent of the
// organization's for a task there, with the chat's event, and returns the thread's ID and the message's.
func (s *Stack) BranchThread(t *testing.T, repo uuid.UUID, branch string) (thread, message uuid.UUID) {
	t.Helper()
	thread, message, task := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	agent := s.Agent(t, repo, "Critic "+thread.String()[24:])
	s.Exec(t, `INSERT INTO chat_threads (id, org_id, repo_id, branch_id, created_by)
		SELECT $1, org_id, repo_id, id, $2 FROM branches WHERE repo_id = $3 AND name = $4 AND archived_at IS NULL`, thread, Olivia, repo, branch)
	s.Exec(t, `INSERT INTO agent_tasks (id, org_id, number, agent_id, title, repo_id, branch_id, kind, thread_id, assigned_by)
		SELECT $1, t.org_id, 1000 + (SELECT count(*) FROM agent_tasks WHERE org_id = t.org_id), $4, 'Review it', t.repo_id, t.branch_id, 'chat', t.id, $2
		FROM chat_threads t WHERE t.id = $3`, task, Olivia, thread, agent)
	s.Exec(t, `INSERT INTO chat_messages (id, thread_id, org_id, author_id, body, asked_task_id)
		SELECT $1, id, org_id, $2, 'Review it, please', $3 FROM chat_threads WHERE id = $4`, message, Olivia, task, thread)
	s.Exec(t, `INSERT INTO events (actor_id, kind, subject_id, details, org_id)
		SELECT $1, 'chat.thread.started', branch_id, jsonb_build_object('thread', id, 'message', $2::uuid), org_id FROM chat_threads WHERE id = $3`,
		Olivia, message, thread)
	return thread, message
}

// Artifact makes an artifact of Olivia's attached to repo, with one version that an agent of the organization's wrote
// on a task, open to everyone when public is, and returns its ID.
func (s *Stack) Artifact(t *testing.T, repo uuid.UUID, title string, public bool) uuid.UUID {
	t.Helper()
	id, task := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	agent := s.Agent(t, repo, "Writer "+id.String()[24:])
	s.Exec(t, `INSERT INTO agent_tasks (id, org_id, number, agent_id, title, repo_id, assigned_by)
		SELECT $1, r.org_id, 1000 + (SELECT count(*) FROM agent_tasks WHERE org_id = r.org_id), $4, 'Write it', r.id, $2
		FROM repositories r WHERE r.id = $3`, task, Olivia, repo, agent)
	access := "none"
	if public {
		access = "view"
	}
	s.Exec(t, `INSERT INTO artifacts (id, org_id, repo_id, owner_id, title, kind, public_access, agent_id, task_id, created_by, updated_by)
		SELECT $1, t.org_id, t.repo_id, $2, $3, 'document', $4, t.agent_id, t.id, t.agent_id, t.agent_id FROM agent_tasks t WHERE t.id = $5`,
		id, Olivia, title, access, task)
	s.Exec(t, `INSERT INTO artifact_versions (artifact_id, number, id, media_type, body, author_id, task_id)
		SELECT id, 1, $2, 'text/markdown', '# '||title, agent_id, task_id FROM artifacts WHERE id = $1`, id, uuid.Must(uuid.NewV7()))
	return id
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

// Run is the number of the run of job build at the commit letter names in repo: one, whichever of the branches at the
// commit a push queued it for first.
func (s *Stack) Run(t *testing.T, repo uuid.UUID, letter string) int64 {
	t.Helper()
	return s.number(t, "SELECT number FROM job_runs WHERE repo_id = $1 AND sha = $2", repo, SHA(letter))
}

// Delivery is the number of the delivery of the commit letter names in repo, to branch's environment.
func (s *Stack) Delivery(t *testing.T, repo uuid.UUID, branch, letter string) int64 {
	t.Helper()
	return s.number(t, `SELECT d.number FROM deliveries d JOIN environments e ON e.id = d.environment_id
		WHERE d.repo_id = $1 AND e.branch = $2 AND d.sha = $3`, repo, branch, SHA(letter))
}

// Environment is the ID of repo's environment of branch.
func (s *Stack) Environment(t *testing.T, repo uuid.UUID, branch string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := s.Pool.QueryRow(t.Context(), "SELECT id FROM environments WHERE repo_id = $1 AND branch = $2", repo, branch).Scan(&id); err != nil {
		t.Fatalf("finding %s's environment of %s: %v", repo, branch, err)
	}
	return id
}

// number is the number that query finds with args, as the database's owner.
func (s *Stack) number(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := s.Pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s %v: %v", query, args, err)
	}
	return n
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
