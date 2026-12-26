package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

type issueFixture struct {
	*repoFixture
	is *IssueStore
}

func newIssueFixture(t *testing.T) *issueFixture {
	t.Helper()
	f := &issueFixture{repoFixture: newRepoFixture(t)}
	f.is = NewIssueStore(f.pool)
	return f
}

// newIssue is an issue of Acme's titled title, created by Olivia.
func (f *issueFixture) newIssue(title string) issues.Issue {
	return issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: title, Status: issues.StatusBacklog,
		CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now, Version: 1}
}

func (f *issueFixture) create(t *testing.T, issue issues.Issue) issues.Issue {
	t.Helper()
	created, err := f.is.Create(context.Background(), f.olivia, issue)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestIssueKeys(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	ctx := context.Background()
	org, err := f.s.ByID(ctx, f.acme.ID)
	if err != nil || org.IssueKey != "ACME" {
		t.Fatalf("ByID() = %+v, %v; want key ACME, the slug's default", org, err)
	}
	// An organization the database makes without a key, as the seeds do, takes its slug's default too.
	for slug, want := range map[string]string{"globex-corp": "GLOBE", "2fa-co": "FA", "42": "ISSUE"} {
		var key string
		if err := f.pool.QueryRow(ctx, "INSERT INTO organizations (id, slug, name, membership_role_id) VALUES ($1, $2, 'x', $3) RETURNING issue_key",
			uuid.New(), slug, auth.RoleMember).Scan(&key); err != nil || key != want || orgs.DefaultIssueKey(slug) != want {
			t.Errorf("slug %s: key %q, %v; DefaultIssueKey() = %q; want %q", slug, key, err, orgs.DefaultIssueKey(slug), want)
		}
	}
	org.IssueKey = "ACM2"
	if _, err := f.s.Update(ctx, f.olivia, org, orgs.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.ByID(ctx, f.acme.ID); err != nil || got.IssueKey != "ACM2" {
		t.Errorf("ByID() after Update() = %+v, %v; want key ACM2", got, err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE organizations SET issue_key = 'acme' WHERE id = $1", f.acme.ID); err == nil {
		t.Error("a lowercase issue key was kept")
	}
}

func TestIssueStoreCreate(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	first := f.newIssue("Show pushes")
	first.Assignee, first.Repository, first.Estimate = &issues.Principal{ID: f.max}, &issues.Repository{ID: f.website.ID}, issues.EstimateM
	got := f.create(t, first)
	if got.Number != 1 || got.Key != "ACME" || got.OrgSlug != "acme" || got.Identifier() != "ACME-1" || got.Estimate != issues.EstimateM || got.Assignee == nil ||
		got.Assignee.DisplayName == "" || got.Repository == nil || got.Repository.Slug != "website" || got.CreatedBy == nil ||
		got.CreatedBy.ID != f.olivia || got.Version != 1 || got.Status != issues.StatusBacklog ||
		wrongUsername(t, f.pool, got.Assignee.ID, got.Assignee.Username) || wrongUsername(t, f.pool, f.olivia, got.CreatedBy.Username) {
		t.Fatalf("Create() = %+v", got)
	}
	// Issues created at once take numbers one after another.
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Go(func() {
			_, err := f.is.Create(ctx, f.olivia, f.newIssue("At once"))
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	page, more, err := f.is.List(ctx, f.acme.ID, issues.Query{Limit: 10})
	if err != nil || more || len(page) != 6 {
		t.Fatalf("List() = %d issues, %v, %v", len(page), more, err)
	}
	var numbers []int
	for _, i := range page {
		numbers = append(numbers, i.Number)
	}
	if !slices.Equal(numbers, []int{6, 5, 4, 3, 2, 1}) {
		t.Errorf("numbers = %v, want 6 to 1", numbers)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'issue.created' AND org_id = $1 AND actor_id = $2", f.acme.ID, f.olivia); n != 6 {
		t.Errorf("%d issue.created events, want 6", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'issues' AND principal_id = $1", f.olivia); n != 6 {
		t.Errorf("%d audit rows of issues by Olivia, want 6", n)
	}
	if _, err := f.is.Get(ctx, f.acme.ID, 7); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Get(7) = %v, want %v", err, issues.ErrNotFound)
	}
	if _, err := f.is.Get(ctx, uuid.New(), 1); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("another organization's Get(1) = %v, want %v", err, issues.ErrNotFound)
	}
}

// listedIssues is newIssueFixture with three of Acme's issues: ACME-1, "Fix the 100% login", of secret, assigned to
// Max, high and m, labelled bug; ACME-2, "Write docs", of website, labelled bug and ui; and ACME-3, "Done already", of
// secret, Delivered.
func listedIssues(t *testing.T) (f *issueFixture, bug, ui issues.Label) {
	t.Helper()
	f = newIssueFixture(t)
	bug, ui = f.newLabel(t, "bug", issues.ColorRed), f.newLabel(t, "ui", issues.ColorBlue)
	login := f.newIssue("Fix the 100% login")
	login.Repository = &issues.Repository{ID: f.secret.ID}
	login.Assignee, login.Priority, login.Estimate = &issues.Principal{ID: f.max}, issues.PriorityHigh, issues.EstimateM
	login.Labels = []issues.IssueLabel{{ID: bug.ID}}
	f.create(t, login)
	docs := f.newIssue("Write docs")
	docs.Description = "About the login page"
	docs.Labels = []issues.IssueLabel{{ID: bug.ID}, {ID: ui.ID}}
	f.create(t, docs)
	done := f.newIssue("Done already")
	done.Repository, done.Status, done.ClosedAt = &issues.Repository{ID: f.secret.ID}, issues.StatusDelivered, &now
	f.create(t, done)
	return f, bug, ui
}

// where is a query of the issues that meet every one of conditions, in the repositories everyone reads.
func (f *issueFixture) where(conditions ...issues.Condition) issues.Query {
	return issues.Query{Filter: issues.Filter{Match: issues.MatchAll, Conditions: conditions}, ReadableIDs: []uuid.UUID{f.website.ID, f.secret.ID}}
}

func cond(p issues.Property, o issues.Operator, values ...string) issues.Condition {
	return issues.Condition{Property: p, Operator: o, Values: values}
}

// listCase is a query of the store's list, with the numbers of the issues it lists, and their groups when it groups.
type listCase struct {
	name   string
	q      issues.Query
	want   []int
	groups [][]string
}

// with is q after change.
func with(q issues.Query, change func(q *issues.Query)) issues.Query {
	change(&q)
	return q
}

// runListCases lists each case's query from f's issues and checks what it lists, and that Groups counts as many issues.
func runListCases(t *testing.T, f *issueFixture, cases []listCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.q.Limit == 0 {
				tc.q.Limit = 10
			}
			got, _, err := f.is.List(context.Background(), f.acme.ID, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			numbers, groups := []int{}, [][]string{}
			for _, i := range got {
				numbers, groups = append(numbers, i.Number), append(groups, i.Group)
			}
			if !slices.Equal(numbers, tc.want) {
				t.Errorf("numbers = %v, want %v", numbers, tc.want)
			}
			if tc.groups != nil && !slices.EqualFunc(groups, tc.groups, slices.Equal) {
				t.Errorf("groups = %v, want %v", groups, tc.groups)
			}
			checkCount(t, f, tc.q, numbers)
		})
	}
}

// checkCount checks that Groups counts each issue of numbers, those q lists, once. It checks nothing of a query for one
// group or a later page, which Groups leaves out.
func checkCount(t *testing.T, f *issueFixture, q issues.Query, numbers []int) {
	t.Helper()
	if len(q.Group) > 0 || q.Offset > 0 {
		return
	}
	slices.Sort(numbers)
	groups, err := f.is.Groups(context.Background(), f.acme.ID, q)
	if err != nil || groups.Count != len(slices.Compact(numbers)) {
		t.Errorf("Groups() counts %d, %v; want each of issues %v once", groups.Count, err, numbers)
	}
}

func TestIssueStoreFilters(t *testing.T) {
	t.Parallel()
	f, bug, ui := listedIssues(t)
	website, maxID := f.website.ID, f.max.String()
	later, earlier := now.Add(time.Hour).Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339)
	runListCases(t, f, []listCase{
		{"every issue", f.where(), []int{3, 2, 1}, nil},
		{"open", f.where(cond(issues.PropertyStatus, issues.OperatorAnyOf, "backlog", "todo")), []int{2, 1}, nil},
		{"Max's", f.where(cond(issues.PropertyAssignee, issues.OperatorAnyOf, maxID)), []int{1}, nil},
		{"nobody's", f.where(cond(issues.PropertyAssignee, issues.OperatorAnyOf, issues.ValueNone)), []int{3, 2}, nil},
		{"not Max's", f.where(cond(issues.PropertyAssignee, issues.OperatorNoneOf, maxID)), []int{3, 2}, nil},
		{"of website", f.where(cond(issues.PropertyRepository, issues.OperatorAnyOf, website.String())), []int{2}, nil},
		{"of no repository, when the viewer reads every one", f.where(cond(issues.PropertyRepository, issues.OperatorIsNotSet)), []int{}, nil},
		{"about website, which the viewer doesn't read", with(f.where(cond(issues.PropertyRepository, issues.OperatorAnyOf, website.String())),
			func(q *issues.Query) { q.ReadableIDs = []uuid.UUID{} }), []int{}, nil},
		{"about no repository the viewer reads", with(f.where(cond(issues.PropertyRepository, issues.OperatorIsNotSet)),
			func(q *issues.Query) { q.ReadableIDs = []uuid.UUID{} }), []int{3, 2, 1}, nil},
		{"of the repositories whose issues the viewer reads", with(f.where(), func(q *issues.Query) { q.RepositoryIDs = []uuid.UUID{website} }), []int{2}, nil},
		{"of no repositories", with(f.where(), func(q *issues.Query) { q.RepositoryIDs = []uuid.UUID{} }), []int{}, nil},
		{"kept to website", with(f.where(), func(q *issues.Query) { q.RepositoryID = &website }), []int{2}, nil},
		{"labelled bug", f.where(cond(issues.PropertyLabels, issues.OperatorAnyOf, bug.ID.String())), []int{2, 1}, nil},
		{"labelled bug and ui", f.where(cond(issues.PropertyLabels, issues.OperatorAnyOf, bug.ID.String()),
			cond(issues.PropertyLabels, issues.OperatorAnyOf, ui.ID.String())), []int{2}, nil},
		{"not labelled ui", f.where(cond(issues.PropertyLabels, issues.OperatorNoneOf, ui.ID.String())), []int{3, 1}, nil},
		{"with no labels", f.where(cond(issues.PropertyLabels, issues.OperatorIsNotSet)), []int{3}, nil},
		{"with no priority", f.where(cond(issues.PropertyPriority, issues.OperatorAnyOf, issues.ValueNone)), []int{3, 2}, nil},
		{"high", f.where(cond(issues.PropertyPriority, issues.OperatorAnyOf, "high")), []int{1}, nil},
		{"sized m", f.where(cond(issues.PropertyEstimate, issues.OperatorAnyOf, "m")), []int{1}, nil},
		{"by Olivia", f.where(cond(issues.PropertyCreator, issues.OperatorAnyOf, f.olivia.String())), []int{3, 2, 1}, nil},
		{"text in the title or description", f.where(cond(issues.PropertyText, issues.OperatorContains, "LOGIN")), []int{2, 1}, nil},
		{"a literal percent", f.where(cond(issues.PropertyText, issues.OperatorContains, "100%")), []int{1}, nil},
		{"a wildcard that isn't", f.where(cond(issues.PropertyText, issues.OperatorContains, "_")), []int{}, nil},
		{"an identifier", f.where(cond(issues.PropertyText, issues.OperatorContains, "acme-3")), []int{3}, nil},
		{"by number", f.where(cond(issues.PropertyIdentifier, issues.OperatorAnyOf, "1", "3")), []int{3, 1}, nil},
		{"by none of the numbers", f.where(cond(issues.PropertyIdentifier, issues.OperatorNoneOf, "2")), []int{3, 1}, nil},
		{"closed", f.where(cond(issues.PropertyClosed, issues.OperatorIsSet)), []int{3}, nil},
		{"closed before later", f.where(cond(issues.PropertyClosed, issues.OperatorBefore, later)), []int{3}, nil},
		{"closed after later", f.where(cond(issues.PropertyClosed, issues.OperatorAfter, later)), []int{}, nil},
		{"closed after earlier", f.where(cond(issues.PropertyClosed, issues.OperatorAfter, earlier)), []int{3}, nil},
		{"created after earlier", f.where(cond(issues.PropertyCreated, issues.OperatorAfter, earlier)), []int{3, 2, 1}, nil},
		{"any of Delivered or Max's", with(f.where(cond(issues.PropertyStatus, issues.OperatorAnyOf, "delivered"), cond(issues.PropertyAssignee,
			issues.OperatorAnyOf, maxID)), func(q *issues.Query) { q.Filter.Match = issues.MatchAny }), []int{3, 1}, nil},
	})
}

func TestIssueStoreOrder(t *testing.T) {
	t.Parallel()
	f, bug, ui := listedIssues(t)
	maxID := f.max.String()
	runListCases(t, f, []listCase{
		{"by title", with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: issues.PropertyTitle}} }), []int{3, 1, 2}, nil},
		{"by title, from the last", with(f.where(), func(q *issues.Query) {
			q.Sort = []issues.SortKey{{Property: issues.PropertyTitle, Descending: true}}
		}), []int{2, 1, 3}, nil},
		{"by status in workflow order", with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: issues.PropertyStatus}} }),
			[]int{2, 1, 3}, nil},
		{"by priority, none last both ways", with(f.where(), func(q *issues.Query) {
			q.Sort = []issues.SortKey{{Property: issues.PropertyPriority, Descending: true}}
		}), []int{1, 3, 2}, nil},
		{"by priority, then by title", with(f.where(), func(q *issues.Query) {
			q.Sort = []issues.SortKey{{Property: issues.PropertyPriority}, {Property: issues.PropertyTitle}}
		}), []int{1, 3, 2}, nil},
		{"grouped by labels, once in each", with(f.where(), func(q *issues.Query) { q.GroupBy = []issues.Property{issues.PropertyLabels} }),
			[]int{2, 1, 2, 3}, [][]string{{bug.ID.String()}, {bug.ID.String()}, {ui.ID.String()}, {issues.ValueNone}}},
		{"grouped by status, then by assignee", with(f.where(), func(q *issues.Query) {
			q.GroupBy = []issues.Property{issues.PropertyStatus, issues.PropertyAssignee}
		}), []int{1, 2, 3}, [][]string{{"backlog", maxID}, {"backlog", issues.ValueNone}, {"delivered", issues.ValueNone}}},
		{"one group", with(f.where(), func(q *issues.Query) {
			q.GroupBy, q.Group = []issues.Property{issues.PropertyLabels}, []string{ui.ID.String()}
		}), []int{2}, [][]string{{ui.ID.String()}}},
		{"a whole group of the first level", with(f.where(), func(q *issues.Query) {
			q.GroupBy, q.Group = []issues.Property{issues.PropertyStatus, issues.PropertyAssignee}, []string{"backlog"}
		}), []int{1, 2}, [][]string{{"backlog", maxID}, {"backlog", issues.ValueNone}}},
		{"from the second", with(f.where(), func(q *issues.Query) { q.Offset = 1 }), []int{2, 1}, nil},
	})
	page, more, err := f.is.List(context.Background(), f.acme.ID, with(f.where(), func(q *issues.Query) { q.Limit = 2 }))
	if err != nil || !more || len(page) != 2 {
		t.Errorf("List(limit 2) = %d, %v, %v; want 2 and more", len(page), more, err)
	}
}

// sortedIssues is newIssueFixture with four of Acme's issues, whose values of each property a list sorts by differ, but
// for those a tie puts newest first. ACME-4 has no priority, estimate or assignee.
func sortedIssues(t *testing.T) *issueFixture {
	t.Helper()
	f := newIssueFixture(t)
	hours := func(n int) time.Time { return now.Add(time.Duration(n) * time.Hour) }
	early, late := hours(1), hours(2)
	for n, issue := range []issues.Issue{
		{Title: "bravo", Status: issues.StatusInProgress, Priority: issues.PriorityLow, Estimate: issues.EstimateS, Assignee: &issues.Principal{ID: f.olivia},
			CreatedBy: &issues.Principal{ID: f.max}, Repository: &issues.Repository{ID: f.website.ID}, CreatedAt: hours(2)},
		{Title: "Charlie", Status: issues.StatusBacklog, Priority: issues.PriorityUrgent, Estimate: issues.EstimateXL, Assignee: &issues.Principal{ID: f.max},
			CreatedBy: &issues.Principal{ID: f.olivia}, Repository: &issues.Repository{ID: f.secret.ID}, CreatedAt: hours(0)},
		{Title: "alpha", Status: issues.StatusDuplicate, Priority: issues.PriorityMedium, Estimate: issues.EstimateXS, CreatedBy: &issues.Principal{ID: f.max},
			Repository: &issues.Repository{ID: f.website.ID}, CreatedAt: hours(3), ClosedAt: &early},
		{Title: "delta", Status: issues.StatusDelivered, CreatedBy: &issues.Principal{ID: f.olivia},
			Repository: &issues.Repository{ID: f.website.ID}, CreatedAt: hours(1), ClosedAt: &late},
	} {
		issue.ID, issue.OrgID, issue.Kind, issue.Version = uuid.Must(uuid.NewV7()), f.acme.ID, issues.KindIssue, 1
		f.create(t, issue)
		updatedAt := hours([]int{1, 3, 0, 2}[n])
		if _, err := f.pool.Exec(context.Background(), "UPDATE issues SET updated_at = $1 WHERE id = $2", updatedAt, issue.ID); err != nil {
			t.Fatal(err)
		}
	}
	for id, name := range map[uuid.UUID]string{f.olivia: "Olivia", f.max: "max"} {
		if _, err := f.pool.Exec(context.Background(), "UPDATE principals SET display_name = $1 WHERE id = $2", name, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.pool.Exec(context.Background(), "UPDATE repositories SET name = slug WHERE org_id = $1", f.acme.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestIssueStoreSorts(t *testing.T) {
	t.Parallel()
	f := sortedIssues(t)
	orders := map[issues.Property]struct{ ascending, descending []int }{
		issues.PropertyIdentifier: {[]int{1, 2, 3, 4}, []int{4, 3, 2, 1}},
		issues.PropertyTitle:      {[]int{3, 1, 2, 4}, []int{4, 2, 1, 3}},
		issues.PropertyStatus:     {[]int{2, 1, 4, 3}, []int{3, 4, 1, 2}},
		issues.PropertyPriority:   {[]int{1, 3, 2, 4}, []int{2, 3, 1, 4}},
		issues.PropertyEstimate:   {[]int{3, 1, 2, 4}, []int{2, 1, 3, 4}},
		issues.PropertyAssignee:   {[]int{2, 1, 4, 3}, []int{1, 2, 4, 3}},
		issues.PropertyCreator:    {[]int{3, 1, 4, 2}, []int{4, 2, 3, 1}},
		issues.PropertyRepository: {[]int{2, 4, 3, 1}, []int{4, 3, 1, 2}},
		issues.PropertyEpic:       {[]int{4, 3, 2, 1}, []int{4, 3, 2, 1}}, // none is in one: TestIssueStoreListsEpics
		issues.PropertyCreated:    {[]int{2, 4, 1, 3}, []int{3, 1, 4, 2}},
		issues.PropertyUpdated:    {[]int{3, 1, 4, 2}, []int{2, 4, 1, 3}},
		issues.PropertyClosed:     {[]int{3, 4, 2, 1}, []int{4, 3, 2, 1}},
	}
	var cases []listCase
	for _, p := range issues.SortProperties {
		order, ok := orders[p]
		if !ok {
			t.Errorf("no order to check for property %s", p)
		}
		cases = append(cases,
			listCase{string(p), with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: p}} }), order.ascending, nil},
			listCase{string(p) + ", descending", with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: p, Descending: true}} }),
				order.descending, nil})
	}
	runListCases(t, f, cases)
}

// TestIssueStoreStatusOrder keeps an issue in every status, and lists them by status in the order of issues.Statuses.
func TestIssueStoreStatusOrder(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	numbers := make([]int, 0, len(issues.Statuses))
	for n, status := range slices.Backward(issues.Statuses) {
		issue := f.newIssue(string(status))
		issue.Status = status
		if status.Closed() {
			issue.ClosedAt = &now
		}
		f.create(t, issue)
		numbers = append(numbers, n+1)
	}
	runListCases(t, f, []listCase{{"every status", with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: issues.PropertyStatus}} }), numbers, nil}})
}

func TestIssueStoreGroupOrder(t *testing.T) {
	t.Parallel()
	f := sortedIssues(t)
	for _, tt := range []struct {
		property issues.Property
		want     []string
		numbers  []int
	}{
		{issues.PropertyStatus, []string{"backlog", "in_progress", "delivered", "duplicate"}, []int{2, 1, 4, 3}},
		{issues.PropertyPriority, []string{"urgent", "medium", "low", issues.ValueNone}, []int{2, 3, 1, 4}},
		{issues.PropertyEstimate, []string{"xs", "s", "xl", issues.ValueNone}, []int{3, 1, 2, 4}},
	} {
		q := with(f.where(), func(q *issues.Query) { q.GroupBy = []issues.Property{tt.property} })
		listed, counted := [][]string{}, []groupCount{}
		for _, value := range tt.want {
			listed, counted = append(listed, []string{value}), append(counted, groupCount{value, 1, nil})
		}
		runListCases(t, f, []listCase{{"by " + string(tt.property), q, tt.numbers, listed}})
		groups, err := f.is.Groups(context.Background(), f.acme.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		if got := countsOf(t, f.max, groups.Groups); fmt.Sprint(got) != fmt.Sprint(counted) {
			t.Errorf("Groups(by %s) = %v, want %v", tt.property, got, counted)
		}
	}
}

// groupCount is a group's value and count, with its subgroups'.
type groupCount struct {
	value string
	count int
	under []groupCount
}

// countsOf is the values and counts of groups, two levels deep. It fails t unless the subgroup of maxID names Max.
func countsOf(t *testing.T, maxID uuid.UUID, groups []issues.Group) []groupCount {
	t.Helper()
	var out []groupCount
	for _, g := range groups {
		c := groupCount{value: g.Value, count: g.Count}
		for _, sub := range g.Groups {
			c.under = append(c.under, groupCount{value: sub.Value, count: sub.Count})
			if sub.Value == maxID.String() && (sub.Principal == nil || sub.Principal.ID != maxID) {
				t.Errorf("Max's group names %+v, want Max", sub.Principal)
			}
		}
		out = append(out, c)
	}
	return out
}

func TestIssueStoreGroups(t *testing.T) {
	t.Parallel()
	f, bug, ui := listedIssues(t)
	ctx := context.Background()
	q := f.where()
	q.GroupBy = []issues.Property{issues.PropertyLabels}
	got, err := f.is.Groups(ctx, f.acme.ID, q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != 3 || len(got.Groups) != 3 {
		t.Fatalf("Groups(by labels) = %+v, want 3 issues in 3 groups", got)
	}
	for n, want := range []issues.Group{{Value: bug.ID.String(), Count: 2}, {Value: ui.ID.String(), Count: 1}, {Value: issues.ValueNone, Count: 1}} {
		if g := got.Groups[n]; g.Value != want.Value || g.Count != want.Count || (g.Value != issues.ValueNone && (g.Label == nil || g.Label.ID.String() != g.Value)) {
			t.Errorf("group %d = %+v, want %s with %d", n, g, want.Value, want.Count)
		}
	}
	q.GroupBy = []issues.Property{issues.PropertyStatus, issues.PropertyAssignee}
	if got, err = f.is.Groups(ctx, f.acme.ID, q); err != nil {
		t.Fatal(err)
	}
	want := []groupCount{{"backlog", 2, []groupCount{{f.max.String(), 1, nil}, {issues.ValueNone, 1, nil}}},
		{"delivered", 1, []groupCount{{issues.ValueNone, 1, nil}}}}
	if shape := countsOf(t, f.max, got.Groups); fmt.Sprint(shape) != fmt.Sprint(want) {
		t.Errorf("Groups(by status, then assignee) = %v, want %v", shape, want)
	}
	q.Filter.Conditions = []issues.Condition{cond(issues.PropertyStatus, issues.OperatorAnyOf, "todo")}
	if got, err = f.is.Groups(ctx, f.acme.ID, q); err != nil || got.Count != 0 || len(got.Groups) != 0 {
		t.Errorf("Groups(of no issue) = %+v, %v; want none", got, err)
	}
}

func TestIssueStoreUpdate(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	issue := f.create(t, f.newIssue("Show pushes"))
	next := issue
	next.Title, next.Status, next.ClosedAt, next.Estimate = "Show every push", issues.StatusDelivered, &now, issues.EstimateXL
	next.Assignee = &issues.Principal{ID: f.max, DisplayName: "Max"}
	changes := []issues.Change{{Field: "title", From: issue.Title, To: next.Title}, {Field: "assignee", To: "Max", ToID: f.max}}
	updated, err := f.is.Update(ctx, f.max, next, issue.Version, changes)
	if err != nil || updated.Version != 2 || updated.Title != "Show every push" {
		t.Fatalf("Update() = %+v, %v", updated, err)
	}
	got, err := f.is.Get(ctx, f.acme.ID, 1)
	if err != nil || got.Title != "Show every push" || got.Status != issues.StatusDelivered || got.ClosedAt == nil || got.Estimate != issues.EstimateXL ||
		got.Assignee == nil || got.Assignee.ID != f.max || got.Version != 2 {
		t.Errorf("Get() after Update() = %+v, %v", got, err)
	}
	if _, err := f.is.Update(ctx, f.max, next, issue.Version, changes); !errors.Is(err, issues.ErrChanged) {
		t.Errorf("Update() from version 1 again = %v, want %v", err, issues.ErrChanged)
	}
	activity, err := f.is.Activity(ctx, issue.ID)
	if err != nil || len(activity) != 2 || activity[0].Kind != "issue.created" || activity[1].Kind != "issue.changed" ||
		activity[1].Actor == nil || activity[1].Actor.ID != f.max || len(activity[1].Changes) != 2 || activity[1].Changes[1].ToID != f.max ||
		activity[1].Changes[0].From != "Show pushes" {
		t.Errorf("Activity() = %+v, %v", activity, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'issues' AND principal_id = $1", f.max); n != 1 {
		t.Errorf("%d audit rows of issues by Max, want 1", n)
	}
	// A closed issue keeps when it closed.
	if _, err := f.pool.Exec(ctx, "UPDATE issues SET closed_at = NULL WHERE id = $1", issue.ID); err == nil {
		t.Error("a Delivered issue without closed_at was kept")
	}
}

func TestIssueStoreDelete(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	issue := f.create(t, f.newIssue("A mistake"))
	if err := f.is.Delete(ctx, f.olivia, issue, 2); !errors.Is(err, issues.ErrChanged) {
		t.Errorf("Delete() at version 2 = %v, want %v", err, issues.ErrChanged)
	}
	if err := f.is.Delete(ctx, f.olivia, issue, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.is.Delete(ctx, f.olivia, issue, 1); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Delete() again = %v, want %v", err, issues.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1", issue.ID); n != 0 {
		t.Errorf("%d events of the deleted issue, want 0", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'issue.deleted' AND subject_id = $1 AND details->>'issue' = $2", f.acme.ID, issue.ID.String()); n != 1 {
		t.Errorf("%d issue.deleted events, want 1", n)
	}
	// A deleted issue's number is never given again.
	if next := f.create(t, f.newIssue("Next")); next.Number != 2 {
		t.Errorf("the next issue's number = %d, want 2", next.Number)
	}
}

func TestIssueStoreAssigneeAndRepository(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	if p, err := f.is.Assignee(ctx, f.acme.ID, f.max); err != nil || p.ID != f.max || p.DisplayName == "" || p.IsAgent ||
		wrongUsername(t, f.pool, f.max, p.Username) {
		t.Errorf("Assignee(Max) = %+v, %v", p, err)
	}
	if _, err := f.is.Assignee(ctx, f.acme.ID, f.nia); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Assignee(Nia), who isn't a member, = %v, want %v", err, issues.ErrNotFound)
	}
	if r, err := f.is.Repository(ctx, f.acme.ID, f.website.ID); err != nil || r.Slug != "website" {
		t.Errorf("Repository(website) = %+v, %v", r, err)
	}
	if _, err := f.is.Repository(ctx, uuid.New(), f.website.ID); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("another organization's Repository() = %v, want %v", err, issues.ErrNotFound)
	}
}

// TestIssueStoreActivityTasks checks that an issue's activity holds the starts of the tasks its assignments gave
// agents, by time among its events, and none of a task that hasn't started or another kind of task.
func TestIssueStoreActivityTasks(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	issue := f.create(t, f.newIssue("Show pushes"))
	builder := v7()
	for _, q := range []string{"INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Builder', $2)",
		"INSERT INTO agents (principal_id, org_id, name) VALUES ($1, $2, 'Builder')"} {
		if _, err := f.pool.Exec(ctx, q, builder, f.acme.ID); err != nil {
			t.Fatal(err)
		}
	}
	branch := v7()
	if _, err := f.pool.Exec(ctx, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at)
		VALUES ($1, $2, $3, 'feature/push-worker', $4, now(), now())`, branch, f.acme.ID, f.website.ID, strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	task := func(number int, kind, state string, started *time.Time, repo, branch *uuid.UUID) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, `INSERT INTO agent_tasks (id, org_id, number, agent_id, kind, title, state, started_at, repo_id, branch_id, issue_id)
			VALUES ($1, $2, $3, $4, $5, 'Show pushes', $6, $7, $8, $9, $10)`, v7(), f.acme.ID, number, builder, kind, state, started, repo, branch, issue.ID); err != nil {
			t.Fatal(err)
		}
	}
	later, earlier := time.Now().Add(time.Hour), time.Now().Add(-time.Hour) // about the issue.created event, which the database stamps
	task(1, "issue", "running", &later, &f.website.ID, &branch)
	task(2, "issue", "queued", nil, nil, nil)
	task(3, "assigned", "running", &later, nil, nil)
	task(4, "issue", "running", &earlier, nil, nil)
	activity, err := f.is.Activity(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range activity {
		word := e.Kind
		if e.Task != nil {
			word += fmt.Sprintf(" #%d %s %v", e.Task.Number, e.Task.Branch, e.Task.RepoID == f.website.ID)
		}
		if e.Actor != nil && e.Actor.IsAgent {
			word += " by " + e.Actor.DisplayName
		}
		got = append(got, word)
	}
	want := []string{"issue.task_started #4  false by Builder", "issue.created", "issue.task_started #1 feature/push-worker true by Builder"}
	if !slices.Equal(got, want) {
		t.Errorf("Activity() = %q, want %q", got, want)
	}
}
