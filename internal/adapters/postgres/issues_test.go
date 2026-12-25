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
	return issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Title: title, Status: issues.StatusBacklog,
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
	page, more, err := f.is.List(ctx, f.acme.ID, issues.Query{Statuses: issues.Statuses, Limit: 10})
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

func TestIssueStoreList(t *testing.T) {
	t.Parallel()
	f := newIssueFixture(t)
	ctx := context.Background()
	login := f.newIssue("Fix the 100% login")
	login.Assignee = &issues.Principal{ID: f.max}
	f.create(t, login)
	docs := f.newIssue("Write docs")
	docs.Repository, docs.Description = &issues.Repository{ID: f.website.ID}, "About the login page"
	f.create(t, docs)
	done := f.newIssue("Done already")
	done.Status, done.ClosedAt = issues.StatusDelivered, &now
	f.create(t, done)

	nobody, maxID, website := uuid.Nil, f.max, f.website.ID
	for _, tc := range []struct {
		name string
		q    issues.Query
		want []int
		// counts are Counts' open and closed: the issues q matches in any status and on any page.
		counts [2]int
	}{
		{"open", issues.Query{Statuses: issues.OpenStatuses}, []int{2, 1}, [2]int{2, 1}},
		{"closed", issues.Query{Statuses: []issues.Status{issues.StatusDelivered, issues.StatusCanceled}}, []int{3}, [2]int{2, 1}},
		{"Max's", issues.Query{Statuses: issues.Statuses, AssigneeID: &maxID}, []int{1}, [2]int{1, 0}},
		{"nobody's", issues.Query{Statuses: issues.Statuses, AssigneeID: &nobody}, []int{3, 2}, [2]int{1, 1}},
		{"website's", issues.Query{Statuses: issues.Statuses, RepositoryID: &website}, []int{2}, [2]int{1, 0}},
		{"no repository's", issues.Query{Statuses: issues.Statuses, RepositoryID: &nobody}, []int{3, 1}, [2]int{1, 1}},
		{"of the repositories read", issues.Query{Statuses: issues.Statuses, RepositoryIDs: []uuid.UUID{website}}, []int{2}, [2]int{1, 0}},
		{"of no repositories read", issues.Query{Statuses: issues.Statuses, RepositoryIDs: []uuid.UUID{}}, nil, [2]int{0, 0}},
		{"no repository's of those read", issues.Query{Statuses: issues.Statuses, RepositoryID: &nobody, RepositoryIDs: []uuid.UUID{website}}, nil,
			[2]int{0, 0}},
		{"text in title or description", issues.Query{Statuses: issues.Statuses, Text: "LOGIN"}, []int{2, 1}, [2]int{2, 0}},
		{"a literal percent", issues.Query{Statuses: issues.Statuses, Text: "100%"}, []int{1}, [2]int{1, 0}},
		{"a wildcard that isn't", issues.Query{Statuses: issues.Statuses, Text: "_"}, nil, [2]int{0, 0}},
		{"by number", issues.Query{Statuses: issues.Statuses, Text: "ACME-3", Number: 3}, []int{3}, [2]int{0, 1}},
		{"below 3", issues.Query{Statuses: issues.Statuses, Below: 3}, []int{2, 1}, [2]int{2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.q.Limit = 10
			got, _, err := f.is.List(ctx, f.acme.ID, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			var numbers []int
			for _, i := range got {
				numbers = append(numbers, i.Number)
			}
			if !slices.Equal(numbers, tc.want) {
				t.Errorf("numbers = %v, want %v", numbers, tc.want)
			}
			open, closed, err := f.is.Counts(ctx, f.acme.ID, tc.q)
			if err != nil || [2]int{open, closed} != tc.counts {
				t.Errorf("Counts() = %d open, %d closed, %v; want %v", open, closed, err, tc.counts)
			}
		})
	}
	page, more, err := f.is.List(ctx, f.acme.ID, issues.Query{Statuses: issues.Statuses, Limit: 2})
	if err != nil || !more || len(page) != 2 {
		t.Errorf("List(limit 2) = %d, %v, %v; want 2 and more", len(page), more, err)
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
