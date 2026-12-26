package postgres

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// visitorRole is the role a visitor's pinned query runs as.
const visitorRole = "cobranch_public"

// The built-in roles that make an organization and a repository public when Anonymous holds them (00094).
var (
	roleVisitor      = uuid.MustParse("00000000-0000-7000-8000-000000000205")
	rolePublicReader = uuid.MustParse("00000000-0000-7000-8000-000000000310")
)

// visitorsFixtureSQL is the function that writes a repository's rows for the visitors' tests.
//
//go:embed testdata/visitors.sql
var visitorsFixtureSQL string

// visitorsFixture is a seeded database where the installation allows public access and Globex is public, with its
// repository ledger public beside vault, private, and Acme private though Anonymous holds Public reader on its
// website: each repository holds a row of every table visitors read.
type visitorsFixture struct {
	pool                   *pgxpool.Pool
	db                     *DB
	acme, globex           uuid.UUID
	ledger, vault, website uuid.UUID
}

func newVisitorsFixture(t *testing.T) *visitorsFixture {
	t.Helper()
	ctx := context.Background()
	f := &visitorsFixture{pool: isolatedDatabase(t), vault: uuid.New()}
	f.db = newDB(f.pool)
	if err := f.pool.QueryRow(ctx, `SELECT a.id, g.id, l.id, w.id FROM organizations a, organizations g, repositories l, repositories w
		WHERE a.slug = 'acme' AND g.slug = 'globex' AND l.org_id = g.id AND l.slug = 'ledger' AND w.org_id = a.id AND w.slug = 'website'`).
		Scan(&f.acme, &f.globex, &f.ledger, &f.website); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'vault', 'Vault')`, f.vault, f.globex)
	f.exec(t, `INSERT INTO repository_slugs (org_id, slug, repo_id) VALUES ($1, 'vault', $2)`, f.globex, f.vault)
	f.exec(t, visitorsFixtureSQL)
	f.exec(t, `SELECT visitors_fixture($1, $2, 1), visitors_fixture($1, $3, 2), visitors_fixture($4, $5, 3)`,
		f.globex, f.ledger, f.vault, f.acme, f.website)
	f.allow(t, "allowed")
	f.grant(t, roleVisitor, "organization", f.globex)
	f.grant(t, rolePublicReader, "repository", f.ledger)
	f.grant(t, rolePublicReader, "repository", f.website)
	return f
}

// exec runs sql as the role Cobranch connects as, which no policy binds.
func (f *visitorsFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// allow sets the installation's public access to access, allowed or forbidden.
func (f *visitorsFixture) allow(t *testing.T, access string) {
	t.Helper()
	f.exec(t, `UPDATE installation_settings SET public_access = $1`, access)
}

// grant grants Anonymous role at scope scopeID.
func (f *visitorsFixture) grant(t *testing.T, role uuid.UUID, scope string, scopeID uuid.UUID) {
	t.Helper()
	f.exec(t, `INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, $3, $4, 'grant')`,
		auth.AnonymousID, role, scope, scopeID)
}

// visible counts the rows of table a visitor reads in org, or returns PostgreSQL's code for refusing to.
func (f *visitorsFixture) visible(ctx context.Context, org uuid.UUID, table string) (int, string) {
	var n int
	err := scopedConn{f.db.In(org)}.QueryRow(auth.AsVisitor(ctx), "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&n)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return 0, pgErr.Code
	}
	if err != nil {
		return 0, err.Error()
	}
	return n, ""
}

// tablesVisitorsRead lists the tables cobranch_public may read, and tablesClosedToVisitors those whose policy public
// admits nothing.
func tablesVisitorsRead(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	return tableNames(t, pool, `SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
		AND has_table_privilege('`+visitorRole+`', oid, 'SELECT') ORDER BY 1`)
}

func tablesClosedToVisitors(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	return tableNames(t, pool, `SELECT tablename FROM pg_policies WHERE schemaname = 'public' AND policyname = 'public' AND qual = 'false' ORDER BY 1`)
}

func tableNames(t *testing.T, pool *pgxpool.Pool, query string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// TestEveryTableSaysWhetherVisitorsReadIt checks that every table has policy public for cobranch_public, either one
// that admits nothing, on a table the role has no privilege on, or one that admits what visitors read, on a table
// with row-level security that the role may only SELECT from, pinned to the organization when its rows have one: a
// migration that adds a table without SELECT open_to_visitors('<table>') or close_to_visitors('<table>') fails here.
func TestEveryTableSaysWhetherVisitorsReadIt(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	tables := tableNames(t, pool, `SELECT relname FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p')
		AND relname <> 'goose_db_version' ORDER BY 1`)
	open := 0
	for _, table := range tables {
		var secured, orgOwned bool
		var using string
		var privileges []string
		err := pool.QueryRow(context.Background(), `SELECT c.relrowsecurity, p.qual,
				EXISTS (SELECT FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'org_id' AND NOT a.attisdropped),
				ARRAY(SELECT x FROM unnest('{SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER}'::text[]) x
					WHERE has_table_privilege('`+visitorRole+`', c.oid, x))
			FROM pg_class c JOIN pg_policies p ON p.schemaname = 'public' AND p.tablename = c.relname
			WHERE c.relnamespace = 'public'::regnamespace AND c.relname = $1 AND p.policyname = 'public'
				AND p.cmd = 'SELECT' AND p.roles::text[] = '{`+visitorRole+`}'`, table).Scan(&secured, &using, &orgOwned, &privileges)
		if errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("table %s doesn't say whether visitors read it: its migration must end with SELECT open_to_visitors('%s') or close_to_visitors('%s')",
				table, table, table)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case using == "false":
			if len(privileges) != 0 {
				t.Errorf("table %s is closed to visitors, yet %s may %v it", table, visitorRole, privileges)
			}
		case !secured || !slices.Equal(privileges, []string{"SELECT"}):
			t.Errorf("table %s is open to visitors with row-level security on = %t and privileges %v, want on and SELECT alone",
				table, secured, privileges)
		case orgOwned && !strings.Contains(using, "current_org()"):
			t.Errorf("table %s carries org_id, yet its policy public doesn't pin the organization: %s", table, using)
		default:
			open++
		}
	}
	if open < 20 {
		t.Errorf("%d tables are open to visitors, want the twenty and more that the public pages read", open)
	}
}

// TestVisitorRoleOnlyReads checks what cobranch_public is: a role that can't sign in, is bound by every policy, borrows
// no other role's privileges, holds nothing but SELECT on tables, nor gets any on tables a migration creates later, and
// calls no function that writes as the tables' owner.
func TestVisitorRoleOnlyReads(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	checks := []struct {
		name  string
		query string
	}{
		{"signs in, bypasses policies or is a superuser", `SELECT count(*) FROM pg_roles WHERE rolname = $1 AND (rolcanlogin OR rolbypassrls OR rolsuper OR rolcreaterole OR rolcreatedb)`},
		{"is a member of another role", `SELECT count(*) FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.member WHERE r.rolname = $1`},
		{"holds a table privilege other than SELECT", `SELECT count(*) FROM information_schema.role_table_grants WHERE grantee = $1 AND privilege_type <> 'SELECT'`},
		{"holds a privilege on a column", `SELECT count(*) FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
			WHERE c.relnamespace = 'public'::regnamespace AND a.attacl IS NOT NULL AND array_to_string(a.attacl, ',') LIKE '%' || $1::text || '=%'`},
		{"uses a sequence", `SELECT count(*) FROM pg_class c WHERE c.relnamespace = 'public'::regnamespace
			AND CASE WHEN c.relkind = 'S' THEN has_sequence_privilege($1::name, c.oid, 'USAGE') ELSE false END`},
		{"creates in the schema", `SELECT count(*) WHERE has_schema_privilege($1::name, 'public', 'CREATE')`},
		{"calls a function that runs as the owner, other than member_of_current_org, the previewed scope's and visitors_issue_artifacts", `SELECT count(*) FROM pg_proc p
			WHERE p.pronamespace = 'public'::regnamespace AND p.prosecdef AND p.prorettype <> 'trigger'::regtype
			AND p.proname NOT IN ('member_of_current_org', 'previewed_organization', 'previewed_repositories', 'visitors_issue_artifacts')
			AND has_function_privilege($1::name, p.oid, 'EXECUTE')`},
		{"gets privileges on what later migrations create", `SELECT count(*) FROM pg_default_acl WHERE array_to_string(defaclacl, ',') LIKE '%' || $1::text || '=%'`},
	}
	for _, c := range checks {
		if n := count(t, pool, c.query, visitorRole); n != 0 {
			t.Errorf("%s %s: %d", visitorRole, c.name, n)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM pg_roles WHERE rolname = $1`, visitorRole); n != 1 {
		t.Errorf("role %s is there %d times, want once", visitorRole, n)
	}
}

// TestPublicColumnsFollowTheirGrants changes what makes Globex and its ledger public, step by step, and checks after
// each that organizations.public and repositories.public say what the grants to Anonymous and the installation make
// them, whatever a write to the columns themselves asked for.
func TestPublicColumnsFollowTheirGrants(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := context.Background()
	steps := []struct {
		name                  string
		do                    func(t *testing.T)
		globex, ledger, vault bool
		acme, website         bool
	}{
		{"Globex and ledger are granted", func(*testing.T) {}, true, true, false, false, false},
		{"the installation forbids public access", func(t *testing.T) { f.allow(t, "forbidden") }, false, false, false, false, false},
		{"the installation allows it again", func(t *testing.T) { f.allow(t, "allowed") }, true, true, false, false, false},
		{"writes to the columns change nothing", func(t *testing.T) {
			f.exec(t, `UPDATE organizations SET public = NOT public`)
			f.exec(t, `UPDATE repositories SET public = NOT public`)
		}, true, true, false, false, false},
		{"a member's write changes nothing", func(t *testing.T) {
			err := f.db.In(f.globex).Transact(ctx, "a test", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
				_, err := ctx.Value(txKey{}).(running).tx.Exec(ctx, `UPDATE repositories SET public = true`)
				return err //nolint:wrapcheck // the test reports it
			})
			if err != nil {
				t.Fatal(err)
			}
		}, true, true, false, false, false},
		{"vault is granted in a transaction pinned to Acme", func(t *testing.T) {
			err := f.db.In(f.acme).Transact(ctx, "a test", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
				_, err := ctx.Value(txKey{}).(running).tx.Exec(ctx, `INSERT INTO grants (principal_id, role_id, scope, scope_id, source)
					VALUES ($1, $2, 'repository', $3, 'grant')`, auth.AnonymousID, rolePublicReader, f.vault)
				return err //nolint:wrapcheck // the test reports it
			})
			if err != nil {
				t.Fatal(err)
			}
		}, true, true, true, false, false},
		{"Globex's Visitor is revoked, its repositories' grants kept", func(t *testing.T) {
			f.exec(t, `DELETE FROM grants WHERE principal_id = $1 AND role_id = $2`, auth.AnonymousID, roleVisitor)
		}, false, false, false, false, false},
		{"Globex is granted again", func(t *testing.T) { f.grant(t, roleVisitor, "organization", f.globex) }, true, true, true, false, false},
		{"vault's grant is revoked", func(t *testing.T) {
			f.exec(t, `DELETE FROM grants WHERE principal_id = $1 AND scope_id = $2`, auth.AnonymousID, f.vault)
		}, true, true, false, false, false},
		{"Acme is granted", func(t *testing.T) { f.grant(t, roleVisitor, "organization", f.acme) }, true, true, false, true, true},
		{"Acme is being deleted", func(t *testing.T) { f.exec(t, `UPDATE organizations SET deleting_at = now() WHERE id = $1`, f.acme) },
			true, true, false, false, false},
	}
	for _, step := range steps {
		step.do(t)
		var globex, ledger, vault, acme, website bool
		if err := f.pool.QueryRow(ctx, `SELECT (SELECT public FROM organizations WHERE id = $1), (SELECT public FROM repositories WHERE id = $2),
			(SELECT public FROM repositories WHERE id = $3), (SELECT public FROM organizations WHERE id = $4), (SELECT public FROM repositories WHERE id = $5)`,
			f.globex, f.ledger, f.vault, f.acme, f.website).Scan(&globex, &ledger, &vault, &acme, &website); err != nil {
			t.Fatal(err)
		}
		if globex != step.globex || ledger != step.ledger || vault != step.vault || acme != step.acme || website != step.website {
			t.Errorf("%s: Globex %t, ledger %t, vault %t, Acme %t, website %t; want %t, %t, %t, %t, %t", step.name,
				globex, ledger, vault, acme, website, step.globex, step.ledger, step.vault, step.acme, step.website)
		}
	}
}

// visitorReads states, table by table, which of the fixture's rows a visitor of Globex reads, as a condition on the
// table's rows with $1 Globex and $2 ledger, its public repository.
var visitorReads = map[string]string{
	"organizations":       "id = $1",
	"organization_slugs":  "org_id = $1",
	"repositories":        "id = $2",
	"repository_slugs":    "repo_id = $2",
	"refs":                "repo_id = $2",
	"repository_icons":    "repo_id = $2",
	"packs":               "repo_id = $2",
	"pushes":              "repo_id = $2",
	"commits":             "repo_id = $2",
	"branches":            "repo_id = $2",
	"annotations":         "repo_id = $2",
	"merge_requirements":  "repo_id = $2",
	"settings_files":      "repo_id = $2",
	"reviews":             "repo_id = $2",
	"jobs":                "repo_id = $2",
	"job_runs":            "repo_id = $2",
	"job_run_steps":       "run_id IN (SELECT id FROM job_runs WHERE repo_id = $2)",
	"run_artifacts":       "run_id IN (SELECT id FROM job_runs WHERE repo_id = $2)",
	"delivery_targets":    "repo_id = $2",
	"environments":        "repo_id = $2",
	"environment_objects": "environment_id IN (SELECT id FROM environments WHERE repo_id = $2)",
	"deliveries":          "repo_id = $2",
	"performance_days":    "repo_id = $2",
	"issues":              "repo_id = $2",
	"issue_labels":        "issue_id IN (SELECT id FROM issues WHERE repo_id = $2)",
	"labels":              "id IN (SELECT l.label_id FROM issue_labels l JOIN issues i ON i.id = l.issue_id WHERE i.repo_id = $2)",
	"branch_issues":       "branch_id IN (SELECT id FROM branches WHERE repo_id = $2) AND issue_id IN (SELECT id FROM issues WHERE repo_id = $2)",
	"issue_relations":     "from_issue_id IN (SELECT id FROM issues WHERE repo_id = $2) AND to_issue_id IN (SELECT id FROM issues WHERE repo_id = $2)",
	"epic_orders":         "epic_id IN (SELECT id FROM issues WHERE repo_id = $2)",
	"chat_threads":        "branch_id IN (SELECT id FROM branches WHERE repo_id = $2) OR issue_id IN (SELECT id FROM issues WHERE repo_id = $2)",
	"chat_messages": `thread_id IN (SELECT id FROM chat_threads WHERE branch_id IN (SELECT id FROM branches WHERE repo_id = $2)
		OR issue_id IN (SELECT id FROM issues WHERE repo_id = $2))`,
	"artifacts":         visitorArtifacts,
	"artifact_versions": "artifact_id IN (SELECT id FROM artifacts WHERE " + visitorArtifacts + ")",
	"issue_artifacts":   visitorIssueArtifacts,
	"events": `org_id = $1 AND ((kind LIKE 'issue.%' AND subject_id IN (SELECT id FROM issues WHERE repo_id = $2) AND (NOT starts_with(kind, 'issue.artifact_')
			OR EXISTS (SELECT 1 FROM issue_artifacts WHERE issue_id = subject_id AND artifact_id::text = details ->> 'artifactID' AND ` + visitorIssueArtifacts + `)))
		OR (kind LIKE 'chat.%' AND subject_id IN (SELECT id FROM branches WHERE repo_id = $2 UNION SELECT id FROM issues WHERE repo_id = $2)))`,
	"principals": `kind IN ('anonymous', 'installation', 'automation') OR (kind = 'user' AND id IN (SELECT user_id FROM memberships WHERE org_id = $1))
		OR (org_id = $1 AND kind IN ('job', 'target', 'agent'))`,
	"grants": anonymousGrants,
	"roles":  "id IN (SELECT role_id FROM grants WHERE " + anonymousGrants + ")",
}

// visitorArtifacts is the condition on artifacts that a visitor of Globex reads them by: those of ledger marked public,
// and those open on its issues. visitorIssueArtifacts is that on issue_artifacts: those artifacts, on its issues.
const (
	visitorArtifacts = `((repo_id = $2 AND public_access = 'view') OR id IN (SELECT o.artifact_id FROM issue_artifacts o JOIN issues i ON i.id = o.issue_id
		WHERE i.repo_id = $2 AND o.open_to_readers))`
	visitorIssueArtifacts = "issue_id IN (SELECT id FROM issues WHERE repo_id = $2) AND artifact_id IN (SELECT id FROM artifacts WHERE " + visitorArtifacts + ")"
)

// anonymousGrants is the condition on grants that a visitor of Globex reads them by: Anonymous's, at Globex and at
// ledger, which say they are public.
const anonymousGrants = `principal_id = '00000000-0000-7000-8000-000000000001'
	AND ((scope = 'organization' AND scope_id = $1) OR (scope = 'repository' AND scope_id = $2))`

// checkReads checks that a visitor of Globex reads exactly the rows of table for which read holds, while the fixture
// holds others; that a visitor of Acme reads none of them; and that a member of Globex reads every row of it.
func (f *visitorsFixture) checkReads(t *testing.T, table, read string) {
	t.Helper()
	ctx := context.Background()
	want := count(t, f.pool, rowsWhere(table, read), f.globex, f.ledger)
	hidden := count(t, f.pool, rowsWhere(table, "("+read+") IS NOT TRUE"), f.globex, f.ledger)
	if want == 0 || hidden == 0 {
		t.Errorf("%s: the fixture holds %d rows a visitor of Globex reads and %d they don't, want some of both", table, want, hidden)
	}
	if got, code := f.visible(ctx, f.globex, table); got != want || code != "" {
		t.Errorf("%s: a visitor of Globex reads %d rows (%s), want %d", table, got, code, want)
	}
	if got, code := f.visible(ctx, f.acme, table); got != 0 || code != "" {
		t.Errorf("%s: a visitor of Acme, private, reads %d rows (%s), want none", table, got, code)
	}
	ident := pgx.Identifier{table}.Sanitize()
	var members int
	if err := (scopedConn{f.db.In(f.globex)}).QueryRow(ctx, "SELECT count(*) FROM "+ident).Scan(&members); err != nil {
		t.Fatal(err)
	}
	if all := count(t, f.pool, "SELECT count(*) FROM "+ident+" WHERE "+membersRead(t, f.pool, table), f.globex); members != all {
		t.Errorf("%s: a member of Globex reads %d rows, want its %d", table, members, all)
	}
}

// TestVisitorsReadPublicRowsAlone checks, table by table, that a visitor of Globex reads exactly the rows of its public
// repository ledger and of Globex itself, and none of vault, private beside it, while the fixture holds rows they
// must not read; that a visitor of Acme, private, and of Globex once the installation forbids public access, read
// nothing; and that a member of Globex still reads every row of it.
func TestVisitorsReadPublicRowsAlone(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := context.Background()
	tables := tablesVisitorsRead(t, f.pool)
	for _, table := range tables {
		read, ok := visitorReads[table]
		if !ok {
			t.Errorf("table %s is open to visitors: say in visitorReads which rows of it they read", table)
			continue
		}
		f.checkReads(t, table, read)
	}
	for read := range visitorReads {
		if !slices.Contains(tables, read) {
			t.Errorf("visitorReads names table %s, which visitors don't read", read)
		}
	}
	f.allow(t, "forbidden")
	for _, table := range tables {
		if got, code := f.visible(ctx, f.globex, table); got != 0 || code != "" {
			t.Errorf("%s: with public access forbidden, a visitor of Globex reads %d rows (%s), want none", table, got, code)
		}
	}
}

// rowsWhere returns the query that counts table's rows where condition holds, condition's $1 and $2 typed as the
// fixture's organization and repository, since a condition may name only one of them.
func rowsWhere(table, condition string) string {
	return "SELECT count(*) FROM " + pgx.Identifier{table}.Sanitize() + " WHERE $1::uuid IS NOT NULL AND $2::uuid IS NOT NULL AND (" + condition + ")"
}

// membersRead is the condition on table's rows that a member of the organization $1 reads them by: its own, those of
// the installation's that every organization reads, or for a table whose rows belong to another's, every one.
func membersRead(t *testing.T, pool *pgxpool.Pool, table string) string {
	t.Helper()
	var orgID, nullable bool
	if err := pool.QueryRow(context.Background(), `SELECT count(*) > 0, coalesce(bool_or(is_nullable = 'YES'), false)
		FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'org_id'`, table).
		Scan(&orgID, &nullable); err != nil {
		t.Fatal(err)
	}
	switch {
	case table == "organizations":
		return "id = $1"
	case orgID && nullable:
		return "(org_id = $1 OR org_id IS NULL)"
	case orgID:
		return "org_id = $1"
	}
	return "$1::uuid IS NOT NULL"
}

// TestVisitorsReadNothingElse checks that a visitor's query refuses, rather than reads, each table closed to visitors,
// the owner's rule among them: no spend, settings, members, credentials, secrets or agents' work; and that it writes
// nothing to any table, open or closed.
func TestVisitorsReadNothingElse(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := auth.AsVisitor(context.Background())
	closed := tablesClosedToVisitors(t, f.pool)
	for _, table := range []string{"secrets", "credentials", "sessions", "memberships", "invitations", "task_spend", "icon_spend",
		"organization_limits", "installation_settings", "review_settings", "agents", "agent_tasks", "agent_task_entries", "model_providers",
		"conversations", "audit_log", "delivery_renders", "publication_findings", "mirrors", "webhooks", "webhook_deliveries"} {
		if !slices.Contains(closed, table) {
			t.Errorf("table %s isn't closed to visitors", table)
		}
	}
	for _, table := range closed {
		if _, code := f.visible(context.Background(), f.globex, table); code != insufficientPrivilege {
			t.Errorf("%s: a visitor's read = SQLSTATE %q, want %s", table, code, insufficientPrivilege)
		}
	}
	for _, table := range append(closed, tablesVisitorsRead(t, f.pool)...) {
		ident := pgx.Identifier{table}.Sanitize()
		column := tableNames(t, f.pool, fmt.Sprintf(`SELECT attname FROM pg_attribute WHERE attrelid = '%s'::regclass AND attnum > 0
			AND NOT attisdropped ORDER BY attnum LIMIT 1`, ident))[0]
		for _, write := range []string{
			"INSERT INTO " + ident + " DEFAULT VALUES",
			"UPDATE " + ident + " SET " + pgx.Identifier{column}.Sanitize() + " = " + pgx.Identifier{column}.Sanitize(),
			"DELETE FROM " + ident,
			"TRUNCATE " + ident,
		} {
			_, err := scopedConn{f.db.In(f.globex)}.Exec(ctx, write)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != insufficientPrivilege {
				t.Errorf("a visitor's %s = %v, want SQLSTATE %s", write, err, insufficientPrivilege)
			}
		}
	}
}

// TestVisitorScopes checks the role and the organization a visitor's scopes pin, alone and in a transaction, through
// the queries the stores run: In and Of read the organization's public rows as cobranch_public, Everywhere stays the
// servers' own, and Deferred, which names no organization, is refused.
func TestVisitorScopes(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	db := f.db
	ctx := auth.AsVisitor(context.Background())
	owner, _, err := pinned(ctx, f.pool)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		scope    Scope
		wantRole string
		wantOrg  string
	}{
		{"an organization", db.In(f.globex), visitorRole, f.globex.String()},
		{"a row's organization", db.Of(Repositories, f.vault), visitorRole, f.globex.String()},
		{"several rows' organization", db.OfAny(Repositories, []uuid.UUID{f.ledger}), visitorRole, f.globex.String()},
		{"a row that isn't there", db.Of(Repositories, uuid.New()), visitorRole, uuid.Nil.String()},
		{"everywhere", db.Everywhere("a test"), owner, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			role, org, err := pinned(ctx, scopedConn{tt.scope})
			if err != nil || role != tt.wantRole || org != tt.wantOrg {
				t.Errorf("a query alone runs as %q in %q (%v), want %q in %q", role, org, err, tt.wantRole, tt.wantOrg)
			}
			err = tt.scope.Transact(ctx, "a test", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
				role, org, err = pinned(ctx, scopedConn{tt.scope})
				return err
			})
			if err != nil || role != tt.wantRole || org != tt.wantOrg {
				t.Errorf("a transaction runs as %q in %q (%v), want %q in %q", role, org, err, tt.wantRole, tt.wantOrg)
			}
		})
	}
	if _, _, err := pinned(ctx, scopedConn{db.Deferred()}); !errors.Is(err, errVisitorDeferred) {
		t.Errorf("a visitor's deferred query = %v, want %v", err, errVisitorDeferred)
	}
	if err := db.Deferred().Transact(ctx, "a test", uuid.Nil, func(context.Context, *queries.Queries) error { return nil }); !errors.Is(err, errVisitorDeferred) {
		t.Errorf("a visitor's deferred transaction = %v, want %v", err, errVisitorDeferred)
	}
	if _, err := db.In(f.globex).RepositoryByID(ctx, f.ledger); err != nil {
		t.Errorf("a visitor reading ledger = %v, want it found", err)
	}
	if _, err := db.Of(Repositories, f.vault).RepositoryByID(ctx, f.vault); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a visitor reading vault = %v, want %v", err, pgx.ErrNoRows)
	}
	var pgErr *pgconn.PgError
	if _, err := db.In(f.globex).Members(ctx, f.globex); !errors.As(err, &pgErr) || pgErr.Code != insufficientPrivilege {
		t.Errorf("a visitor listing Globex's members = %v, want SQLSTATE %s", err, insufficientPrivilege)
	}
	for range 2 * int(f.pool.Config().MaxConns) {
		if role, org, err := pinned(context.Background(), f.pool); err != nil || role != owner || org != "" {
			t.Fatalf("a pooled connection after a visitor's work is %q in %q (%v), want %q and no organization", role, org, err, owner)
		}
	}
}

// TestVisitorsAreAuthorized checks that the authorizer, over the grants store, answers for a visitor's request: its
// reads of grants and roles, which a visitor's role may not make, run as a member's would (Checking), and answer what
// Anonymous's grants make public, to Anonymous and to a signed-in person who isn't a member alike.
func TestVisitorsAreAuthorized(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := auth.AsVisitor(context.Background())
	stranger := uuid.New()
	if _, err := f.pool.Exec(ctx, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Stranger')", stranger); err != nil {
		t.Fatal(err)
	}
	authorizer := auth.NewAuthorizer(NewOrgStore(f.pool))
	for _, principal := range []struct {
		name string
		id   uuid.UUID
	}{{"Anonymous", auth.AnonymousID}, {"a signed-in person who isn't a member", stranger}} {
		for _, c := range []struct {
			scope   auth.Scope
			scopeID uuid.UUID
			want    []string
		}{
			{auth.ScopeOrganization, f.globex, []string{"org.view"}},
			{auth.ScopeRepository, f.ledger, []string{"issues.read", "repo.read"}},
			{auth.ScopeRepository, f.vault, nil},
			{auth.ScopeOrganization, f.acme, nil},
			{auth.ScopeRepository, f.website, nil},
		} {
			if got, err := authorizer.Holds(ctx, principal.id, c.scope, c.scopeID); err != nil || !slices.Equal(got, c.want) {
				t.Errorf("%s at the %s %s holds %v (%v), want %v", principal.name, c.scope, c.scopeID, got, err, c.want)
			}
		}
		if got, err := authorizer.Repositories(ctx, principal.id, f.globex, "repo.read"); err != nil || !slices.Equal(got, []uuid.UUID{f.ledger}) {
			t.Errorf("%s reads Globex's repositories %v (%v), want ledger alone", principal.name, got, err)
		}
	}
}

// TestVisitorsReadRepositories checks that the repository store answers a visitor's read, which asks the grants which
// repositories are shared: a visitor reads Anonymous's grants alone, so ledger, and never vault beside it.
func TestVisitorsReadRepositories(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := auth.AsVisitor(context.Background())
	store := NewRepoStore(f.pool)
	got, err := store.Among(ctx, f.globex, []uuid.UUID{f.ledger, f.vault})
	if err != nil || len(got) != 1 || got[0].ID != f.ledger {
		t.Errorf("a visitor reads Globex's repositories %v (%v), want ledger alone", got, err)
	}
	if repo, err := store.BySlug(ctx, f.globex, "ledger"); err != nil || repo.ID != f.ledger {
		t.Errorf("a visitor reads ledger as %v (%v), want it", repo, err)
	}
	if _, err := store.BySlug(ctx, f.globex, "vault"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("a visitor reads vault with %v, want repos.ErrNotFound", err)
	}
}

// TestVisitorScopesJoin checks that a visitor's work and a member's never share a transaction, nor a visitor's work
// one that spans organizations, while a visitor's transaction admits its own organization's work and a row's.
func TestVisitorScopesJoin(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	db := f.db
	member, visitor := context.Background(), auth.AsVisitor(context.Background())
	joins := []struct {
		name     string
		outer    Scope
		outerCtx context.Context
		inner    Scope
		wantErr  bool
	}{
		{"a visitor's admits its organization", db.In(f.globex), visitor, db.In(f.globex), false},
		{"a visitor's admits a row's", db.In(f.globex), visitor, db.Of(Repositories, f.ledger), false},
		{"a visitor's admits deferred work", db.In(f.globex), visitor, db.Deferred(), false},
		{"a visitor's refuses another organization", db.In(f.globex), visitor, db.In(f.acme), true},
		{"a visitor's refuses work that spans them", db.In(f.globex), visitor, db.Everywhere("a test"), true},
		{"a member's refuses a visitor's", db.In(f.globex), member, db.In(f.globex), true},
		{"a deferred member's refuses a visitor's", db.Deferred(), member, db.In(f.globex), true},
		{"one that spans them refuses a visitor's", db.Everywhere("a test"), visitor, db.In(f.globex), true},
		{"one that spans them admits its own", db.Everywhere("a test"), visitor, db.Everywhere("a test"), false},
	}
	for _, tt := range joins {
		t.Run(tt.name, func(t *testing.T) {
			var role string
			err := tt.outer.Transact(tt.outerCtx, "outer", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
				return tt.inner.Transact(auth.AsVisitor(ctx), "inner", uuid.Nil, func(ctx context.Context, _ *queries.Queries) (err error) {
					role, _, err = pinned(ctx, scopedConn{tt.inner})
					return err
				})
			})
			if (err != nil) != tt.wantErr {
				t.Fatalf("joining = %v, want an error %t", err, tt.wantErr)
			}
			if err == nil && !tt.inner.everywhere && role != visitorRole {
				t.Errorf("the visitor's work within runs as %q, want %q", role, visitorRole)
			}
		})
	}
}
