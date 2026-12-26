package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/issues"
)

// related is issue as the other side of its relations shows it.
func related(issue issues.Issue) issues.RelatedIssue {
	r := issues.RelatedIssue{ID: issue.ID, Key: issue.Key, Number: issue.Number, Title: issue.Title, Status: issue.Status}
	if issue.Repository != nil {
		r.RepositoryID = issue.Repository.ID
	}
	return r
}

// relatedIssues is a fixture with three issues: ACME-1, of website, blocks ACME-2, and ACME-3 relates to ACME-2, both
// of secret, both relations by Olivia.
func relatedIssues(t *testing.T) (f *issueFixture, blocker, blocked, other issues.Issue, blocks issues.Pair) {
	t.Helper()
	f = newIssueFixture(t)
	blocker, blocked, other = f.newIssue("Fix the login"), f.newIssue("Ship the form"), f.newIssue("Tidy up")
	blocked.Repository, other.Repository = &issues.Repository{ID: f.secret.ID}, &issues.Repository{ID: f.secret.ID}
	blocker, blocked, other = f.create(t, blocker), f.create(t, blocked), f.create(t, other)
	blocks = issues.Pair{OrgID: f.acme.ID, From: related(blocker), To: related(blocked), Kind: issues.RelationBlocks}
	for _, p := range []issues.Pair{blocks, {OrgID: f.acme.ID, From: related(other), To: related(blocked), Kind: issues.RelationRelated}} {
		if err := f.is.Relate(context.Background(), f.olivia, p); err != nil {
			t.Fatal(err)
		}
	}
	return f, blocker, blocked, other, blocks
}

func TestIssueStoreRelations(t *testing.T) {
	t.Parallel()
	f, blocker, blocked, other, _ := relatedIssues(t)
	ctx := context.Background()
	tests := []struct {
		name  string
		issue issues.Issue
		want  []string
	}{
		{name: "the blocker", issue: blocker, want: []string{"blocks ACME-2"}},
		{name: "the blocked issue", issue: blocked, want: []string{"blocked_by ACME-1", "related ACME-3"}},
		{name: "the related issue", issue: other, want: []string{"related ACME-2"}},
	}
	for _, tt := range tests {
		list, err := f.is.Relations(ctx, tt.issue.ID)
		if got := relationNames(list); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: Relations() = %v, %v; want %v", tt.name, got, err, tt.want)
		}
	}
	list, err := f.is.Relations(ctx, blocked.ID)
	if err != nil || list[0].Issue.RepositoryID != f.website.ID || list[0].Issue.Title != "Fix the login" || list[0].CreatedBy == nil ||
		list[0].CreatedBy.ID != f.olivia || list[0].CreatedAt.IsZero() {
		t.Errorf("Relations() = %+v, %v; want the blocker with its repository, by Olivia", list, err)
	}
	// The pair has one relation, whichever way it points, and an issue never relates to itself.
	for _, p := range []issues.Pair{
		{OrgID: f.acme.ID, From: related(blocked), To: related(blocker), Kind: issues.RelationRelated},
		{OrgID: f.acme.ID, From: related(blocker), To: related(blocker), Kind: issues.RelationRelated},
	} {
		if err := f.is.Relate(ctx, f.olivia, p); err == nil {
			t.Errorf("Relate(%s %s %s) passed, want a refusal", p.From.Identifier(), p.Kind, p.To.Identifier())
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'issue_relations' AND principal_id = $1", f.olivia); n != 2 {
		t.Errorf("%d audit rows of relations by Olivia, want 2", n)
	}
}

// TestIssueStoreRelationFilters lists the issues of relatedIssues by their relations, which count only the other
// issues the viewer reaches.
func TestIssueStoreRelationFilters(t *testing.T) {
	t.Parallel()
	f, blocker, blocked, _, _ := relatedIssues(t)
	website := []uuid.UUID{f.website.ID}
	ofWebsite := func(q issues.Query) issues.Query { return with(q, func(q *issues.Query) { q.ScopeIDs = website }) }
	runListCases(t, f, []listCase{
		{"related to anything", f.where(cond(issues.PropertyRelations, issues.OperatorIsSet)), []int{3, 2, 1}, nil},
		{"related to one", f.where(cond(issues.PropertyRelations, issues.OperatorAnyOf, blocker.ID.String())), []int{2}, nil},
		{"whichever way each points", f.where(cond(issues.PropertyRelations, issues.OperatorAnyOf, blocked.ID.String())), []int{3, 1}, nil},
		{"not related to one", f.where(cond(issues.PropertyRelations, issues.OperatorNoneOf, blocked.ID.String())), []int{2}, nil},
		{"related to nothing", f.where(cond(issues.PropertyRelations, issues.OperatorAnyOf, issues.ValueNone)), []int{}, nil},
		{"an issue the viewer doesn't reach counts as none", ofWebsite(f.where(cond(issues.PropertyRelations, issues.OperatorIsNotSet))),
			[]int{1}, nil},
		{"naming it matches nothing", ofWebsite(f.where(cond(issues.PropertyRelations, issues.OperatorAnyOf, blocked.ID.String()))), []int{}, nil},
	})
	groups, err := f.is.Groups(context.Background(), f.acme.ID, ofWebsite(f.where(cond(issues.PropertyRelations, issues.OperatorIsSet))))
	if err != nil || groups.Count != 0 {
		t.Errorf("Groups() = %+v, %v; want a count of 0: website's issue relates to none the viewer reaches", groups, err)
	}
}

func TestIssueStoreBlockers(t *testing.T) {
	t.Parallel()
	f, blocker, blocked, _, _ := relatedIssues(t)
	ctx := context.Background()
	if got, err := f.is.Get(ctx, f.acme.ID, blocked.Number); err != nil || !slices.Equal(got.Blockers, []issues.Blocker{{ID: blocker.ID, Number: blocker.Number, RepositoryID: f.website.ID}}) {
		t.Errorf("Get() = %v, %v; want the open blocker with its repository", got.Blockers, err)
	}
	if got, err := f.is.ByID(ctx, blocked.ID); err != nil || !slices.Equal(got.Blockers, []issues.Blocker{{ID: blocker.ID, Number: blocker.Number, RepositoryID: f.website.ID}}) {
		t.Errorf("ByID() = %v, %v; want the open blocker with its repository", got.Blockers, err)
	}
	blocker.Status, blocker.ClosedAt = issues.StatusDelivered, &now
	if _, err := f.is.Update(ctx, f.olivia, blocker, blocker.Version, nil); err != nil {
		t.Fatal(err)
	}
	if list, _, err := f.is.List(ctx, f.acme.ID, issues.Query{Limit: 10}); err != nil || len(list) != 3 ||
		len(list[1].Blockers) != 0 {
		t.Errorf("List() = %+v, %v; want no blocker once the blocker closed", list, err)
	}
}

func TestIssueStoreUnrelate(t *testing.T) {
	t.Parallel()
	f, blocker, blocked, other, blocks := relatedIssues(t)
	ctx := context.Background()
	for _, want := range []bool{true, false} {
		if removed, err := f.is.Unrelate(ctx, f.olivia, blocks); err != nil || removed != want {
			t.Errorf("Unrelate() = %t, %v; want %t", removed, err, want)
		}
	}
	if err := f.is.Delete(ctx, f.olivia, other, other.Version); err != nil {
		t.Fatal(err)
	}
	events, err := f.is.Activity(ctx, blocked.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"issue.relation_added blocked_by " + blocker.ID.String() + " " + f.website.ID.String(),
		"issue.relation_added related " + other.ID.String() + " " + uuid.Nil.String() + " deleted",
		"issue.relation_removed blocked_by " + blocker.ID.String() + " " + f.website.ID.String(),
	}
	if got := relationLines(events); !slices.Equal(got, want) {
		t.Errorf("Activity() relations = %q, want %q", got, want)
	}
}

// relationNames are list's relations as their issue names them, such as "blocks ACME-2".
func relationNames(list []issues.Relation) []string {
	var names []string
	for _, r := range list {
		names = append(names, string(r.Kind)+" "+r.Issue.Identifier())
	}
	return names
}

// relationLines are the events of relations among events: each its kind, the relation, the other issue and its
// repository, and whether that issue was deleted since.
func relationLines(events []issues.Event) []string {
	var lines []string
	for _, e := range events {
		if r := e.Relation; r != nil {
			lines = append(lines, strings.Join([]string{e.Kind, string(r.Kind), r.Issue.ID.String(), r.Issue.RepositoryID.String()}, " ")+
				map[bool]string{true: " deleted"}[r.IssueDeleted])
		}
	}
	return lines
}

func TestIssueStoreRelationRules(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	duplicate, original, another := f.create(t, f.newIssue("Login fails")), f.create(t, f.newIssue("Fix the login")), f.create(t, f.newIssue("Tidy"))
	if err := f.is.Relate(ctx, f.olivia, issues.Pair{OrgID: f.acme.ID, From: related(duplicate), To: related(original), Kind: issues.RelationDuplicates}); err != nil {
		t.Fatal(err)
	}
	// An issue duplicates one issue at most, which the database holds too.
	if err := f.is.Relate(ctx, f.olivia, issues.Pair{OrgID: f.acme.ID, From: related(duplicate), To: related(another), Kind: issues.RelationDuplicates}); err == nil {
		t.Error("a second original passed")
	}
	// The table keeps a relation under the name of its from side alone.
	if _, err := f.pool.Exec(ctx, "INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind) VALUES ($1, $2, $3, 'blocked_by')",
		another.ID, original.ID, f.acme.ID); err == nil {
		t.Error("kind blocked_by passed; want a violated check")
	}
	if err := f.is.Transact(ctx, f.olivia, func(ctx context.Context) error { return f.is.Lock(ctx, original.ID, duplicate.ID) }); err != nil {
		t.Errorf("Lock() = %v", err)
	}
	var event string
	if err := f.pool.QueryRow(ctx, "SELECT event::text FROM recent_events WHERE kind = 'issue.changed' AND event -> 'issue' ->> 'id' = $1 ORDER BY id DESC LIMIT 1",
		original.ID.String()).Scan(&event); err != nil || !strings.Contains(event, `"action": "relation_added"`) {
		t.Errorf("the original's webhook event = %s, %v; want action relation_added", event, err)
	}
}

// TestIssueRelationsMigrationDown checks that rolling migration 00161 back forgets the relations and their events, and
// makes a Duplicate issue Canceled, still closed. Its activity says Canceled where it said Duplicate.
func TestIssueRelationsMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	duplicate, original, actor := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", actor)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, title, status, closed_at) VALUES ($1, $2, $4, 1, 'Again', 'duplicate', now()), "+
		"($3, $2, $4, 2, 'First', 'todo', NULL)", duplicate, org, original, insertRepository(ctx, t, pool, org))
	exec(ctx, t, pool, "INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind) VALUES ($1, $2, $3, 'duplicates')", duplicate, original, org)
	exec(ctx, t, pool, "INSERT INTO events (actor_id, org_id, kind, subject_id, details) VALUES ($1, $2, 'issue.changed', $3, $4::jsonb), "+
		"($1, $2, 'issue.relation_added', $3, '{}'), ($1, $2, 'issue.relation_added', $5, '{}')",
		actor, org, duplicate, `{"changes": [{"field": "title", "from": "a", "to": "b"}, {"field": "status", "from": "todo", "to": "duplicate"}]}`, original)
	if _, err := newSchema(t, pool, migrations.FS, migrations.Go...).provider.DownTo(ctx, 160); err != nil {
		t.Fatalf("rolling 00161 back = %v", err)
	}
	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "the duplicate", query: "SELECT status || ' ' || (closed_at IS NOT NULL)::text FROM issues WHERE id = '" + duplicate.String() + "'", want: "canceled true"},
		{name: "a change to Duplicate", query: "SELECT details -> 'changes' ->> 1 FROM events WHERE subject_id = '" + duplicate.String() + "'",
			want: `{"to": "canceled", "from": "todo", "field": "status"}`},
		{name: "a change of another field", query: "SELECT details -> 'changes' ->> 0 FROM events WHERE subject_id = '" + duplicate.String() + "'",
			want: `{"to": "b", "from": "a", "field": "title"}`},
		{name: "the relations' events", query: "SELECT count(*)::text FROM events WHERE kind LIKE 'issue.relation_%'", want: "0"},
		{name: "the relations", query: "SELECT count(*)::text FROM information_schema.tables WHERE table_name = 'issue_relations'", want: "0"},
	}
	for _, tt := range tests {
		var got string
		if err := pool.QueryRow(ctx, tt.query).Scan(&got); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE issues SET status = 'duplicate' WHERE id = $1", original); err == nil {
		t.Error("status duplicate passed after the rollback; want a violated check")
	}
}
