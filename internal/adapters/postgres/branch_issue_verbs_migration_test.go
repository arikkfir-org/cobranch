package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
)

// insertIssues inserts issues 1 to n of repo, and answers their IDs by number.
func insertIssues(ctx context.Context, t *testing.T, pool *pgxpool.Pool, org, repo uuid.UUID, n int) map[int]uuid.UUID {
	t.Helper()
	ids := map[int]uuid.UUID{}
	for number := 1; number <= n; number++ {
		ids[number] = uuid.New()
		exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, title) VALUES ($1, $2, $3, $4, 'An issue')", ids[number], org, repo, number)
	}
	return ids
}

// oldLinkRows lists the rows of branch as the schema before migration 00162 has them, as "number link_method", with
// "none" for a row without an issue.
func oldLinkRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, branch uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(ctx, "SELECT coalesce(i.number::text, 'none') || ' ' || l.link_method FROM branch_issues l "+
		"LEFT JOIN issues i ON i.id = l.issue_id WHERE l.branch_id = $1", branch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// linkRows lists the links of branch, as "number verb link_origin verb_origin", "unlinked" after the unlinked ones, by
// number.
func linkRows(ctx context.Context, t *testing.T, pool *pgxpool.Pool, branch uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(ctx, "SELECT i.number::text || ' ' || l.verb || ' ' || l.link_origin || ' ' || l.verb_origin "+
		"|| CASE WHEN l.unlinked THEN ' unlinked' ELSE '' END FROM branch_issues l JOIN issues i ON i.id = l.issue_id WHERE l.branch_id = $1 ORDER BY i.number", branch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestBranchIssueVerbsMigration checks that migration 00162 keeps every link, as one of fixes, made by what made it.
// A branch a person unlinked gets one unlinked row for each issue its name or description holds. One whose text
// holds no issue keeps no row.
func TestBranchIssueVerbsMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00162")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	org, repo := insertOrganizationWithAgents(ctx, t, pool, nil), uuid.New()
	exec(ctx, t, pool, "UPDATE organizations SET issue_key = 'ACME' WHERE id = $1", org)
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	issueIDs := insertIssues(ctx, t, pool, org, repo, 4)
	branches := map[string]uuid.UUID{}
	for _, b := range []struct {
		name, description, linkMethod string
		issue                         int
	}{
		{"acme-1-login", "", "name", 1},
		{"feature", "Part of ACME-1", "hand", 2},
		{"acme-3-retry", "Part of ACME-4, and `acme-2`. Not ACME-9 nor xACME-1.", "hand", 0},
		{"acme-9-gone", "Nothing, not even ACME-2025010112345678901234", "hand", 0},
		{"loose", "", "hand", 0},
	} {
		branches[b.name] = uuid.New()
		exec(ctx, t, pool, "INSERT INTO branches (id, org_id, repo_id, name, head, description, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, now(), now())", branches[b.name], org, repo, b.name, shaA, b.description)
		var issue *uuid.UUID
		if id, ok := issueIDs[b.issue]; ok {
			issue = &id
		}
		exec(ctx, t, pool, "INSERT INTO branch_issues (branch_id, org_id, issue_id, link_method) VALUES ($1, $2, $3, $4)",
			branches[b.name], org, issue, b.linkMethod)
	}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		branch string
		want   []string
	}{
		{"acme-1-login", []string{"1 fixes name text"}},
		{"feature", []string{"2 fixes hand text"}},
		{"acme-3-retry", []string{"2 fixes hand text unlinked", "3 fixes hand text unlinked", "4 fixes hand text unlinked"}},
		{"acme-9-gone", nil},
		{"loose", nil},
	} {
		if got := linkRows(ctx, t, pool, branches[tt.branch]); !slices.Equal(got, tt.want) {
			t.Errorf("%s's links = %v, want %v", tt.branch, got, tt.want)
		}
	}
	var keyCount int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM branch_issues WHERE issue_key IS DISTINCT FROM 'ACME'").Scan(&keyCount); err != nil || keyCount != 0 {
		t.Errorf("links without the organization's key = %d, %v; want 0", keyCount, err)
	}
	checkLinkConstraints(ctx, t, pool, org, branches["feature"], issueIDs)
}

// checkLinkConstraints checks, after migration 00162, that a link takes only a verb and an origin it knows, an issue
// and an issue key, once for each branch and issue, and that the branch feature, linked to issue 2, also links to
// issue 1.
func checkLinkConstraints(ctx context.Context, t *testing.T, pool *pgxpool.Pool, org, featureID uuid.UUID, issueIDs map[int]uuid.UUID) {
	t.Helper()
	feature, first := featureID.String(), issueIDs[1].String()
	for _, statement := range []string{
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, verb, issue_key) VALUES ('" + feature + "', '" + org.String() + "', '" + first +
			"', 'description', 'closes', 'ACME')",
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) VALUES ('" + feature + "', '" + org.String() + "', '" + first +
			"', 'title', 'ACME')",
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) VALUES ('" + feature + "', '" + org.String() + "', NULL, 'hand', 'ACME')",
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, issue_key) VALUES ('" + feature + "', '" + org.String() + "', '" +
			issueIDs[2].String() + "', 'hand', 'ACME')",
		"INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin) VALUES ('" + feature + "', '" + org.String() + "', '" + first + "', 'hand')",
	} {
		if _, err := pool.Exec(ctx, statement); err == nil {
			t.Errorf("%s passed; want a violated constraint", statement)
		}
	}
	exec(ctx, t, pool, "INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, verb, issue_key) VALUES ($1, $2, $3, 'description', 'part-of', 'ACME')",
		featureID, org, issueIDs[1])
	if got := linkRows(ctx, t, pool, featureID); !slices.Equal(got, []string{"1 part-of description text", "2 fixes hand text"}) {
		t.Errorf("feature's links after a second = %v", got)
	}
}

// TestBranchIssueVerbsMigrationDown checks that rolling migration 00162 back keeps one row for each branch: its newest
// link, by its name when the name made it and by hand otherwise, or an unlink by hand when it has no link left.
func TestBranchIssueVerbsMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	org, repo := insertOrganizationWithAgents(ctx, t, pool, nil), uuid.New()
	exec(ctx, t, pool, "INSERT INTO repositories (id, org_id, slug, name) VALUES ($1, $2, 'website', 'website')", repo, org)
	issueIDs := insertIssues(ctx, t, pool, org, repo, 2)
	links := []struct {
		branch, origin string
		issue          int
		unlinked       bool
		age            string
	}{
		{"two-links", "name", 1, false, "2 hours"},
		{"two-links", "description", 2, false, "1 hour"},
		{"unlinked", "hand", 1, true, "1 hour"},
		{"named", "name", 1, false, "1 hour"},
		{"linked-and-unlinked", "hand", 1, true, "1 minute"},
		{"linked-and-unlinked", "hand", 2, false, "1 hour"},
	}
	branches := map[string]uuid.UUID{}
	for _, l := range links {
		if _, ok := branches[l.branch]; !ok {
			branches[l.branch] = uuid.New()
			exec(ctx, t, pool, "INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, now(), now())",
				branches[l.branch], org, repo, l.branch, shaA)
		}
		exec(ctx, t, pool, "INSERT INTO branch_issues (branch_id, org_id, issue_id, link_origin, unlinked, issue_key, linked_at) "+
			"VALUES ($1, $2, $3, $4, $5, 'ACME', now() - $6::interval)", branches[l.branch], org, issueIDs[l.issue], l.origin, l.unlinked, l.age)
	}
	if _, err := newSchema(t, pool, migrations.FS, migrations.Go...).provider.DownTo(ctx, 161); err != nil {
		t.Fatalf("rolling 00162 back = %v", err)
	}
	for _, tt := range []struct {
		branch, want string
	}{
		{"two-links", "2 hand"},
		{"unlinked", "none hand"},
		{"named", "1 name"},
		{"linked-and-unlinked", "2 hand"},
	} {
		if got := oldLinkRows(ctx, t, pool, branches[tt.branch]); strings.Join(got, ", ") != tt.want {
			t.Errorf("%s's rows = %v, want %s", tt.branch, got, tt.want)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM information_schema.columns WHERE table_name = 'branch_issues' AND column_name = 'verb'"); n != 0 {
		t.Errorf("%d verb columns kept, want none", n)
	}
}
