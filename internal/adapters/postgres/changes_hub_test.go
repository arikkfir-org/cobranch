package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

func TestChangesHub(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// change changes what Settings · Models shows of Acme through the stores, key being the secret that holds
		// anthropic's key.
		change func(ctx context.Context, t *testing.T, f *agentFixture, key uuid.UUID)
	}{
		{name: "a provider connected", change: func(ctx context.Context, t *testing.T, f *agentFixture, key uuid.UUID) {
			if _, _, err := f.a.SetModelProvider(ctx, f.olivia, f.acme.ID, "openai", key, agents.NoVersion); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the default model set", change: func(ctx context.Context, t *testing.T, f *agentFixture, _ uuid.UUID) {
			if _, err := f.a.SetDefaultModel(ctx, f.olivia, f.acme.ID, "anthropic", "a-model", true, agents.AtVersion(agents.AnyVersion)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "an agent put on a model", change: func(ctx context.Context, t *testing.T, f *agentFixture, _ uuid.UUID) {
			if _, err := f.a.SetModel(ctx, f.olivia, f.acme.ID, f.scout.ID, f.scout.Version, "anthropic", "a-model"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the provider's secret deleted", change: func(ctx context.Context, t *testing.T, f *agentFixture, key uuid.UUID) {
			if err := NewSecretStore(f.pool).Delete(ctx, f.olivia, key, secrets.AnyVersion); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "the provider removed", change: func(ctx context.Context, t *testing.T, f *agentFixture, _ uuid.UUID) {
			if err := f.a.RemoveModelProvider(ctx, f.olivia, f.acme.ID, "anthropic", agents.AnyVersion); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hearChangeOf(t, tt.change)
		})
	}
}

// hearChangeOf connects anthropic to Acme with a secret of its own, with the catalog listing its a-model, watches Acme and another
// organization on a hub of the fixture's database, makes change, and checks that it wakes Acme's watcher alone.
func hearChangeOf(t *testing.T, change func(ctx context.Context, t *testing.T, f *agentFixture, key uuid.UUID)) {
	t.Helper()
	f := newAgentFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := f.addSecret(t, uuid.Nil, "anthropic-key")
	if _, _, err := f.a.SetModelProvider(ctx, f.olivia, f.acme.ID, "anthropic", key, agents.NoVersion); err != nil {
		t.Fatal(err)
	}
	catalogued(t, f.pool, listed("anthropic", "a-model", 3_000_000, 15_000_000))
	hub := ListenChanges(ctx, f.pool)
	acme, stopAcme := hub.Watch(f.acme.ID)
	defer stopAcme()
	other, stopOther := hub.Watch(uuid.New())
	defer stopOther()
	// Every watcher wakes once the hub starts to listen.
	for _, wake := range []<-chan struct{}{acme, other} {
		select {
		case <-wake:
		case <-time.After(10 * time.Second):
			t.Fatal("no wake once the hub listened")
		}
	}
	change(ctx, t, f, key)
	select {
	case <-acme:
	case <-time.After(10 * time.Second):
		t.Fatal("the change didn't wake the organization's watcher")
	}
	select {
	case <-other:
		t.Error("a change of Acme's woke another organization's watcher")
	case <-time.After(200 * time.Millisecond):
	}
}

// settingsChange changes what Acme's Settings show through the stores, and answers what it should wake: Acme, and a
// repository it names.
type settingsChange struct {
	name   string
	change func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID
}

// settingsChanges are a change to each table that Settings' lists show.
func settingsChanges() []settingsChange {
	return []settingsChange{
		{name: "someone invited", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			inv := orgs.Invitation{ID: uuid.New(), OrgID: f.acme.ID, Email: "nia@example.com", RoleID: auth.RoleGuest, InvitedBy: f.olivia,
				State: orgs.StatePending, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
			must(t, f.s.Invite(ctx, f.olivia, inv))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "someone asks to join", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			req := orgs.JoinRequest{ID: uuid.New(), OrgID: f.acme.ID, UserID: f.nia, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
			must(t, f.s.Request(ctx, f.nia, req))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "a member leaves", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			must(t, f.s.Leave(ctx, f.max, f.acme.ID, f.max, now))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "a role granted", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			must(t, f.s.GrantRole(ctx, f.olivia, f.acme.ID, f.max, auth.RoleOwner))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "a custom role created", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			release := orgs.Role{ID: uuid.New(), Name: "Release manager", Permissions: []string{"org.view", "org.read"}, OrgID: f.acme.ID}
			must(t, f.s.CreateRole(ctx, f.olivia, release))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "an API key made", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			token := auth.NewSecret(auth.PrefixAPIKey)
			key := orgs.APIKey{ID: uuid.New(), OrgID: f.acme.ID, Name: "Release", CreatedBy: f.olivia, CreatedAt: now, Roles: []orgs.Role{{ID: auth.RoleMember}}}
			must(t, f.s.CreateAPIKey(ctx, f.olivia, key, orgs.Secret{ID: uuid.New(), Hint: auth.Hint(token), CreatedAt: now}, auth.Hash(token)))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "an API key used", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			auths := NewAuthStore(f.pool)
			cred, _, err := auths.Credential(ctx, f.hash)
			must(t, err)
			must(t, auths.TouchCredential(ctx, cred.ID, cred.Kind, now.Add(time.Minute)))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "an API key deleted", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			must(t, f.s.DeleteAPIKey(ctx, f.olivia, f.acme.ID, f.key.ID))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "access to a repository granted", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			must(t, f.r.Grant(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper))
			return []uuid.UUID{f.acme.ID, f.website.ID}
		}},
		{name: "access to a secret granted", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			must(t, NewSecretStore(f.pool).Grant(ctx, f.olivia, f.npm, f.max))
			return []uuid.UUID{f.acme.ID}
		}},
	}
}

// pageChanges are changes to what an organization's live pages show, which wake its watchers.
func pageChanges() []settingsChange {
	return []settingsChange{
		{name: "a repository created", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			docs := repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "docs", Name: "x", ObjectFormat: "sha1", CreatedBy: f.olivia, CreatedAt: now}
			must(t, f.r.Create(ctx, f.olivia, docs, 0))
			return []uuid.UUID{f.acme.ID}
		}},
		{name: "a repository's Git data grown", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			_, err := f.pool.Exec(ctx, "INSERT INTO packs (repo_id, org_id, name, upload_id, size, object_count) VALUES ($1, $2, 'pack-1', $3, 10, 1)",
				f.website.ID, f.acme.ID, uuid.New())
			must(t, err)
			return []uuid.UUID{f.acme.ID, f.website.ID}
		}},
		{name: "an issue created", change: func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID {
			_, err := NewIssueStore(f.pool).Create(ctx, f.olivia, issues.Issue{ID: v7(), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: "Safari", Status: issues.StatusTodo,
				CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now, Version: 1})
			must(t, err)
			return []uuid.UUID{f.acme.ID, f.website.ID}
		}},
	}
}

func TestOrganizationPagesChangesHub(t *testing.T) {
	t.Parallel()
	for _, tt := range pageChanges() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hearSettingsChange(t, tt.change)
		})
	}
}

// TestOrganizationPagesNotify checks that each table whose rows the organization's live pages show notifies its
// organization when a row changes, as the tables Settings · Models shows do, and each whose rows a repository's pages
// show its repository too.
func TestOrganizationPagesNotify(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	rows, err := f.pool.Query(context.Background(), `SELECT c.relname, pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		WHERE t.tgname = 'notify_changes' AND NOT t.tgisinternal`)
	must(t, err)
	defs := map[string]string{}
	for rows.Next() {
		var table, def string
		must(t, rows.Scan(&table, &def))
		defs[table] = def
	}
	must(t, rows.Err())
	const org, repo = "notify_changes('org_id')", "notify_changes('org_id', 'repo_id')"
	for table, want := range map[string]string{"repositories": org, "branches": repo, "annotations": repo, "pushes": repo, "reviews": repo,
		"issues": org, "issue_artifacts": org, "branch_issues": "notify_branch_issue_changes()", "agent_tasks": org, "task_spend": org, "job_runs": repo, "deliveries": repo, "artifacts": org,
		"packs": repo, "run_artifacts": "notify_run_artifact_changes()", "organization_limits": org, "environments": repo, "publication_checks": org, "publication_changes": repo} {
		def := defs[table]
		if !strings.Contains(def, "AFTER INSERT OR DELETE OR UPDATE") || !strings.Contains(def, want) {
			t.Errorf("table %s's trigger notify_changes = %q; want one after every change, %s", table, def, want)
		}
	}
}

// TestBranchIssuesNotify checks that linking a branch to an issue, or unlinking it, names the branch's repository as
// well as its organization, since a branch's page shows the issue its branch works on.
func TestBranchIssuesNotify(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	branch, issue := uuid.New(), uuid.New()
	_, err := f.pool.Exec(context.Background(), `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at)
		VALUES ($1, $2, $3, 'fix', $4, now(), now())`, branch, f.acme.ID, f.website.ID, strings.Repeat("a", 40))
	must(t, err)
	_, err = f.pool.Exec(context.Background(), "INSERT INTO issues (id, org_id, repo_id, number, title) VALUES ($1, $2, $3, 1, 'Fix it')", issue, f.acme.ID, f.website.ID)
	must(t, err)
	// The steps share the branch: the link the first makes, the second removes.
	for _, step := range []struct {
		name string
		sql  string
	}{
		{"a branch linked", "INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) " +
			"VALUES ($1, $2, $3, 'hand', (SELECT issue_key FROM organizations WHERE id = $2))"},
		{"a link's verb changed", "UPDATE branch_issues SET verb = 'part-of' WHERE branch_id = $1 AND org_id = $2 AND issue_id = $3"},
		{"a branch unlinked", "DELETE FROM branch_issues WHERE branch_id = $1 AND org_id = $2 AND issue_id = $3"},
	} {
		t.Run(step.name, func(t *testing.T) {
			hearNotified(t, f, step.sql, []any{branch, f.acme.ID, issue}, f.acme.ID, f.website.ID)
		})
	}
}

// TestEnvironmentObjectsNotify checks that a change to an object an environment holds, which carries neither, names
// the environment's organization and repository: an object's health moves without its environment's while a rollout
// runs.
func TestEnvironmentObjectsNotify(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	target, env := uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'target', 'production', $2)", []any{target, f.acme.ID}},
		{"INSERT INTO delivery_targets (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'production')", []any{target, f.acme.ID, f.website.ID}},
		{"INSERT INTO environments (id, org_id, repo_id, target_id, branch, namespace, service_account) VALUES ($1, $2, $3, $4, 'main', 'website', 'website')", []any{env, f.acme.ID, f.website.ID, target}},
		{`INSERT INTO environment_objects (environment_id, position, api_group, version, kind, namespace, name, uid)
			VALUES ($1, 0, 'apps', 'v1', 'Deployment', 'website', 'web', 'u1')`, []any{env}},
	} {
		_, err := f.pool.Exec(context.Background(), q.sql, q.args...)
		must(t, err)
	}
	hearNotified(t, f, "UPDATE environment_objects SET health = 'healthy', readiness = '1/1' WHERE environment_id = $1", []any{env}, f.acme.ID, f.website.ID)
}

// hearNotified listens on channel cobranch_changes, runs the change sql makes with args, and checks that the channel then
// names each of want, or fails after a few seconds.
func hearNotified(t *testing.T, f *repoFixture, sql string, args []any, want ...uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	conn, err := f.pool.Acquire(ctx)
	must(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "LISTEN cobranch_changes")
	must(t, err)
	_, err = f.pool.Exec(ctx, sql, args...)
	must(t, err)
	heard := map[string]bool{}
	waiting, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, id := range want {
		for !heard[id.String()] {
			n, err := conn.Conn().WaitForNotification(waiting)
			if err != nil {
				t.Fatalf("heard %v, then %v; want %v", heard, err, want)
			}
			heard[n.Payload] = true
		}
	}
}

func TestSettingsChangesHub(t *testing.T) {
	t.Parallel()
	for _, tt := range settingsChanges() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			hearSettingsChange(t, tt.change)
		})
	}
}

// settingsFixture is repoFixture with Acme's API key Deploy, its secret's hash, and Acme's own secret npm.
type settingsFixture struct {
	*repoFixture
	key  orgs.APIKey
	hash []byte
	npm  secrets.Secret
}

// hearSettingsChange makes Acme's API key Deploy and secret npm, watches Acme, its repository website and another
// organization on a hub of the fixture's database, makes change, and checks that it wakes the watchers of what it
// names and no other.
func hearSettingsChange(t *testing.T, change func(ctx context.Context, t *testing.T, f *settingsFixture) []uuid.UUID) {
	t.Helper()
	f := &settingsFixture{repoFixture: newRepoFixture(t)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.key, f.hash = deployKey(t, f.orgFixture)
	var err error
	if f.npm, err = NewSecretStore(f.pool).Create(ctx, f.olivia, secrets.Secret{ID: uuid.New(), OrgID: f.acme.ID, Name: "npm"}, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	hub := ListenChanges(ctx, f.pool)
	watched := map[uuid.UUID]<-chan struct{}{}
	for _, id := range []uuid.UUID{f.acme.ID, f.website.ID, uuid.New()} {
		wake, stop := hub.Watch(id)
		defer stop()
		watched[id] = wake
	}
	// Every watcher wakes once the hub starts to listen.
	for _, wake := range watched {
		select {
		case <-wake:
		case <-time.After(10 * time.Second):
			t.Fatal("no wake once the hub listened")
		}
	}
	woken := change(ctx, t, f)
	for _, id := range woken {
		select {
		case <-watched[id]:
		case <-time.After(10 * time.Second):
			t.Fatalf("the change didn't wake the watcher of %s", id)
		}
	}
	for id, wake := range watched {
		if slices.Contains(woken, id) {
			continue
		}
		select {
		case <-wake:
			t.Errorf("the change woke the watcher of %s, which it doesn't name", id)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// TestConnectedAppsNotify checks that letting an app act, its use and the end of its access wake the watchers of the
// organizations its grant acts in, so that Settings · Connected apps shows a new app, when an app last acted and drops
// an app whose access ended: every organization of its person's for a grant that reaches them all, the ones it names
// otherwise, and no other.
func TestConnectedAppsNotify(t *testing.T) {
	t.Parallel()
	every := func(*orgFixture) []uuid.UUID { return nil }
	acme := func(f *orgFixture) []uuid.UUID { return []uuid.UUID{f.acme.ID} }
	elsewhere := func(*orgFixture) []uuid.UUID { return []uuid.UUID{uuid.New()} }
	made := func(ctx context.Context, t *testing.T, s *AuthStore, f *orgFixture, _ auth.OAuthGrant, reach func(*orgFixture) []uuid.UUID) {
		tradedGrant(ctx, t, s, f.max, reach(f), nil)
	}
	used := func(ctx context.Context, t *testing.T, s *AuthStore, _ *orgFixture, grant auth.OAuthGrant, _ func(*orgFixture) []uuid.UUID) {
		must(t, s.TouchCredential(ctx, grant.ID, auth.CredentialOAuth, now.Add(time.Minute)))
	}
	ended := func(ctx context.Context, t *testing.T, s *AuthStore, f *orgFixture, grant auth.OAuthGrant, _ func(*orgFixture) []uuid.UUID) {
		must(t, s.EndOAuthGrant(ctx, f.max, grant.ID))
	}
	tests := []struct {
		name     string
		reach    func(*orgFixture) []uuid.UUID
		change   func(ctx context.Context, t *testing.T, s *AuthStore, f *orgFixture, grant auth.OAuthGrant, reach func(*orgFixture) []uuid.UUID)
		wantWake bool
	}{
		{name: "let act in every organization of a member's", reach: every, change: made, wantWake: true},
		{name: "let act in the organization", reach: acme, change: made, wantWake: true},
		{name: "let act only elsewhere", reach: elsewhere, change: made},
		{name: "used, in every organization", reach: every, change: used, wantWake: true},
		{name: "used, in the organization", reach: acme, change: used, wantWake: true},
		{name: "used, only elsewhere", reach: elsewhere, change: used},
		{name: "ended, in every organization", reach: every, change: ended, wantWake: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			s := NewAuthStore(f.pool)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// The grant that the change uses or ends, made before the hub listens; a change that makes one makes its own.
			grant := tradedGrant(ctx, t, s, f.max, tt.reach(f), nil)
			wake := watchAcme(ctx, t, f)
			tt.change(ctx, t, s, f, grant, tt.reach)
			if woken := wokenWithin(wake, tt.wantWake); woken != tt.wantWake {
				t.Errorf("the change woke Acme's watcher: %t, want %t", woken, tt.wantWake)
			}
		})
	}
}

// watchAcme watches Acme on a hub of the fixture's database until ctx ends, once the hub listens.
func watchAcme(ctx context.Context, t *testing.T, f *orgFixture) <-chan struct{} {
	t.Helper()
	wake, stop := ListenChanges(ctx, f.pool).Watch(f.acme.ID)
	t.Cleanup(stop)
	select {
	case <-wake:
	case <-time.After(10 * time.Second):
		t.Fatal("no wake once the hub listened")
	}
	return wake
}

// wokenWithin reports whether wake wakes within ten seconds when one is wanted, or within 200ms when none is.
func wokenWithin(wake <-chan struct{}, wanted bool) bool {
	wait := 200 * time.Millisecond
	if wanted {
		wait = 10 * time.Second
	}
	select {
	case <-wake:
		return true
	case <-time.After(wait):
		return false
	}
}
