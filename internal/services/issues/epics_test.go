package issues_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

func TestEpicStatus(t *testing.T) {
	t.Parallel()
	const byHand, byIssues = issues.StatusOriginHand, issues.StatusOriginIssues
	of := func(s ...issues.Status) []issues.Status { return s }
	for _, tc := range []struct {
		name          string
		status        issues.Status
		origin        issues.StatusOrigin
		issueStatuses []issues.Status
		want          issues.Status
	}{
		{"without issues, it stays", issues.StatusInReview, byHand, nil, issues.StatusInReview},
		{"Duplicate stays", issues.StatusDuplicate, byHand, of(issues.StatusDelivered), issues.StatusDuplicate},
		{"Canceled by hand stays", issues.StatusCanceled, byHand, of(issues.StatusInProgress), issues.StatusCanceled},
		{"Canceled by its issues doesn't", issues.StatusCanceled, byIssues, of(issues.StatusInProgress, issues.StatusCanceled), issues.StatusInProgress},
		{"any other status by hand doesn't", issues.StatusDelivered, byHand, of(issues.StatusTodo), issues.StatusTodo},
		{"every issue Canceled or Duplicate", issues.StatusTodo, byIssues, of(issues.StatusCanceled, issues.StatusDuplicate), issues.StatusCanceled},
		{"every issue Delivered", issues.StatusTodo, byIssues, of(issues.StatusDelivered, issues.StatusDelivered), issues.StatusDelivered},
		{"every issue Delivered but the Canceled", issues.StatusTodo, byIssues, of(issues.StatusDelivered, issues.StatusCanceled), issues.StatusDelivered},
		{"every issue Merged or Delivered", issues.StatusTodo, byIssues, of(issues.StatusDelivered, issues.StatusMerged), issues.StatusMerged},
		{"every issue in Backlog", issues.StatusTodo, byIssues, of(issues.StatusBacklog, issues.StatusBacklog), issues.StatusBacklog},
		{"an issue in Todo beside one in Backlog", issues.StatusBacklog, byIssues, of(issues.StatusBacklog, issues.StatusTodo), issues.StatusTodo},
		{"an issue Delivered beside one in Backlog", issues.StatusBacklog, byIssues, of(issues.StatusBacklog, issues.StatusDelivered), issues.StatusInProgress},
		{"an issue Merged beside one in Todo", issues.StatusBacklog, byIssues, of(issues.StatusTodo, issues.StatusMerged), issues.StatusInProgress},
		{"an issue Blocked", issues.StatusBacklog, byIssues, of(issues.StatusBlocked), issues.StatusInProgress},
		{"an issue In Review", issues.StatusBacklog, byIssues, of(issues.StatusInReview, issues.StatusInReview), issues.StatusInProgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := issues.EpicStatus(tc.status, tc.origin, tc.issueStatuses); got != tc.want {
				t.Errorf("EpicStatus(%s, %s, %v) = %s, want %s", tc.status, tc.origin, tc.issueStatuses, got, tc.want)
			}
		})
	}
}

// epicsFixture is publicFixture with five more of Acme's, by Olivia: the epics ACME-4, about website, and ACME-5, about
// secret, and the issues ACME-6 in ACME-4 about website, Delivered, ACME-7 in ACME-4 about secret, in Todo, and ACME-8 in
// ACME-5 about website. Rae reads website's issues alone, and so does Wren, who writes every issue.
func epicsFixture(t *testing.T) (f *fixture, rae, wren issues.Viewer) {
	t.Helper()
	f, rae = publicFixture(t)
	for _, in := range []issues.Input{
		{Kind: issues.KindEpic, Title: "Accounts", RepositoryID: f.website.ID},
		{Kind: issues.KindEpic, Title: "Secrets", RepositoryID: f.secret.ID},
		{Title: "Log in", EpicNumber: 4, RepositoryID: f.website.ID, Status: issues.StatusDelivered},
		{Title: "Rotate", EpicNumber: 4, RepositoryID: f.secret.ID, Status: issues.StatusTodo},
		{Title: "Hide", EpicNumber: 5, RepositoryID: f.website.ID},
	} {
		f.create(t, f.olivia, in)
	}
	return f, rae, f.writer()
}

func (f *fixture) get(t *testing.T, v issues.Viewer, number int) issues.Issue {
	t.Helper()
	issue, err := f.service.Get(context.Background(), v, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

func TestCreateInAnEpic(t *testing.T) {
	t.Parallel()
	f, _, wren := epicsFixture(t)
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		in     issues.Input
		want   error
	}{
		{"an issue in an epic", f.max, issues.Input{EpicNumber: 4}, nil},
		{"an epic", f.max, issues.Input{Kind: issues.KindEpic}, nil},
		{"an epic in an epic", f.max, issues.Input{Kind: issues.KindEpic, EpicNumber: 4}, invalid("epic.nested")},
		{"an issue in an issue", f.max, issues.Input{EpicNumber: 6}, invalid("epic.invalid")},
		{"an issue in an epic that isn't there", f.max, issues.Input{EpicNumber: 99}, invalid("epic.invalid")},
		{"an issue in an epic the viewer doesn't read", wren, issues.Input{EpicNumber: 5}, invalid("epic.invalid")},
		{"a kind that isn't", f.max, issues.Input{Kind: "milestone"}, invalid("kind.invalid")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Title, tc.in.RepositoryID = "New", f.website.ID
			got, err := f.service.Create(context.Background(), tc.viewer, f.acme.ID, tc.in)
			if failed(t, "Create()", err, tc.want) {
				return
			}
			switch {
			case tc.in.Kind == issues.KindEpic && (got.Kind != issues.KindEpic || got.Epic != nil):
				t.Errorf("Create() = %+v, want an epic", got)
			case tc.in.EpicNumber != 0 && (got.Kind != issues.KindIssue || got.Epic == nil || got.Epic.Identifier() != "ACME-4" || got.Epic.Status != issues.StatusInProgress):
				t.Errorf("Create() = %+v in %+v, want an issue in ACME-4, in progress", got, got.Epic)
			}
		})
	}
}

func TestMoveBetweenEpics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		viewer      func(f *fixture, wren issues.Viewer) issues.Viewer
		number      int
		epicNumber  int
		want        error
		wantChanges []issues.Change
	}{
		{"into another", nil, 6, 5, nil, []issues.Change{{Field: "epic", From: "ACME-4", To: "ACME-5"}}},
		{"into its own", nil, 6, 4, nil, nil},
		{"out of its epic", nil, 6, 0, nil, []issues.Change{{Field: "epic", From: "ACME-4"}}},
		{"into its first", nil, 3, 4, nil, []issues.Change{{Field: "epic", To: "ACME-4"}}},
		{"an epic into an epic", nil, 5, 4, &orgs.ValidationError{Code: "epic.nested"}, nil},
		{"into an issue", nil, 6, 3, &orgs.ValidationError{Code: "epic.invalid"}, nil},
		{"an issue that the viewer doesn't read", func(_ *fixture, wren issues.Viewer) issues.Viewer { return wren }, 7, 4, issues.ErrNotFound, nil},
		{"out of its epic, by someone who doesn't read it", func(_ *fixture, wren issues.Viewer) issues.Viewer { return wren }, 8, 0, nil,
			[]issues.Change{{Field: "epic", From: "ACME-5"}}},
		{"by a guest", func(f *fixture, _ issues.Viewer) issues.Viewer { return f.gwen }, 6, 5, auth.ErrForbidden, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, _, wren := epicsFixture(t)
			v := f.tom
			if tc.viewer != nil {
				v = tc.viewer(f, wren)
			}
			before := f.activity(t, tc.number)
			_, err := f.service.Update(context.Background(), v, f.acme.ID, tc.number, issues.Patch{EpicNumber: &tc.epicNumber})
			if failed(t, "Update()", err, tc.want) {
				return
			}
			var changes []issues.Change
			for _, e := range f.activity(t, tc.number)[len(before):] {
				for _, c := range e.Changes {
					changes = append(changes, issues.Change{Field: c.Field, From: c.From, To: c.To})
				}
			}
			if !slices.Equal(changes, tc.wantChanges) {
				t.Errorf("the changes = %+v, want %+v", changes, tc.wantChanges)
			}
		})
	}
}

// activity is what happened to the issue, as Olivia reads it.
func (f *fixture) activity(t *testing.T, number int) []issues.Event {
	t.Helper()
	events, err := f.service.Activity(context.Background(), f.olivia, f.acme.ID, number)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// TestEpicsShowWhatTheViewerReads reads the epics and their issues as Olivia, who reads every issue, and as Rae, who reads
// website's alone: an epic's status counts all of its issues, and its progress only those the viewer reads.
func TestEpicsShowWhatTheViewerReads(t *testing.T) {
	t.Parallel()
	f, rae, _ := epicsFixture(t)
	for _, tc := range []struct {
		name     string
		viewer   issues.Viewer
		number   int
		epic     string
		progress issues.Progress
	}{
		{"an epic", f.olivia, 4, "", issues.Progress{IssueCount: 2, DeliveredCount: 1}},
		{"an epic, some of its issues unread", rae, 4, "", issues.Progress{IssueCount: 1, DeliveredCount: 1}},
		{"an issue in an epic", rae, 6, "ACME-4", issues.Progress{}},
		{"an issue in an epic unread", rae, 8, "", issues.Progress{}},
		{"the same issue, read by who reads the epic", f.olivia, 8, "ACME-5", issues.Progress{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := f.get(t, tc.viewer, tc.number)
			var epic string
			var progress issues.Progress
			if got.Epic != nil {
				epic = got.Epic.Identifier()
			}
			if got.Progress != nil {
				progress = *got.Progress
			}
			if epic != tc.epic || progress != tc.progress {
				t.Errorf("Get(%d) = in epic %q with progress %+v, want %q and %+v", tc.number, epic, progress, tc.epic, tc.progress)
			}
			if tc.number == 4 && got.Status != issues.StatusInProgress {
				t.Errorf("the epic = %s, want in progress, whoever reads it", got.Status)
			}
		})
	}
}

// TestEpicActivityHidesIssues reads activity that names issues which Rae doesn't read.
func TestEpicActivityHidesIssues(t *testing.T) {
	t.Parallel()
	f, rae, _ := epicsFixture(t)
	ctx := context.Background()
	if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, 8, issues.Patch{EpicNumber: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, 1, issues.Patch{EpicNumber: ptr(5), Title: ptr("Ours")}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Delete(ctx, f.olivia, f.acme.ID, 7, 0); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		number int
		want   []string
	}{
		{"an epic's moves", f.olivia, 4, []string{"status joined ACME-6", "status joined ACME-7", "status deleted ACME-7"}},
		{"an epic's moves, some of its issues unread", rae, 4, []string{"status joined ACME-6", "status joined", "status deleted"}},
		{"an issue that left an epic", f.olivia, 8, []string{"epic"}},
		{"an issue that left an epic unread", rae, 8, nil},
		{"an issue that joined an epic unread, with another change", rae, 1, []string{"status linked", "title"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := f.service.Activity(ctx, tc.viewer, f.acme.ID, tc.number)
			if err != nil {
				t.Fatal(err)
			}
			if got := changesOf(events); !slices.Equal(got, tc.want) {
				t.Errorf("Activity(%d) = %q, want %q", tc.number, got, tc.want)
			}
		})
	}
}

// changesOf writes each issue.changed of events in a line: its fields, and the event and the issue behind it.
func changesOf(events []issues.Event) []string {
	var out []string
	for _, e := range events {
		if e.Kind != "issue.changed" {
			continue
		}
		var words []string
		for _, c := range e.Changes {
			words = append(words, c.Field)
		}
		if e.Cause != nil {
			words = append(words, string(e.Cause.Event))
			if e.Cause.Issue != nil {
				words = append(words, e.Cause.Issue.Identifier())
			}
		}
		out = append(out, strings.Join(words, " "))
	}
	return out
}

func TestListEpics(t *testing.T) {
	t.Parallel()
	f, rae, _ := epicsFixture(t)
	epic := func(o issues.Operator, values ...string) issues.ListRequest {
		return withFilter(condition(issues.PropertyEpic, o, values...))
	}
	refused := &orgs.ValidationError{}
	for _, tc := range []struct {
		name   string
		viewer issues.Viewer
		req    issues.ListRequest
		want   []int
		err    error
	}{
		{"no epic unasked", f.tom, issues.ListRequest{}, []int{8, 7, 6, 3, 2, 1}, nil},
		{"nor by a status they share", f.tom, withFilter(condition(issues.PropertyStatus, issues.OperatorIs, "in_progress")), []int{2, 1}, nil},
		{"the epics", f.tom, withFilter(condition(issues.PropertyKind, issues.OperatorIs, "epic")), []int{5, 4}, nil},
		{"the built-in view of the epics", f.tom, issues.ListRequest{View: "epics"}, []int{5, 4}, nil},
		{"the epics that the viewer reads", rae, withFilter(condition(issues.PropertyKind, issues.OperatorIs, "epic")), []int{4}, nil},
		{"both kinds", f.tom, withFilter(condition(issues.PropertyKind, issues.OperatorAnyOf, "epic", "issue")), []int{8, 7, 6, 5, 4, 3, 2, 1}, nil},
		{"an epic by its identifier", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIs, "ACME-4")), []int{4}, nil},
		{"the issues of an epic", f.tom, epic(issues.OperatorIs, "ACME-4"), []int{7, 6}, nil},
		{"the issues of two epics", f.tom, epic(issues.OperatorAnyOf, "acme-4", "5"), []int{8, 7, 6}, nil},
		{"the issues of no epic", f.tom, epic(issues.OperatorIsNotSet), []int{3, 2, 1}, nil},
		{"or of none that the viewer reads", rae, epic(issues.OperatorIs, issues.ValueNone), []int{8, 1}, nil},
		{"the issues of an epic unread", rae, epic(issues.OperatorIs, "ACME-5"), []int{}, nil},
		{"by an epic that isn't an identifier", f.tom, epic(issues.OperatorIs, "Accounts"), nil, refused},
		{"by a kind that isn't", f.tom, withFilter(condition(issues.PropertyKind, issues.OperatorIs, "milestone")), nil, refused},
		{"no identifier is none", f.tom, withFilter(condition(issues.PropertyIdentifier, issues.OperatorIs, issues.ValueNone)), nil, refused},
		{"by progress", f.tom, withFilter(condition(issues.PropertyProgress, issues.OperatorIsSet)), nil, refused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := f.service.List(context.Background(), tc.viewer, f.acme.ID, tc.req)
			if failed(t, "List", err, tc.err) {
				return
			}
			if got := numbersOf(page.Issues); !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
		})
	}
	groups, err := f.service.Groups(context.Background(), rae, f.acme.ID, issues.ListRequest{GroupBy: &[]issues.Property{issues.PropertyEpic}})
	if err != nil || len(groups.Groups) != 2 || groups.Groups[0].Epic == nil || groups.Groups[0].Epic.Identifier() != "ACME-4" || groups.Groups[1].Count != 2 {
		t.Errorf("Rae's Groups(by epic) = %+v, %v; want ACME-4's, and two issues in none", groups, err)
	}
}

func TestEpicsHaveNoBranches(t *testing.T) {
	t.Parallel()
	f, _, _ := epicsFixture(t)
	_, err := f.service.Link(context.Background(), f.olivia, f.acme.ID, f.website.ID, "fix", 4, "")
	failed(t, "Link()", err, &orgs.ValidationError{Code: "issue.epic"})
	for _, tc := range []struct {
		name, description string
		want              []int
	}{
		{"acme-4-accounts", "", nil},
		{"acme-4-acme-6-log-in", "", []int{6}},
		{"log-in", "Part of ACME-4. Fixes ACME-6.", []int{6}},
	} {
		var got []int
		for _, l := range issues.TextLinks(tc.name, tc.description, "ACME", 4, 5) {
			got = append(got, l.Number)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("TextLinks(%q, %q) = %v, want %v", tc.name, tc.description, got, tc.want)
		}
	}
}

// TestAgentGetsNoTaskOfAnEpic assigns an epic to an agent, which nothing works on yet.
func TestAgentGetsNoTaskOfAnEpic(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	epic := f.create(t, f.olivia, issues.Input{Kind: issues.KindEpic, Title: "Accounts", RepositoryID: f.website.ID, AssigneeID: f.builder.ID})
	if epic.Assignee == nil || epic.Assignee.ID != f.builder.ID || epic.Task != nil || len(f.tasks.KeptTasks()) != 0 {
		t.Errorf("the epic = assigned to %+v with task %+v, want Builder with none", epic.Assignee, epic.Task)
	}
	if _, err := f.service.Update(context.Background(), f.olivia, f.acme.ID, epic.Number, issues.Patch{AssigneeID: &uuid.Nil}); err != nil {
		t.Errorf("unassigning the epic = %v", err)
	}
}

func TestViewsShowEpics(t *testing.T) {
	t.Parallel()
	d, err := issues.ValidateDefinition(issues.Definition{GroupBy: []issues.Property{issues.PropertyEpic}, Sort: []issues.SortKey{{Property: issues.PropertyEpic}},
		Properties: []issues.Property{issues.PropertyEpic, issues.PropertyProgress}})
	if err != nil || len(d.Properties) != 2 {
		t.Errorf("ValidateDefinition(by epic) = %+v, %v", d, err)
	}
	for _, p := range []issues.Property{issues.PropertyProgress, issues.PropertyKind} {
		if err := issues.ValidateGrouping([]issues.Property{p}); err == nil {
			t.Errorf("a list groups by %s; want it refused", p)
		}
		if err := issues.ValidateSort([]issues.SortKey{{Property: p}}); err == nil {
			t.Errorf("a list sorts by %s; want it refused", p)
		}
	}
}
