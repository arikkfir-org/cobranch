package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
)

// epicFixture is linkFixture with epic ACME-3, in Backlog, which holds ACME-1 in Backlog and ACME-2 in Todo.
type epicFixture struct {
	*linkFixture
	epic issues.Issue
}

func newEpicFixture(t *testing.T) *epicFixture {
	t.Helper()
	f := &epicFixture{linkFixture: newLinkFixture(t)}
	f.epic = f.createEpic(t, "Accounts")
	f.join(t, f.first, &f.epic)
	f.join(t, f.second, &f.epic)
	return f
}

func (f *linkFixture) createEpic(t *testing.T, title string) issues.Issue {
	t.Helper()
	epic, err := f.is.Create(context.Background(), f.olivia, issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindEpic,
		Title: title, Status: issues.StatusBacklog, CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	return epic
}

// joined is issue as it is now with epic for its epic, nil for none, and its change.
func (f *linkFixture) joined(t *testing.T, issue issues.Issue, epic *issues.Issue) (issues.Issue, issues.Change) {
	t.Helper()
	next, c := f.issue(t, issue.ID), issues.Change{Field: "epic"}
	if next.Epic != nil {
		c.From, c.FromID, next.Epic = next.Epic.Identifier(), next.Epic.ID, nil
	}
	if epic != nil {
		c.To, c.ToID, next.Epic = epic.Identifier(), epic.ID, &issues.RelatedIssue{ID: epic.ID}
	}
	return next, c
}

// join has Olivia move the issue into epic, or out of its epic for nil.
func (f *linkFixture) join(t *testing.T, issue issues.Issue, epic *issues.Issue) {
	t.Helper()
	next, c := f.joined(t, issue, epic)
	if _, err := f.is.Update(context.Background(), f.olivia, next, next.Version, []issues.Change{c}); err != nil {
		t.Fatal(err)
	}
}

// moveTo has Olivia give the issue status by hand, in the transaction of ctx if it carries one.
func (f *linkFixture) moveTo(ctx context.Context, id uuid.UUID, status issues.Status) error {
	next, err := f.is.ByID(ctx, id)
	if err != nil {
		return err
	}
	c := issues.Change{Field: "status", From: string(next.Status), To: string(status)}
	next.Status, next.StatusOrigin, next.ClosedAt = status, issues.StatusOriginHand, nil
	if status.Closed() {
		next.ClosedAt = &now
	}
	_, err = f.is.Update(ctx, f.olivia, next, next.Version, []issues.Change{c})
	return err
}

func (f *linkFixture) moveAll(t *testing.T, status issues.Status, list ...issues.Issue) {
	t.Helper()
	for _, i := range list {
		if err := f.moveTo(context.Background(), i.ID, status); err != nil {
			t.Fatal(err)
		}
	}
}

// epicMoveCase takes the issues of an epic through steps, and says where the epic stands after them: its status, who set
// it, and the issue and the event behind its last move, 0 for a move by hand.
type epicMoveCase struct {
	name   string
	steps  func(t *testing.T, f *epicFixture)
	status issues.Status
	origin issues.StatusOrigin
	number int
	event  issues.CauseEvent
}

var epicMoveCases = []epicMoveCase{
	{"an issue in Todo beside one in Backlog", func(*testing.T, *epicFixture) {}, issues.StatusTodo, issues.StatusOriginIssues, 2, issues.IssueJoined},
	{"an issue started by hand", func(t *testing.T, f *epicFixture) { f.moveAll(t, issues.StatusInProgress, f.first) },
		issues.StatusInProgress, issues.StatusOriginIssues, 1, issues.IssueStatusChanged},
	{"an issue started by its branch", func(t *testing.T, f *epicFixture) { f.branchOf(t, "acme-1-login") },
		issues.StatusInProgress, issues.StatusOriginIssues, 1, issues.IssueStatusChanged},
	{"every issue Delivered", func(t *testing.T, f *epicFixture) { f.moveAll(t, issues.StatusDelivered, f.first, f.second) },
		issues.StatusDelivered, issues.StatusOriginIssues, 2, issues.IssueStatusChanged},
	{"a new issue opens a Delivered epic", func(t *testing.T, f *epicFixture) {
		f.moveAll(t, issues.StatusDelivered, f.first, f.second)
		next := f.first
		next.ID, next.Epic, next.Status, next.ClosedAt = uuid.Must(uuid.NewV7()), &issues.RelatedIssue{ID: f.epic.ID}, issues.StatusBacklog, nil
		if _, err := f.is.Create(context.Background(), f.olivia, next); err != nil {
			t.Fatal(err)
		}
	}, issues.StatusInProgress, issues.StatusOriginIssues, 4, issues.IssueJoined},
	{"an issue leaves", func(t *testing.T, f *epicFixture) { f.join(t, f.second, nil) },
		issues.StatusBacklog, issues.StatusOriginIssues, 2, issues.IssueLeft},
	{"an issue is deleted", func(t *testing.T, f *epicFixture) {
		i := f.issue(t, f.second.ID)
		if err := f.is.Delete(context.Background(), f.olivia, i, i.Version); err != nil {
			t.Fatal(err)
		}
	}, issues.StatusBacklog, issues.StatusOriginIssues, 2, issues.IssueDeleted},
	{"every issue leaves, and the status stays", func(t *testing.T, f *epicFixture) { f.join(t, f.second, nil); f.join(t, f.first, nil) },
		issues.StatusBacklog, issues.StatusOriginIssues, 2, issues.IssueLeft},
	{"a status set by hand holds", func(t *testing.T, f *epicFixture) { f.moveAll(t, issues.StatusInReview, f.epic) },
		issues.StatusInReview, issues.StatusOriginHand, 0, ""},
	{"a status set by hand gives way to the next change", func(t *testing.T, f *epicFixture) {
		f.moveAll(t, issues.StatusInReview, f.epic)
		f.moveAll(t, issues.StatusTodo, f.first)
	}, issues.StatusTodo, issues.StatusOriginIssues, 1, issues.IssueStatusChanged},
	{"Canceled by hand holds for good", func(t *testing.T, f *epicFixture) {
		f.moveAll(t, issues.StatusCanceled, f.epic)
		f.moveAll(t, issues.StatusInProgress, f.first)
	}, issues.StatusCanceled, issues.StatusOriginHand, 0, ""},
	{"Canceled by its issues opens again", func(t *testing.T, f *epicFixture) {
		f.moveAll(t, issues.StatusCanceled, f.first, f.second)
		f.moveAll(t, issues.StatusTodo, f.second)
	}, issues.StatusTodo, issues.StatusOriginIssues, 2, issues.IssueStatusChanged},
	{"a change that is rolled back moves nothing", func(t *testing.T, f *epicFixture) {
		failure := errors.New("no")
		err := f.is.Transact(context.Background(), f.olivia, func(ctx context.Context) error {
			if err := f.moveTo(ctx, f.first.ID, issues.StatusTodo); err != nil {
				return err
			}
			if err := f.is.Transact(ctx, f.olivia, func(ctx context.Context) error {
				return errors.Join(f.moveTo(ctx, f.second.ID, issues.StatusInProgress), failure)
			}); !errors.Is(err, failure) {
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}, issues.StatusTodo, issues.StatusOriginIssues, 2, issues.IssueJoined},
}

// branchOf has Max push a new branch of website named name.
func (f *linkFixture) branchOf(t *testing.T, name string) {
	t.Helper()
	f.push(t, []git.RefUpdate{created(name, shaA)})
}

// TestEpicFollowsItsIssues takes an epic's issues through each change that moves it, and checks where the epic stands,
// and which issue its activity names.
func TestEpicFollowsItsIssues(t *testing.T) {
	t.Parallel()
	for _, tc := range epicMoveCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newEpicFixture(t)
			tc.steps(t, f)
			epic := f.issue(t, f.epic.ID)
			if epic.Status != tc.status || epic.StatusOrigin != tc.origin || (epic.ClosedAt != nil) != tc.status.Closed() {
				t.Errorf("the epic = %s set by %s, closed at %v; want %s set by %s", epic.Status, epic.StatusOrigin, epic.ClosedAt, tc.status, tc.origin)
			}
			events := f.events(t, f.epic.ID)
			last := events[len(events)-1]
			switch {
			case tc.number == 0 && last.Cause != nil:
				t.Errorf("the epic's last change = %+v, want one by hand", last.Cause)
			case tc.number == 0:
			case last.StatusOrigin != issues.StatusOriginIssues || last.Actor == nil || last.Cause == nil || last.Cause.Issue == nil ||
				last.Cause.Issue.Number != tc.number || last.Cause.Event != tc.event:
				t.Errorf("the epic's last change = %+v by %+v because of %+v, want %s of ACME-%d", last, last.Actor, last.Cause, tc.event, tc.number)
			}
		})
	}
}

// TestEpicSeesConcurrentIssues finishes the two issues of an epic in transactions that overlap: whichever commits last
// sees the other's issue, so the epic is Delivered. Two more add an issue each meanwhile, whose keys lock the epic too,
// and don't deadlock.
func TestEpicSeesConcurrentIssues(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	ctx := context.Background()
	other := f.createEpic(t, "Billing")
	overlap := func(changes ...func(ctx context.Context) error) {
		t.Helper()
		var changed, done sync.WaitGroup
		changed.Add(len(changes))
		errs := make([]error, len(changes))
		for n, change := range changes {
			done.Go(func() {
				errs[n] = f.is.Transact(ctx, f.olivia, func(ctx context.Context) error {
					err := change(ctx)
					changed.Done()
					changed.Wait() // each made its change before any commits
					return err
				})
			})
		}
		done.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	deliver := func(id uuid.UUID) func(context.Context) error {
		return func(ctx context.Context) error { return f.moveTo(ctx, id, issues.StatusDelivered) }
	}
	overlap(deliver(f.first.ID), deliver(f.second.ID))
	if epic := f.issue(t, f.epic.ID); epic.Status != issues.StatusDelivered {
		t.Errorf("the epic = %s, want delivered once both its issues are", epic.Status)
	}
	third, fourth := f.createIssue(t, "Third", issues.StatusTodo), f.createIssue(t, "Fourth", issues.StatusTodo)
	into := func(issue issues.Issue, epic issues.Issue) func(context.Context) error {
		next, c := f.joined(t, issue, &epic)
		return func(ctx context.Context) error {
			_, err := f.is.Update(ctx, f.olivia, next, next.Version, []issues.Change{c})
			return err
		}
	}
	overlap(into(third, other), into(fourth, other))
	if epic := f.issue(t, other.ID); epic.Status != issues.StatusTodo || fmt.Sprint(epic.Tallies) != fmt.Sprint([]issues.Tally{{RepositoryID: f.website.ID, Progress: issues.Progress{IssueCount: 2}}}) {
		t.Errorf("the epic of both new issues = %s with %+v, want todo with 2 issues", epic.Status, epic.Tallies)
	}
}

// TestEpicsMoveInOneOrder moves pairs of issues between two epics, in transactions that name the epics in opposite
// orders, and checks that none deadlocks.
func TestEpicsMoveInOneOrder(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	ctx := context.Background()
	epics := []issues.Issue{f.epic, f.createEpic(t, "Billing")}
	const pairCount = 20
	inEpic := make([][]issues.Issue, 2)
	for n := range 2 * pairCount {
		issue := f.createIssue(t, strconv.Itoa(n), issues.StatusTodo)
		f.join(t, issue, &epics[n%2])
		inEpic[n%2] = append(inEpic[n%2], issue)
	}
	var done sync.WaitGroup
	errs := make([]error, pairCount)
	for n := range pairCount {
		done.Go(func() {
			errs[n] = f.is.Transact(ctx, f.olivia, func(ctx context.Context) error {
				first, second := inEpic[n%2][n], inEpic[1-n%2][n]
				return errors.Join(f.moveTo(ctx, first.ID, issues.StatusDelivered), f.moveTo(ctx, second.ID, issues.StatusDelivered))
			})
		})
	}
	done.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if epic := f.issue(t, epics[1].ID); epic.Status != issues.StatusDelivered {
		t.Errorf("Billing = %s, want delivered once each of its issues is", epic.Status)
	}
}

// order is the numbers of the epic's issues in the order people gave them, and place places one.
func (f *epicFixture) order(t *testing.T) []int {
	t.Helper()
	list, _, err := f.is.List(context.Background(), f.acme.ID, issues.Query{EpicID: &f.epic.ID, OrderedByHand: true, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, i := range list {
		out = append(out, i.Number)
	}
	return out
}

func (f *epicFixture) place(id uuid.UUID, last bool) error {
	return f.is.Transact(context.Background(), f.olivia, func(ctx context.Context) error {
		ids, err := f.is.EpicOrder(ctx, f.epic.ID)
		if err != nil {
			return err
		}
		ids = slices.DeleteFunc(ids, func(other uuid.UUID) bool { return other == id })
		return f.is.SaveEpicOrder(ctx, f.olivia, f.acme.ID, f.epic.ID, slices.Insert(ids, map[bool]int{true: len(ids)}[last], id))
	})
}

// TestEpicOrder orders the issues of an epic: by number until someone places one, then as placed, with an issue that
// joins last. A sort and another epic's order leave it alone, and a drag changes neither the issues nor the activity.
func TestEpicOrder(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	ctx := context.Background()
	check := func(when string, want ...int) {
		t.Helper()
		if got := f.order(t); !slices.Equal(got, want) {
			t.Errorf("%s, the epic lists %v, want %v", when, got, want)
		}
	}
	check("before anyone placed an issue", 1, 2)
	version, eventCount := f.issue(t, f.epic.ID).Version, len(f.events(t, f.epic.ID))
	if err := f.place(f.second.ID, false); err != nil {
		t.Fatal(err)
	}
	check("with ACME-2 placed first", 2, 1)
	if epic := f.issue(t, f.epic.ID); epic.Version != version || len(f.events(t, f.epic.ID)) != eventCount {
		t.Errorf("placing an issue changed the epic to version %d with %d events, want version %d with %d", epic.Version, len(f.events(t, f.epic.ID)), version, eventCount)
	}
	third := f.createIssue(t, "Third", issues.StatusTodo)
	f.join(t, third, &f.epic)
	check("with ACME-4 joined", 2, 1, 4)
	f.join(t, f.first, nil)
	check("with ACME-1 gone", 2, 4)
	f.join(t, f.first, &f.epic)
	check("with ACME-1 back, and nobody moved an issue meanwhile", 2, 1, 4)
	if err := f.place(f.second.ID, true); err != nil {
		t.Fatal(err)
	}
	check("with ACME-2 placed last", 1, 4, 2)
	var actor *uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT principal_id FROM audit_log WHERE table_name = 'epic_orders' ORDER BY at DESC LIMIT 1").Scan(&actor); err != nil || actor == nil || *actor != f.olivia {
		t.Errorf("the audit log names %v, %v; want Olivia", actor, err)
	}
	sorted := issues.Query{EpicID: &f.epic.ID, Sort: []issues.SortKey{{Property: issues.PropertyIdentifier}}, Limit: 50}
	if list, _, err := f.is.List(ctx, f.acme.ID, sorted); err != nil || len(list) != 3 || list[0].Number != 1 || list[1].Number != 2 {
		t.Errorf("sorted by number, the epic lists %+v, %v", list, err)
	}
	epic := f.issue(t, f.epic.ID)
	if err := f.is.Delete(ctx, f.olivia, epic, epic.Version); err != nil {
		t.Fatal(err)
	}
	if err := f.place(f.second.ID, true); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("placing an issue of a deleted epic = %v, want ErrNotFound", err)
	}
}

// TestEpicOrderSeesConcurrentPlaces places two issues of an epic last at once: each keeps the other's place.
func TestEpicOrderSeesConcurrentPlaces(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	third := f.createIssue(t, "Third", issues.StatusTodo)
	f.join(t, third, &f.epic)
	var done sync.WaitGroup
	errs := make([]error, 2)
	for n, id := range []uuid.UUID{f.first.ID, f.second.ID} {
		done.Go(func() { errs[n] = f.place(id, true) })
	}
	done.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	if got := f.order(t); !slices.Equal(got, []int{4, 1, 2}) && !slices.Equal(got, []int{4, 2, 1}) {
		t.Errorf("the epic lists %v, want ACME-4 before both", got)
	}
}

// TestDeletingAnEpicKeepsItsIssues deletes an epic: its issues stay, in none, and their activity says so.
func TestDeletingAnEpicKeepsItsIssues(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	epic := f.issue(t, f.epic.ID)
	if err := f.is.Delete(context.Background(), f.olivia, epic, epic.Version); err != nil {
		t.Fatal(err)
	}
	for _, i := range []issues.Issue{f.first, f.second} {
		if got := f.issue(t, i.ID); got.Epic != nil || got.Status != i.Status {
			t.Errorf("ACME-%d = %s in %+v, want %s in no epic", i.Number, got.Status, got.Epic, i.Status)
		}
		events := f.events(t, i.ID)
		last := events[len(events)-1]
		want := issues.Change{Field: "epic", From: "ACME-3", FromID: epic.ID}
		if len(last.Changes) != 1 || last.Changes[0] != want || len(last.IssueRepositoryIDs) != 0 {
			t.Errorf("ACME-%d's last event = %+v, want %+v of an epic that is gone", i.Number, last, want)
		}
	}
}

// TestIssuesJoinOnlyEpics checks that the database refuses, as issues.ErrInvalidEpic, an epic that isn't one of the
// organization's, and an epic inside another.
func TestIssuesJoinOnlyEpics(t *testing.T) {
	t.Parallel()
	f := newEpicFixture(t)
	ctx := context.Background()
	var globex, elsewhere uuid.UUID
	globex, elsewhere = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	exec(ctx, t, f.pool, "INSERT INTO organizations (id, slug, name, membership_role_id) VALUES ($1, 'globex', 'Globex', $2)", globex, auth.RoleMember)
	exec(ctx, t, f.pool, "INSERT INTO issues (id, org_id, repo_id, number, kind, title) VALUES ($1, $2, $3, 1, 'epic', 'Theirs')", elsewhere, globex,
		insertRepository(ctx, t, f.pool, globex))
	for _, tt := range []struct {
		name string
		id   uuid.UUID
	}{{"an issue", f.second.ID}, {"another organization's epic", elsewhere}, {"an epic that is gone", uuid.New()}} {
		next := f.issue(t, f.first.ID)
		next.Epic = &issues.RelatedIssue{ID: tt.id}
		if _, err := f.is.Update(ctx, f.olivia, next, next.Version, nil); !errors.Is(err, issues.ErrInvalidEpic) {
			t.Errorf("moving an issue into %s = %v, want ErrInvalidEpic", tt.name, err)
		}
		next.ID = uuid.Must(uuid.NewV7())
		if _, err := f.is.Create(ctx, f.olivia, next); !errors.Is(err, issues.ErrInvalidEpic) {
			t.Errorf("creating an issue in %s = %v, want ErrInvalidEpic", tt.name, err)
		}
	}
	nested := f.createEpic(t, "Billing")
	nested.Epic = &issues.RelatedIssue{ID: f.epic.ID}
	if _, err := f.is.Update(ctx, f.olivia, nested, nested.Version, nil); err == nil {
		t.Error("an epic joined another; want a violated check")
	}
}

// TestTextLinksSkipEpics checks which issue a branch links when its name or its description names an epic.
func TestTextLinksSkipEpics(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, branch, description string
		first, second             []string
	}{
		{"an epic alone", "acme-3-accounts", "", nil, nil},
		{"the name's first key of an issue", "acme-3-acme-2-sign-up", "", nil, []string{"website/acme-3-acme-2-sign-up fixes by name"}},
		{"a description that names an epic", "sign-up", "Part of ACME-3 and ACME-1.", []string{"website/sign-up part-of by description"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newEpicFixture(t)
			f.branchOf(t, tt.branch)
			if tt.description != "" {
				f.describe(t, tt.branch, tt.description)
			}
			for _, linked := range []struct {
				issue issues.Issue
				want  []string
			}{{f.epic, nil}, {f.first, tt.first}, {f.second, tt.second}} {
				if got := f.linked(t, linked.issue.ID); !slices.Equal(got, linked.want) {
					t.Errorf("ACME-%d's branches = %v, want %v", linked.issue.Number, got, linked.want)
				}
			}
		})
	}
}

// listedEpics is newIssueFixture with epics ACME-1, zebra, about website, and ACME-2, Aardvark, about secret, and the
// issues ACME-3 in ACME-1, ACME-4 in ACME-2 and ACME-5 in none, each about website.
func listedEpics(t *testing.T) *issueFixture {
	t.Helper()
	f := newIssueFixture(t)
	repo := func(id uuid.UUID) *issues.Repository { return &issues.Repository{ID: id} }
	var epics []issues.Issue
	for _, e := range []struct {
		title  string
		repoID uuid.UUID
	}{{"zebra", f.website.ID}, {"Aardvark", f.secret.ID}} {
		epic := f.newIssue(e.title)
		epic.Kind, epic.Repository = issues.KindEpic, repo(e.repoID)
		epics = append(epics, f.create(t, epic))
	}
	for n := range 3 {
		issue := f.newIssue("Issue")
		issue.Repository = repo(f.website.ID)
		if n < len(epics) {
			issue.Epic = &issues.RelatedIssue{ID: epics[n].ID}
		}
		f.create(t, issue)
	}
	return f
}

func TestIssueStoreListsEpics(t *testing.T) {
	t.Parallel()
	f := listedEpics(t)
	epic := func(o issues.Operator, values ...string) issues.Query {
		return f.where(cond(issues.PropertyEpic, o, values...))
	}
	listed := func(q issues.Query) issues.Query { q.EpicsListed = true; return q }
	public := func(q issues.Query) issues.Query { q.RepositoryIDs = []uuid.UUID{f.website.ID}; return q }
	grouped := with(f.where(), func(q *issues.Query) { q.GroupBy = []issues.Property{issues.PropertyEpic} })
	sorted := with(f.where(), func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: issues.PropertyEpic}} })
	runListCases(t, f, []listCase{
		{"issues alone", f.where(), []int{5, 4, 3}, nil},
		{"epics too", listed(f.where()), []int{5, 4, 3, 2, 1}, nil},
		{"epics alone", listed(f.where(cond(issues.PropertyKind, issues.OperatorAnyOf, "epic"))), []int{2, 1}, nil},
		{"the issues of an epic", epic(issues.OperatorAnyOf, "2"), []int{4}, nil},
		{"the issues of no epic", epic(issues.OperatorAnyOf, issues.ValueNone), []int{5}, nil},
		{"the issues not of an epic", epic(issues.OperatorNoneOf, "1"), []int{5, 4}, nil},
		{"the issues of any epic", epic(issues.OperatorIsSet), []int{4, 3}, nil},
		{"the issues of an epic the viewer doesn't read", public(epic(issues.OperatorAnyOf, "2")), []int{}, nil},
		{"the issues of no epic the viewer reads", public(epic(issues.OperatorIsNotSet)), []int{5, 4}, nil},
		{"by epic", grouped, []int{4, 3, 5}, [][]string{{"2"}, {"1"}, {issues.ValueNone}}},
		{"by epic the viewer reads", public(grouped), []int{3, 5, 4}, [][]string{{"1"}, {issues.ValueNone}, {issues.ValueNone}}},
		{"one epic's group", with(grouped, func(q *issues.Query) { q.Group = []string{"1"} }), []int{3}, [][]string{{"1"}}},
		{"sorted by epic", sorted, []int{4, 3, 5}, nil},
		{"sorted by epic, from the last", with(sorted, func(q *issues.Query) { q.Sort = []issues.SortKey{{Property: issues.PropertyEpic, Descending: true}} }), []int{3, 4, 5}, nil},
	})
	groups, err := f.is.Groups(context.Background(), f.acme.ID, grouped)
	if err != nil || len(groups.Groups) != 3 || groups.Groups[0].Epic == nil || groups.Groups[0].Epic.Identifier() != "ACME-2" ||
		groups.Groups[0].Epic.Title != "Aardvark" || groups.Groups[2].Epic != nil {
		t.Errorf("Groups(by epic) = %+v, %v; want ACME-2 first, and none last", groups.Groups, err)
	}
	got, err := f.is.Get(context.Background(), f.acme.ID, 1)
	if want := []issues.Tally{{RepositoryID: f.website.ID, Progress: issues.Progress{IssueCount: 1}}}; err != nil || !slices.Equal(got.Tallies, want) {
		t.Errorf("ACME-1's tallies = %+v, %v; want %+v", got.Tallies, err, want)
	}
}

// TestVisitorsReadNoPrivateEpic reads, as a visitor, a public issue that is in a private epic: the row-level policy keeps
// the epic from every read of the issue.
func TestVisitorsReadNoPrivateEpic(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	is, ctx := NewIssueStore(f.pool), context.Background()
	var actor uuid.UUID
	if err := f.pool.QueryRow(ctx, "SELECT id FROM principals WHERE kind = 'user' LIMIT 1").Scan(&actor); err != nil {
		t.Fatal(err)
	}
	create := func(kind issues.Kind, repoID uuid.UUID, epic *issues.RelatedIssue) issues.Issue {
		t.Helper()
		issue, err := is.Create(ctx, actor, issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.globex, Kind: kind, Title: "Launch", Status: issues.StatusTodo,
			Repository: &issues.Repository{ID: repoID}, Epic: epic, CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		return issue
	}
	private, public := create(issues.KindEpic, f.vault, nil), create(issues.KindEpic, f.ledger, nil)
	for _, tt := range []struct {
		name      string
		epic      issues.Issue
		wantShown bool
	}{{"a private epic", private, false}, {"a public epic", public, true}} {
		issue := create(issues.KindIssue, f.ledger, &issues.RelatedIssue{ID: tt.epic.ID})
		got, err := is.Get(auth.AsVisitor(ctx), f.globex, issue.Number)
		if err != nil || (got.Epic != nil) != tt.wantShown {
			t.Errorf("a visitor reads an issue in %s = in %+v, %v; want the epic shown = %t", tt.name, got.Epic, err, tt.wantShown)
		}
		q := issues.Query{Filter: issues.Filter{Match: issues.MatchAll, Conditions: []issues.Condition{cond(issues.PropertyEpic, issues.OperatorAnyOf,
			strconv.Itoa(tt.epic.Number))}}, RepositoryIDs: []uuid.UUID{f.ledger}, ReadableIDs: []uuid.UUID{f.ledger}, Limit: 10}
		list, _, err := is.List(auth.AsVisitor(ctx), f.globex, q)
		if err != nil || (len(list) == 1) != tt.wantShown {
			t.Errorf("a visitor lists the issues of %s = %d issues, %v; want some = %t", tt.name, len(list), err, tt.wantShown)
		}
		if err := is.SaveEpicOrder(ctx, actor, f.globex, tt.epic.ID, []uuid.UUID{issue.ID}); err != nil {
			t.Fatal(err)
		}
		q = issues.Query{EpicID: &tt.epic.ID, OrderedByHand: true, RepositoryIDs: []uuid.UUID{f.ledger}, ReadableIDs: []uuid.UUID{f.ledger}, Limit: 10}
		if _, _, err := is.List(auth.AsVisitor(ctx), f.globex, q); err != nil {
			t.Errorf("a visitor lists the issues of %s in their order: %v", tt.name, err)
		}
	}
}

// TestWebhooksNameEpics checks what an issue's webhook event says of its epic: nothing when the issue's repository isn't
// the epic's, since whoever reads the event may not read the epic.
func TestWebhooksNameEpics(t *testing.T) {
	t.Parallel()
	f := listedEpics(t)
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE issues SET repo_id = $1 WHERE number = 5", f.secret.ID)
	exec(ctx, t, f.pool, "UPDATE issues SET epic_id = (SELECT id FROM issues WHERE number = 2) WHERE number = 5")
	for number, want := range map[int]struct{ kind, epic string }{1: {"epic", ""}, 3: {"issue", "ACME-1"}, 4: {"issue", ""}, 5: {"issue", "ACME-2"}} {
		var raw []byte
		if err := f.pool.QueryRow(ctx, "SELECT webhook_issue(id) FROM issues WHERE number = $1", number).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Kind string `json:"kind"`
			Epic struct {
				Identifier string `json:"identifier"`
			} `json:"epic"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.Kind != want.kind || got.Epic.Identifier != want.epic {
			t.Errorf("ACME-%d's event = %s, %v; want kind %s in epic %q", number, raw, err, want.kind, want.epic)
		}
	}
}
