package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"cobranch.dev/db/migrations"
	"cobranch.dev/db/seeds"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// TestOrgStoreCreateMakesNoAgent checks that an organization is created without agents, whoever creates it: Cobranch
// ships no reviewer, so nothing reviews until the organization defines one.
func TestOrgStoreCreateMakesNoAgent(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	ctx := context.Background()
	globex := orgs.Organization{ID: uuid.New(), Slug: "globex", Name: "Globex", MembershipRoleID: auth.RoleMember, CreatedAt: now}
	if err := f.s.CreateFor(ctx, f.olivia, f.nia, globex); err != nil {
		t.Fatal(err)
	}
	if list, err := NewAgentStore(f.pool).Agents(ctx, globex.ID); err != nil || len(list) != 0 {
		t.Errorf("Agents() = %+v, %v; want none", list, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'agent.created' AND org_id = $1", globex.ID); n != 0 {
		t.Errorf("agent.created events of the new organization = %d, want none", n)
	}
}

// TestReviewerMigrationMakesReviewers checks that migration 00040 gives every organization already there its AI
// reviewer, under a name none of its agents has, and that rolling it back takes the reviewers away and keeps the
// agents people made.
func TestReviewerMigrationMakesReviewers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	schema := newSchema(t, pool, migrationsBefore(t, "00040"))
	if err := schema.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// Migration 00116 makes the reviewers ordinary agents; this test is of what they were before it.
	upgraded := newSchema(t, pool, migrationsBefore(t, "00116"))
	tests := []struct {
		name   string
		agents []string
		want   string
	}{
		{name: "an organization without agents", want: "AI reviewer"},
		{name: "an organization with agents of other names", agents: []string{"Scout"}, want: "AI reviewer"},
		{name: "an organization whose agent has the name", agents: []string{"ai REVIEWER"}, want: "AI reviewer 2"},
		{name: "an organization whose agents have the next names too", agents: []string{"AI reviewer", "AI reviewer 2"}, want: "AI reviewer 3"},
	}
	orgIDs := make([]uuid.UUID, len(tests))
	for i, tt := range tests {
		orgIDs[i] = insertOrganizationWithAgents(ctx, t, pool, tt.agents)
	}
	if err := upgraded.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var name string
			if err := pool.QueryRow(ctx, "SELECT a.name FROM agents a JOIN grants g ON g.principal_id = a.principal_id AND g.role_id = $2 AND g.scope = 'organization' AND g.scope_id = a.org_id "+
				"WHERE a.org_id = $1 AND a.built_in AND a.purpose = 'review' AND a.created_by IS NULL", orgIDs[i], auth.RoleOrgAutomation).Scan(&name); err != nil || name != tt.want {
				t.Errorf("the AI reviewer = %q, %v; want %q holding Automation", name, err, tt.want)
			}
		})
	}
	if _, err := upgraded.provider.DownTo(ctx, 39); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, "SELECT count(*) FROM principals WHERE kind = 'agent'"); n != 4 {
		t.Errorf("%d agents after rolling back, want the 4 people made", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM roles WHERE id = $1", auth.RoleOrgAutomation); n != 0 {
		t.Errorf("%d roles of Automation at an organization after rolling back, want none", n)
	}
}

// TestReviewerMigrationRollsBack checks that rolling migration 00040 back leaves nobody who held Automation at an
// organization outside it: whoever held it alone there holds Member, the organization's members join as Member, and
// its pending invitations to Automation invite to Member.
func TestReviewerMigrationRollsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	full := newSchema(t, pool, migrations.FS, migrations.Go...)
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	exec(ctx, t, pool, "UPDATE organizations SET membership_role_id = $2 WHERE id = $1", org, auth.RoleOrgAutomation)
	tests := []struct {
		name  string
		roles []uuid.UUID
		want  []uuid.UUID
	}{
		{name: "a member who joined as Automation", roles: []uuid.UUID{auth.RoleOrgAutomation}, want: []uuid.UUID{auth.RoleMember}},
		{name: "a Guest who also held Automation", roles: []uuid.UUID{auth.RoleGuest, auth.RoleOrgAutomation}, want: []uuid.UUID{auth.RoleGuest}},
		{name: "a member who never held it", roles: []uuid.UUID{auth.RoleGuest}, want: []uuid.UUID{auth.RoleGuest}},
	}
	users := make([]uuid.UUID, len(tests))
	for i, tt := range tests {
		users[i] = uuid.New()
		exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'x')", users[i])
		exec(ctx, t, pool, "INSERT INTO memberships (org_id, user_id) VALUES ($1, $2)", org, users[i])
		for _, role := range tt.roles {
			exec(ctx, t, pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant')", users[i], role, org)
		}
	}
	for _, state := range []string{"pending", "declined"} {
		exec(ctx, t, pool, "INSERT INTO invitations (id, org_id, email, role_id, invited_by, state, expires_at) VALUES ($1, $2, $3, $4, $5, $6, now() + interval '1 day')",
			uuid.New(), org, state+"@example.com", auth.RoleOrgAutomation, users[0], state)
	}
	if _, err := full.provider.DownTo(ctx, 39); err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := pool.Query(ctx, "SELECT role_id FROM grants WHERE principal_id = $1 AND scope = 'organization' AND scope_id = $2 ORDER BY role_id", users[i], org)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("roles after rolling back = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	if n := count(t, pool, "SELECT count(*) FROM organizations WHERE id = $1 AND membership_role_id = $2", org, auth.RoleMember); n != 1 {
		t.Errorf("the organization's membership role isn't Member after rolling back")
	}
	if n := count(t, pool, "SELECT count(*) FROM invitations WHERE org_id = $1 AND (state = 'pending') = (role_id = $2)", org, auth.RoleMember); n != 2 {
		t.Errorf("%d invitations as expected after rolling back, want the pending one to Member and the declined one as it was", n)
	}
}

// exec runs statement on pool's database, or fails the test.
func exec(ctx context.Context, t *testing.T, pool *pgxpool.Pool, statement string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(ctx, statement, args...); err != nil {
		t.Fatal(err)
	}
}

// insertOrganizationWithAgents inserts an organization with an agent of each of names, as migration 00032 keeps them,
// and returns its ID.
func insertOrganizationWithAgents(ctx context.Context, t *testing.T, pool *pgxpool.Pool, names []string) uuid.UUID {
	t.Helper()
	org := uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO organizations (id, slug, name, membership_role_id) VALUES ($1, $2, 'x', $3)", org, "org-"+org.String()[:8], auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		id := uuid.New()
		if _, err := pool.Exec(ctx, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', $2, $3)", id, name, org); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO agents (principal_id, org_id, name) VALUES ($1, $2, $3)", id, org, name); err != nil {
			t.Fatal(err)
		}
	}
	return org
}

// insertRepository inserts repository website of org, and answers its ID.
func insertRepository(ctx context.Context, t *testing.T, pool *pgxpool.Pool, org uuid.UUID) uuid.UUID {
	t.Helper()
	repo := uuid.New()
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	return repo
}

// TestAgentStoreAssignReview checks that a task carries the commit it works at, and that a review task names a branch
// and its head, or isn't recorded.
func TestAgentStoreAssignReview(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	ctx := context.Background()
	reviewer := f.created(t, "Critic")
	tests := []struct {
		name     string
		kind     string
		onBranch bool
		sha      string
		wantErr  bool
	}{
		{name: "a review of the branch's head", kind: agents.KindReview, onBranch: true, sha: f.feature.Head},
		{name: "a review without a head", kind: agents.KindReview, onBranch: true, wantErr: true},
		{name: "a review of no branch", kind: agents.KindReview, sha: f.feature.Head, wantErr: true},
		{name: "a review of something but a commit", kind: agents.KindReview, onBranch: true, sha: "main", wantErr: true},
		{name: "an assigned task at a commit", kind: agents.KindAssigned, onBranch: true, sha: f.feature.Head},
		{name: "an assigned task at none", kind: agents.KindAssigned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := agents.Task{ID: v7(), OrgID: f.acme.ID, Agent: agents.Principal{ID: reviewer.ID}, Kind: tt.kind,
				AssignedBy: &agents.Principal{ID: reviewer.ID}, Title: "Review", SHA: tt.sha}
			if tt.onBranch {
				task.RepoID, task.BranchID = f.website.ID, f.feature.BranchID
			}
			got, err := f.a.Assign(ctx, reviewer.ID, task)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Assign() = %v, want an error %t", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got.SHA != tt.sha || got.Kind != tt.kind || !got.ByCobranch() {
				t.Errorf("Assign() = %+v, want a task of Cobranch's of kind %s at %q", got, tt.kind, tt.sha)
			}
			if read, err := f.a.Task(ctx, f.acme.ID, got.Number); err != nil || read.SHA != tt.sha {
				t.Errorf("Task() = %+v, %v; want it at %q", read, err, tt.sha)
			}
		})
	}
}

// TestReviewerSeed checks that seed 12 gives the demo organizations no reviewer any more: none on a fresh demo
// installation, and on a demo installation upgraded in place the agents migration 00040 made, which migration 00116
// makes ordinary agents.
func TestReviewerSeed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		upgraded bool
		want     int
	}{
		{name: "a fresh demo installation"},
		{name: "a demo installation upgraded in place", upgraded: true, want: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := testDatabase(t)
			if tt.upgraded {
				if err := newSchema(t, pool, migrationsBefore(t, "00040")).Migrate(context.Background()); err != nil {
					t.Fatal(err)
				}
				// Seeds 8 and later write the issues' status, a column of a later migration. They run on the whole schema.
				seed(t, pool, slices.DeleteFunc(slices.Clone(seeds.Go), func(m *goose.Migration) bool { return m.Version >= 8 }))
			}
			if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			seed(t, pool, seeds.Go)
			if n := count(t, pool, "SELECT count(*) FROM agents WHERE built_in OR purpose IS NOT NULL"); n != 0 {
				t.Errorf("built-in agents = %d, want none", n)
			}
			if n := count(t, pool, "SELECT count(*) FROM agents WHERE name = 'AI reviewer'"); n != tt.want {
				t.Errorf("agents named AI reviewer = %d, want %d", n, tt.want)
			}
		})
	}
}

// TestReviewTasksMigrationMakesMissingReviewers checks that migration 00044 gives an organization that servers on older
// code created without a reviewer its reviewer, and leaves one that has its reviewer alone.
func TestReviewTasksMigrationMakesMissingReviewers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	schema := newSchema(t, pool, migrationsBefore(t, "00044"))
	if err := schema.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	without := insertOrganizationWithAgents(ctx, t, pool, []string{"Scout"})
	with := insertOrganizationWithAgents(ctx, t, pool, nil)
	exec(ctx, t, pool, `WITH p AS (INSERT INTO principals (id, kind, display_name, org_id) VALUES (uuidv7(), 'agent', 'Critic', $1) RETURNING id)
		INSERT INTO agents (principal_id, org_id, name, built_in, purpose) SELECT id, $1, 'Critic', true, 'review' FROM p`, with)
	if err := newSchema(t, pool, migrationsBefore(t, "00116")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		orgID uuid.UUID
		want  string
	}{{name: "an organization without its reviewer", orgID: without, want: "AI reviewer"}, {name: "one with its reviewer", orgID: with, want: "Critic"}} {
		var names []string
		rows, err := pool.Query(ctx, "SELECT name FROM agents WHERE org_id = $1 AND purpose = 'review'", tt.orgID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(names) != 1 || names[0] != tt.want {
			t.Errorf("%s: reviewers = %q, want %q", tt.name, names, tt.want)
		}
	}
}

// TestReviewAgentsMigration checks that migration 00116 makes each organization's built-in reviewer an ordinary agent,
// clearing only the description Cobranch gave it, drops the stored requirement of its approval, and works out again
// the statuses whose checks held its approval or a change request.
func TestReviewAgentsMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	org, other, repo := builtInReviewers(ctx, t, pool)
	upToDate := `{"kind": "up_to_date", "met": true}`
	tests := []struct {
		name, status, checks string
		ahead                int
		wantStatus           string
		wantChecks           string
	}{
		{name: "held by the reviewer's approval alone", status: "blocked", ahead: 1, checks: `[{"kind": "ai", "ai": "unreviewed", "met": false}, ` + upToDate + `]`,
			wantStatus: "ready", wantChecks: `[` + upToDate + `]`},
		{name: "approvals waiting for its task", status: "processing", ahead: 1,
			checks:     `[{"kind": "approvals", "required": 1, "ai": "queued", "met": false}, ` + upToDate + `]`,
			wantStatus: "processing", wantChecks: `[{"kind": "approvals", "required": 1, "reviewer": "queued", "met": false}, ` + upToDate + `]`},
		{name: "a change request", status: "blocked", ahead: 1,
			checks:     `[{"kind": "approvals", "count": 1, "required": 1, "met": true}, {"kind": "changes_requested", "name": "Dana", "met": false}, ` + upToDate + `]`,
			wantStatus: "ready", wantChecks: `[{"kind": "approvals", "count": 1, "required": 1, "met": true}, ` + upToDate + `]`},
		{name: "behind its base too", status: "blocked", ahead: 1, checks: `[{"kind": "ai", "met": false}, {"kind": "up_to_date", "count": 2, "met": false}]`,
			wantStatus: "blocked", wantChecks: `[{"kind": "up_to_date", "count": 2, "met": false}]`},
		{name: "with nothing to merge", status: "processing", checks: `[{"kind": "ai", "ai": "running", "met": false}, ` + upToDate + `]`,
			wantStatus: "empty", wantChecks: `[` + upToDate + `]`},
		{name: "without its checks", status: "blocked", ahead: 1, checks: `[{"kind": "up_to_date", "count": 1, "met": false}]`,
			wantStatus: "blocked", wantChecks: `[{"kind": "up_to_date", "count": 1, "met": false}]`},
	}
	ids := make([]uuid.UUID, len(tests))
	for i, tt := range tests {
		ids[i] = uuid.New()
		exec(ctx, t, pool, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, base, ahead, behind, status, checks)
			VALUES ($1, $2, $3, $4, $5, now(), now(), 'main', $6, 0, $7, $8)`, ids[i], org, repo, fmt.Sprintf("b%d", i), strings.Repeat("c", 40), tt.ahead, tt.status, tt.checks)
	}
	// Up to 00116 alone: 00143 retires up_to_date, which these statuses still hold.
	if err := newSchema(t, pool, migrationsBefore(t, "00117")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var status string
			var same bool
			if err := pool.QueryRow(ctx, "SELECT status, checks = $2::jsonb FROM branches WHERE id = $1", ids[i], tt.wantChecks).Scan(&status, &same); err != nil {
				t.Fatal(err)
			}
			if status != tt.wantStatus || !same {
				t.Errorf("status = %s, checks as wanted %t; want %s with %s", status, same, tt.wantStatus, tt.wantChecks)
			}
		})
	}
	if n := count(t, pool, "SELECT count(*) FROM agents WHERE built_in OR purpose IS NOT NULL"); n != 0 {
		t.Errorf("built-in agents = %d, want none", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM agents WHERE (org_id = $1 AND description = '') OR (org_id = $2 AND description = 'Our reviewer.')", org, other); n != 2 {
		t.Errorf("agents with their descriptions as wanted = %d, want 2", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM merge_requirements WHERE requires_ai_review"); n != 0 {
		t.Errorf("requirements of the reviewer's approval = %d, want none", n)
	}
}

func TestReviewAgentsMigrationRequiredReviewers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	org, other, repo := builtInReviewers(ctx, t, pool)
	otherRepo := uuid.New()
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'api', 'api')", otherRepo, other)
	exec(ctx, t, pool, `INSERT INTO org_reviewers (id, org_id, agent_id, required)
		SELECT uuidv7(), org_id, principal_id, org_id = $1 FROM agents WHERE org_id IN ($1, $2)`, org, other)
	tests := []struct {
		name, status  string
		orgID, repoID uuid.UUID
		archived      bool
		wantStatus    string
	}{
		{name: "Ready, of an organization with a required reviewer", status: "ready", orgID: org, repoID: repo, wantStatus: "processing"},
		{name: "Blocked, of an organization with a required reviewer", status: "blocked", orgID: org, repoID: repo, wantStatus: "blocked"},
		{name: "archived Ready, of an organization with a required reviewer", status: "ready", orgID: org, repoID: repo, archived: true,
			wantStatus: "ready"},
		{name: "Ready, of an organization whose reviewers aren't required", status: "ready", orgID: other, repoID: otherRepo, wantStatus: "ready"},
	}
	ids := make([]uuid.UUID, len(tests))
	for i, tt := range tests {
		ids[i] = uuid.New()
		exec(ctx, t, pool, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, base, ahead, behind, status, checks, archived_at, archive_cause)
			VALUES ($1, $2, $3, $4, $5, now(), now(), 'main', 1, 0, $6, '[]', CASE WHEN $7 THEN now() END, CASE WHEN $7 THEN 'request' END)`,
			ids[i], tt.orgID, tt.repoID, fmt.Sprintf("b%d", i), strings.Repeat("c", 40), tt.status, tt.archived)
	}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for i, tt := range tests {
		var status string
		if err := pool.QueryRow(ctx, "SELECT status FROM branches WHERE id = $1", ids[i]).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != tt.wantStatus {
			t.Errorf("%s: status = %s, want %s", tt.name, status, tt.wantStatus)
		}
	}
}

// builtInReviewers migrates pool to before migration 00116 and gives two organizations their built-in reviewers: the
// organization of repository website, whose reviewer keeps the description Cobranch gave it and whose main requires
// its approval, and another, whose reviewer's description was changed. It returns both organizations and the repository.
func builtInReviewers(ctx context.Context, t *testing.T, pool *pgxpool.Pool) (org, other, repo uuid.UUID) {
	t.Helper()
	if err := newSchema(t, pool, migrationsBefore(t, "00116")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	repo = insertRepositories(ctx, t, pool, map[string][]string{"website": {"website"}})["website"]
	if err := pool.QueryRow(ctx, "SELECT org_id FROM repositories WHERE id = $1", repo).Scan(&org); err != nil {
		t.Fatal(err)
	}
	other = insertOrganizationWithAgents(ctx, t, pool, []string{"Critic"})
	exec(ctx, t, pool, `WITH p AS (INSERT INTO principals (id, kind, display_name, org_id) VALUES (uuidv7(), 'agent', 'AI reviewer', $1) RETURNING id)
		INSERT INTO agents (principal_id, org_id, name, description, built_in, purpose)
		SELECT id, $1, 'AI reviewer', 'Reviews every push of a branch, as main''s /cobranch-review.yaml says, once it has a model.', true, 'review' FROM p`, org)
	exec(ctx, t, pool, "UPDATE agents SET built_in = true, purpose = 'review', description = 'Our reviewer.' WHERE org_id = $1", other)
	exec(ctx, t, pool, `INSERT INTO merge_requirements (repo_id, branch, org_id, annotations, linear_history, approvals, requires_ai_review)
		VALUES ($1, 'main', $2, '{}', false, 1, true)`, repo, org)
	return org, other, repo
}
