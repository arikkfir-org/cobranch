package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// previewing returns a visitor's context that previews p.
func previewing(p auth.Preview) context.Context {
	return auth.Previewing(context.Background(), p)
}

// previewed counts the rows of table a preview of p reads in org, or returns PostgreSQL's code for refusing to.
func (f *visitorsFixture) previewed(p auth.Preview, org uuid.UUID, table string) (int, string) {
	return f.visible(previewing(p), org, table)
}

// TestPreviewsReadTheirScopeAsPublic checks, table by table, that a preview reads what a visitor will once its scope
// is public, by turning it public afterwards: a preview of vault, private in Globex, reads what a visitor of Globex
// reads once vault is public, and a preview of Acme, private, what a visitor of Acme reads once Acme is, its website
// among it, since Anonymous holds Public reader there already. Of Anonymous's grants it reads one fewer, the one
// turning the scope public writes. A preview of a scope that can't turn public, or of another organization's, reads
// what a visitor does, and every preview reads nothing while the installation forbids public access.
func TestPreviewsReadTheirScopeAsPublic(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	tables := tablesVisitorsRead(t, f.pool)
	previews := []struct {
		name    string
		preview auth.Preview
		publish func(t *testing.T)
	}{
		{"vault", auth.Preview{OrgID: f.globex, RepoID: f.vault}, func(t *testing.T) { f.grant(t, rolePublicReader, "repository", f.vault) }},
		{"Acme", auth.Preview{OrgID: f.acme}, func(t *testing.T) { f.grant(t, roleVisitor, "organization", f.acme) }},
	}
	read := make(map[string]map[string]int, len(previews))
	for _, p := range previews {
		read[p.name] = f.previewReads(t, p.name, p.preview, tables)
	}
	for _, table := range tables {
		f.checkPreviewsReadAsVisitors(t, table)
	}
	f.allow(t, "forbidden")
	for _, p := range previews {
		for table, n := range f.previewReads(t, p.name, p.preview, tables) {
			if n != 0 {
				t.Errorf("%s: with public access forbidden, a preview of %s reads %d rows, want none", table, p.name, n)
			}
		}
	}
	f.allow(t, "allowed")
	for _, p := range previews {
		p.publish(t)
		for _, table := range tables {
			want, _ := f.visible(context.Background(), p.preview.OrgID, table)
			if table == "grants" {
				want--
			}
			if got := read[p.name][table]; got != want {
				t.Errorf("%s: a preview of %s read %d rows, want the %d a visitor reads once it is public", table, p.name, got, want)
			}
		}
	}
	if n := read["Acme"]["repositories"]; n != 1 {
		t.Errorf("a preview of Acme read %d repositories, want website alone", n)
	}
}

// previewReads counts, table by table, the rows a preview of p, named name, reads in the organization it previews.
func (f *visitorsFixture) previewReads(t *testing.T, name string, p auth.Preview, tables []string) map[string]int {
	t.Helper()
	read := make(map[string]int, len(tables))
	for _, table := range tables {
		n, code := f.previewed(p, p.OrgID, table)
		if code != "" {
			t.Errorf("%s: a preview of %s = SQLSTATE %s", table, name, code)
		}
		read[table] = n
	}
	return read
}

// checkPreviewsReadAsVisitors checks that previews of what can't turn public in Globex read table as a visitor does:
// Acme and its website belong to another organization, and ledger is public already. A preview of website, in Acme,
// private, reads nothing.
func (f *visitorsFixture) checkPreviewsReadAsVisitors(t *testing.T, table string) {
	t.Helper()
	visitor, _ := f.visible(context.Background(), f.globex, table)
	for _, c := range []struct {
		name    string
		preview auth.Preview
	}{
		{"Acme, in Globex", auth.Preview{OrgID: f.acme}},
		{"website, of Acme, in Globex", auth.Preview{OrgID: f.acme, RepoID: f.website}},
		{"ledger, public already", auth.Preview{OrgID: f.globex, RepoID: f.ledger}},
	} {
		if got, code := f.previewed(c.preview, f.globex, table); got != visitor || code != "" {
			t.Errorf("%s: a preview of %s reads %d rows (%s), want a visitor's %d", table, c.name, got, code, visitor)
		}
	}
	if got, code := f.previewed(auth.Preview{OrgID: f.acme, RepoID: f.website}, f.acme, table); got != 0 || code != "" {
		t.Errorf("%s: a preview of website, in Acme, private, reads %d rows (%s), want none", table, got, code)
	}
}

// TestPreviewsWriteNothing checks that a preview's work runs as a visitor's, which writes nothing, in its own
// transactions: it reads the preview it pins, and a transaction of a visitor's or a member's work refuses a preview's.
func TestPreviewsWriteNothing(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	ctx := previewing(auth.Preview{OrgID: f.globex, RepoID: f.vault})
	for _, s := range []Scope{f.db.In(f.globex), f.db.Of(Repositories, f.vault)} {
		var role, repo string
		err := s.Transact(ctx, "a test", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
			return scopedConn{s}.QueryRow(ctx, "SELECT current_user::text, current_setting('cobranch.preview_repo_id')").Scan(&role, &repo) //nolint:wrapcheck // the test reports it
		})
		if err != nil || role != visitorRole || repo != f.vault.String() {
			t.Errorf("%s: a preview's transaction runs as %q previewing %q (%v), want %q previewing vault", s, role, repo, err, visitorRole)
		}
		if _, err := (scopedConn{s}).Exec(ctx, "UPDATE repositories SET name = name"); err == nil {
			t.Errorf("%s: a preview wrote", s)
		}
	}
	for _, outer := range []context.Context{auth.AsVisitor(context.Background()), context.Background()} {
		err := f.db.In(f.globex).Transact(outer, "outer", uuid.Nil, func(ctx context.Context, _ *queries.Queries) error {
			return f.db.In(f.globex).Transact(auth.Previewing(ctx, auth.Preview{OrgID: f.globex, RepoID: f.vault}), "inner", uuid.Nil,
				func(context.Context, *queries.Queries) error { return nil })
		})
		if err == nil {
			t.Errorf("a transaction visiting %t ran a preview's work", auth.Visiting(outer))
		}
	}
}

// TestPreviewsAreAuthorized checks that the authorizer's reads for a preview count the grant turning its scope public
// would write, and that someone who previews holds what a visitor would there, whatever they hold themselves.
func TestPreviewsAreAuthorized(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	var owner uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `SELECT g.principal_id FROM grants g JOIN principals p ON p.id = g.principal_id AND p.kind = 'user'
		WHERE g.scope = 'organization' AND g.scope_id = $1 AND g.role_id = $2 LIMIT 1`, f.globex, auth.RoleOwner).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	var vaultArtifact uuid.UUID
	if err := f.pool.QueryRow(context.Background(), `SELECT id FROM artifacts WHERE repo_id = $1 AND public_access = 'view' LIMIT 1`, f.vault).
		Scan(&vaultArtifact); err != nil {
		t.Fatal(err)
	}
	authorizer := auth.NewAuthorizer(NewOrgStore(f.pool))
	tests := []struct {
		name      string
		preview   auth.Preview
		scope     auth.Scope
		scopeID   uuid.UUID
		want      []string
		wantRepos []uuid.UUID
	}{
		{"a preview of vault, at vault", auth.Preview{OrgID: f.globex, RepoID: f.vault}, auth.ScopeRepository, f.vault,
			[]string{"issues.read", "repo.read"}, []uuid.UUID{f.ledger, f.vault}},
		{"a preview of vault, at its public artifact", auth.Preview{OrgID: f.globex, RepoID: f.vault}, auth.ScopeArtifact, vaultArtifact,
			[]string{"artifacts.list", "artifacts.read"}, []uuid.UUID{f.ledger, f.vault}},
		{"a preview of vault, at Globex", auth.Preview{OrgID: f.globex, RepoID: f.vault}, auth.ScopeOrganization, f.globex,
			[]string{"org.view"}, []uuid.UUID{f.ledger, f.vault}},
		{"a preview of Acme, at Acme", auth.Preview{OrgID: f.acme}, auth.ScopeOrganization, f.acme, []string{"org.view"}, []uuid.UUID{f.ledger}},
		{"a preview of Acme, at website, which Anonymous's grant would make public with it", auth.Preview{OrgID: f.acme},
			auth.ScopeRepository, f.website, []string{"issues.read", "repo.read"}, []uuid.UUID{f.ledger}},
		{"a preview of website, in Acme, at website", auth.Preview{OrgID: f.acme, RepoID: f.website}, auth.ScopeRepository, f.website, nil,
			[]uuid.UUID{f.ledger}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := previewing(tt.preview)
			for _, principal := range []uuid.UUID{auth.AnonymousID, owner} {
				if got, err := authorizer.Holds(ctx, principal, tt.scope, tt.scopeID); err != nil || !slices.Equal(got, tt.want) {
					t.Errorf("%s holds %v (%v), want %v", principal, got, err, tt.want)
				}
				if got, err := authorizer.Repositories(ctx, principal, f.globex, "repo.read"); err != nil || !slices.Equal(got, tt.wantRepos) {
					t.Errorf("%s reads Globex's repositories %v (%v), want %v", principal, got, err, tt.wantRepos)
				}
			}
		})
	}
	artifacts, err := authorizer.PublicArtifacts(previewing(auth.Preview{OrgID: f.globex, RepoID: f.vault}), f.globex, f.vault, "artifacts.read")
	if err != nil || !slices.Equal(artifacts, []uuid.UUID{vaultArtifact}) {
		t.Errorf("a preview of vault lists its public artifacts %v (%v), want %v", artifacts, err, vaultArtifact)
	}
	if got, err := authorizer.Holds(context.Background(), owner, auth.ScopeRepository, f.vault); err != nil || !slices.Contains(got, "repo.manage") {
		t.Errorf("outside a preview, Globex's Owner holds %v (%v) at vault, want their own", got, err)
	}
}

// TestPreviewsReadTheirScopesVisibility checks that what a preview reads of its organization and repositories says
// they are public, as turning them public would make them, while a visitor's and a member's reads say what is.
func TestPreviewsReadTheirScopesVisibility(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	orgs, repos := NewOrgStore(f.pool), NewRepoStore(f.pool)
	ctx := previewing(auth.Preview{OrgID: f.acme})
	if org, err := orgs.ByID(ctx, f.acme); err != nil || org.Visibility != "public" {
		t.Errorf("a preview of Acme reads it as %q (%v), want public", org.Visibility, err)
	}
	if org, err := orgs.BySlug(ctx, "acme"); err != nil || org.Visibility != "public" {
		t.Errorf("a preview of Acme reads it by its slug as %q (%v), want public", org.Visibility, err)
	}
	if org, err := orgs.BySlug(previewing(auth.Preview{OrgID: f.globex}), "acme"); err != nil || org.Visibility != "private" {
		t.Errorf("a preview of Globex reads Acme by its slug as %q (%v), want private", org.Visibility, err)
	}
	if org, err := orgs.ByID(context.Background(), f.acme); err != nil || org.Visibility != "private" {
		t.Errorf("a member reads Acme as %q (%v), want private", org.Visibility, err)
	}
	ctx = previewing(auth.Preview{OrgID: f.globex, RepoID: f.vault})
	if repo, err := repos.ByID(ctx, f.vault); err != nil || repo.Visibility != "public" {
		t.Errorf("a preview of vault reads it as %q (%v), want public", repo.Visibility, err)
	}
	if repo, err := repos.ByID(context.Background(), f.vault); err != nil || repo.Visibility == "public" {
		t.Errorf("a member reads vault as %q (%v), want it not public", repo.Visibility, err)
	}
}

// TestEveryPublicPolicyAdmitsThePreview checks that every policy that admits what is public to visitors admits the
// previewed scope too, so that a preview shows each table as a visitor will read it: a migration whose policy reads
// organizations.public or repositories.public, and not previewed_organization() or previewed_repositories() beside it,
// fails here.
func TestEveryPublicPolicyAdmitsThePreview(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	rows, err := pool.Query(context.Background(), `SELECT tablename, qual FROM pg_policies
		WHERE schemaname = 'public' AND policyname = 'public' AND roles @> '{`+visitorRole+`}' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	checked := 0
	for rows.Next() {
		var table, qual string
		if err := rows.Scan(&table, &qual); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			reads, previews string
			own             bool
		}{
			{"organizations.public", "previewed_organization()", table == "organizations"},
			{"repositories.public", "previewed_repositories()", table == "repositories"},
		} {
			if (strings.Contains(qual, c.reads) || c.own) && !strings.Contains(qual, c.previews) {
				t.Errorf("policy public on %s reads what is public without %s: %s", table, c.previews, qual)
			}
			if strings.Contains(qual, c.reads) || c.own {
				checked++
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Errorf("%d policies read what is public, want every one the visitors' tables have", checked)
	}
}

// TestPublicPreviewMigrationDown checks that 00100's down step leaves the policies and open_to_visitors as 00096 made
// them, and that migrating up again brings the preview back.
func TestPublicPreviewMigrationDown(t *testing.T) {
	t.Parallel()
	pool := schemaDatabase(t)
	ctx := context.Background()
	definitions := func() []string {
		t.Helper()
		return tableNames(t, pool, `SELECT tablename || ': ' || qual FROM pg_policies WHERE schemaname = 'public' AND policyname = 'public'
			UNION ALL SELECT prosrc FROM pg_proc WHERE proname = 'open_to_visitors' ORDER BY 1`)
	}
	schema := newSchema(t, pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 99); err != nil {
		t.Fatalf("rolling 00100 back = %v", err)
	}
	before := definitions()
	for _, d := range before {
		if strings.Contains(d, "previewed_") {
			t.Errorf("after rolling 00100 back, %s", d)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM pg_proc WHERE proname IN ('pin_preview', 'previewed_organization', 'previewed_repositories', 'anonymous_grants')"); n != 0 {
		t.Errorf("after rolling 00100 back, %d of its functions are there, want none", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	if _, err := schema.provider.DownTo(ctx, 99); err != nil {
		t.Fatalf("rolling 00100 back again = %v", err)
	}
	if after := definitions(); !slices.Equal(after, before) {
		t.Errorf("rolling 00100 back twice left different policies:\n%v\nwant\n%v", after, before)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	if n := count(t, pool, "SELECT count(*) FROM pg_policies WHERE policyname = 'public' AND qual LIKE '%previewed_repositories()%'"); n == 0 {
		t.Error("after migrating up again, no policy admits the previewed repository")
	}
}
