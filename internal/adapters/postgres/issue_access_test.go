package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// shareIssue has Olivia give principalID role on issue.
func shareIssue(t *testing.T, s *IssueStore, by uuid.UUID, issue issues.Issue, principalID, roleID uuid.UUID) {
	t.Helper()
	if err := s.Share(context.Background(), by, issue, principalID, roleID); err != nil {
		t.Fatal(err)
	}
}

// TestIssueShare shares one issue of the repository secret, which Max and Nia, Acme's members, hold nothing on, and
// checks what each holds after every step, and which issues Issues lists for them.
func TestIssueShare(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	read, write := []string{issues.PermRead}, []string{issues.PermRead, issues.PermWrite}
	for _, step := range []struct {
		name string
		do   func() error
		err  error
		max  []string
	}{
		{name: "to begin with", do: func() error { return nil }},
		{name: "shared to edit", do: func() error { return f.is.Share(ctx, f.olivia, f.secret, f.max, auth.RoleIssueEditor) }, max: write},
		{name: "then to read", do: func() error { return f.is.Share(ctx, f.olivia, f.secret, f.max, auth.RoleIssueReader) }, max: read},
		{name: "shared with someone who isn't there", do: func() error { return f.is.Share(ctx, f.olivia, f.secret, uuid.New(), auth.RoleIssueReader) },
			err: issues.ErrGranteeNotFound, max: read},
		{name: "moved", do: func() error {
			if _, err := f.pool.Exec(ctx, "UPDATE issues SET repo_id = $1 WHERE id = $2", f.repoFixture.website.ID, f.secret.ID); err != nil {
				return fmt.Errorf("moving the issue: %w", err)
			}
			return nil
		}, max: read},
		{name: "taken back", do: func() error { return f.is.Unshare(ctx, f.olivia, f.secret, f.max) }},
		{name: "taken back again", do: func() error { return f.is.Unshare(ctx, f.olivia, f.secret, f.max) }, err: issues.ErrGranteeNotFound},
	} {
		if err := step.do(); !errors.Is(err, step.err) {
			t.Fatalf("%s: %v, want %v", step.name, err, step.err)
		}
		got, err := f.orgs.Permissions(ctx, f.max, auth.ScopeIssue, f.secret.ID)
		if err != nil || !slices.Equal(got, step.max) {
			t.Errorf("%s: Permissions() = %v, %v, want %v", step.name, got, err, step.max)
		}
		for _, permission := range write {
			var want []uuid.UUID
			if slices.Contains(step.max, permission) {
				want = []uuid.UUID{f.secret.ID}
			}
			if got, err := f.orgs.Issues(ctx, []uuid.UUID{f.max}, f.acme.ID, permission); err != nil || !slices.Equal(got, want) {
				t.Errorf("%s: Issues(%s) = %v, %v, want %v", step.name, permission, got, err, want)
			}
		}
	}
	for kind, want := range map[string]int{"issue.shared": 2, "issue.unshared": 1} {
		if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = $1 AND org_id = $2", kind, f.acme.ID); n != want {
			t.Errorf("%d events %s, want %d", n, kind, want)
		}
	}
}

// TestIssuesForTasks checks that an agent on a task reaches a single issue that it or its assigner was given only when
// the other holds the permission there too: Scout, who develops website, was given secret's issue, Olivia owns Acme, and
// Max was given website's issue.
func TestIssuesForTasks(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	shareIssue(t, f.is, f.olivia, f.secret, f.scout.ID, auth.RoleIssueReader)
	shareIssue(t, f.is, f.olivia, f.website, f.max, auth.RoleIssueReader)
	for _, tc := range []struct {
		name string
		ids  []uuid.UUID
		want []uuid.UUID
	}{
		{"the agent itself", []uuid.UUID{f.scout.ID}, []uuid.UUID{f.secret.ID}},
		{"on a task of the Owner's", []uuid.UUID{f.scout.ID, f.olivia}, []uuid.UUID{f.secret.ID}},
		{"on a task of someone who doesn't read it, and was given one the agent reads", []uuid.UUID{f.scout.ID, f.max}, []uuid.UUID{f.website.ID}},
	} {
		if got, err := f.orgs.Issues(context.Background(), tc.ids, f.acme.ID, issues.PermRead); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: Issues() = %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
}

// TestIssueGrants lists whom an issue is shared with, and checks that an artifact open on it opens to them, and that
// their roles go with their membership and with the issue.
func TestIssueGrants(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	f.attach(t, f.secret, true)
	shareIssue(t, f.is, f.olivia, f.secret, f.max, auth.RoleIssueEditor)
	shareIssue(t, f.is, f.olivia, f.secret, f.scout.ID, auth.RoleIssueReader)
	shareIssue(t, f.is, f.olivia, f.website, f.max, auth.RoleIssueReader)
	f.holds(t, "the agent", f.scout.ID, f.planID, "artifacts.read")

	granted := func(want ...uuid.UUID) {
		t.Helper()
		grants, err := f.is.Grants(ctx, f.acme.ID, f.secret.ID)
		got := make([]uuid.UUID, 0, len(grants))
		for _, g := range grants {
			got = append(got, g.Principal.ID)
			if wantRole := map[uuid.UUID]issues.Role{f.max: issues.RoleEditor, f.scout.ID: issues.RoleReader}[g.Principal.ID]; g.Role != wantRole || g.Principal.DisplayName == "" {
				t.Errorf("Grants() has %+v, want %s with its name", g, wantRole)
			}
		}
		slices.SortFunc(got, compareIDs)
		slices.SortFunc(want, compareIDs)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("Grants() = %v, %v, want %v", got, err, want)
		}
	}
	granted(f.max, f.scout.ID)
	must(t, f.orgs.Leave(ctx, f.olivia, f.acme.ID, f.max, now))
	granted(f.scout.ID)
	if n := count(t, f.pool, "SELECT count(*) FROM grants WHERE scope = 'issue' AND principal_id = $1", f.max); n != 0 {
		t.Errorf("%d grants on issues remain to the member removed", n)
	}
	must(t, f.is.Delete(ctx, f.olivia, f.secret, f.secret.Version))
	if n := count(t, f.pool, "SELECT count(*) FROM grants WHERE scope = 'issue'"); n != 0 {
		t.Errorf("%d grants remain on the issue deleted", n)
	}
	if err := f.is.Share(ctx, f.olivia, f.secret, f.scout.ID, auth.RoleIssueReader); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Share() of the issue deleted = %v, want %v", err, issues.ErrNotFound)
	}
}

func compareIDs(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }

// TestIssueListOfSingleIssues lists what someone given single issues sees. Epic ACME-1 is secret's, ACME-2 in it
// website's, ACME-3 in it secret's, and ACME-4, secret's, relates to ACME-2.
func TestIssueListOfSingleIssues(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	add := func(title string, kind issues.Kind, repoID uuid.UUID, epic *issues.Issue) issues.Issue {
		issue := f.newIssue(title)
		issue.Kind, issue.Repository = kind, &issues.Repository{ID: repoID}
		if epic != nil {
			rel := related(*epic)
			issue.Epic = &rel
		}
		return f.create(t, issue)
	}
	epic := add("Launch", issues.KindEpic, f.secret.ID, nil)
	site := add("Write the page", issues.KindIssue, f.website.ID, &epic)
	key := add("Rotate the key", issues.KindIssue, f.secret.ID, &epic)
	news := add("Tell the press", issues.KindIssue, f.secret.ID, nil)
	must(t, f.is.Relate(context.Background(), f.olivia, issues.Pair{OrgID: f.acme.ID, From: related(news), To: related(site), Kind: issues.RelationRelated}))
	scoped := func(q issues.Query, scopeIDs ...uuid.UUID) issues.Query {
		q.ScopeIDs, q.ReadableIDs, q.EpicsListed = append([]uuid.UUID{}, scopeIDs...), []uuid.UUID{f.website.ID}, true
		return q
	}
	byEpic := func(q issues.Query) issues.Query { q.GroupBy = []issues.Property{issues.PropertyEpic}; return q }
	sorted := func(q issues.Query) issues.Query {
		q.Sort = []issues.SortKey{{Property: issues.PropertyEpic}, {Property: issues.PropertyIdentifier}}
		return q
	}
	inEpic := f.where(cond(issues.PropertyEpic, issues.OperatorAnyOf, "1"))
	toNews := f.where(cond(issues.PropertyRelations, issues.OperatorAnyOf, news.ID.String()))
	runListCases(t, f, []listCase{
		{name: "nothing", q: scoped(f.where()), want: []int{}},
		{name: "one issue", q: scoped(f.where(), key.ID), want: []int{3}},
		{name: "a repository and one issue of another", q: scoped(f.where(), f.website.ID, key.ID), want: []int{3, 2}},
		{name: "a repository and one issue of its own", q: scoped(f.where(), f.website.ID, site.ID), want: []int{2}},
		{name: "in an epic they read", q: scoped(inEpic, epic.ID, key.ID), want: []int{3}},
		{name: "in an epic they don't", q: scoped(inEpic, key.ID), want: []int{}},
		{name: "related to an issue they read", q: scoped(toNews, site.ID, news.ID), want: []int{2}},
		{name: "related to an issue they don't", q: scoped(toNews, site.ID), want: []int{}},
		{name: "grouped by an epic they read", q: byEpic(scoped(f.where(), epic.ID, key.ID)), want: []int{3, 1}, groups: [][]string{{"1"}, {issues.ValueNone}}},
		{name: "grouped by an epic they don't", q: byEpic(scoped(f.where(), key.ID)), want: []int{3}, groups: [][]string{{issues.ValueNone}}},
		{name: "sorted by epic", q: sorted(scoped(f.where(), epic.ID, news.ID, key.ID)), want: []int{3, 1, 4}},
	})

	tallies, err := f.is.Tallies(context.Background(), f.acme.ID, []uuid.UUID{epic.ID, site.ID, key.ID, news.ID})
	slices.SortFunc(tallies[epic.ID], func(a, b issues.Tally) int { return compareIDs(a.RepositoryID, b.RepositoryID) })
	want := []issues.Tally{{RepositoryID: f.website.ID, Progress: issues.Progress{IssueCount: 1}}, {RepositoryID: f.secret.ID, Progress: issues.Progress{IssueCount: 1}}}
	slices.SortFunc(want, func(a, b issues.Tally) int { return compareIDs(a.RepositoryID, b.RepositoryID) })
	if err != nil || len(tallies) != 1 || !slices.Equal(tallies[epic.ID], want) {
		t.Errorf("Tallies() = %+v, %v, want the epic's two, %+v", tallies, err, want)
	}
}

// TestIssueGrantsMigrationDown checks that rolling migration 00185 back takes back what was shared, and that migrating
// up again works.
func TestIssueGrantsMigrationDown(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	f.attach(t, f.secret, true)
	shareIssue(t, f.is, f.olivia, f.secret, f.scout.ID, auth.RoleIssueReader)
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 184); err != nil {
		t.Fatalf("rolling 00185 back = %v", err)
	}
	f.holds(t, "the agent, rolled back", f.scout.ID, f.planID)
	if n := count(t, f.pool, "SELECT count(*) FROM grants WHERE scope = 'issue'") + count(t, f.pool, "SELECT count(*) FROM roles WHERE scope = 'issue'"); n != 0 {
		t.Errorf("%d roles and grants on issues kept, want none", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
}
