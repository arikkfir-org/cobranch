package issues_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// imported is Max's issue 42 of website, of a month ago, open, with Gwen's comment on it and Olivia's reply.
func imported(f *fixture) issues.ImportedIssue {
	created := now.AddDate(0, -1, 0)
	return issues.ImportedIssue{Input: issues.Input{Title: "Show pushes", Status: issues.StatusTodo, RepositoryID: f.website.ID}, Number: 42, CreatorID: f.max.ID, CreatedAt: created,
		Comments: []issues.ImportedComment{{
			ImportedMessage: issues.ImportedMessage{AuthorID: f.gwen.ID, CreatedAt: created.Add(time.Hour), Body: "Seen in Safari"},
			Replies:         []issues.ImportedMessage{{AuthorID: f.olivia.ID, CreatedAt: created.Add(2 * time.Hour), Body: "And in Firefox"}},
		}}}
}

func TestImport(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	in := imported(f)
	got, err := f.service.Import(ctx, f.olivia, f.acme.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Identifier() != "ACME-42" || got.CreatedBy == nil || got.CreatedBy.ID != f.max.ID || !got.CreatedAt.Equal(in.CreatedAt) ||
		!got.UpdatedAt.Equal(in.CreatedAt) || got.ClosedAt != nil || got.Status != issues.StatusTodo {
		t.Errorf("Import() = %+v; want ACME-42 as Max made it", got)
	}
	events := activity(t, f, 42)
	if len(events) != 1 || events[0].Kind != "issue.imported" || events[0].Actor == nil || events[0].Actor.ID != f.olivia.ID {
		t.Errorf("activity = %+v; want issue.imported by Olivia alone", events)
	}
	comments := f.store.Comments[got.ID]
	if len(comments) != 1 || comments[0].AuthorID != f.gwen.ID || len(comments[0].Replies) != 1 || comments[0].Replies[0].AuthorID != f.olivia.ID {
		t.Fatalf("comments = %+v; want Gwen's with Olivia's reply", comments)
	}
	for _, id := range []uuid.UUID{comments[0].ThreadID, comments[0].ID} {
		if seconds, _ := id.Time().UnixTime(); id.Version() != 7 || seconds != comments[0].CreatedAt.Unix() {
			t.Errorf("ID %s is of second %d; want a UUIDv7 of the comment's, %d", id, seconds, comments[0].CreatedAt.Unix())
		}
	}
	if next := f.create(t, f.max, issues.Input{Title: "Next"}); next.Number != 43 {
		t.Errorf("the next issue's number = %d, want 43", next.Number)
	}
	if _, err := f.service.Import(ctx, f.olivia, f.acme.ID, in); !errors.Is(err, issues.ErrNumberTaken) {
		t.Errorf("Import() again = %v, want %v", err, issues.ErrNumberTaken)
	}
}

// An epic is imported like any issue, and keeps its status and its dates as the issues in it are imported.
func TestImportEpic(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	epic, issue := imported(f), imported(f)
	epic.Kind, issue.Number, issue.EpicNumber, issue.Status = issues.KindEpic, 43, 42, issues.StatusInProgress
	if got, err := f.service.Import(ctx, f.olivia, f.acme.ID, epic); err != nil || got.Kind != issues.KindEpic || got.Status != issues.StatusTodo {
		t.Fatalf("Import(the epic) = %+v, %v; want an epic in Todo", got, err)
	}
	got, err := f.service.Import(ctx, f.olivia, f.acme.ID, issue)
	if err != nil || got.Epic == nil || got.Epic.Number != 42 || got.Epic.Status != issues.StatusTodo {
		t.Fatalf("Import(its issue) = %+v, %v; want it in ACME-42, in Todo still", got, err)
	}
	if got := f.get(t, f.olivia, 42); !got.UpdatedAt.Equal(epic.CreatedAt) || got.Progress == nil || got.Progress.IssueCount != 1 {
		t.Errorf("the epic = %+v; want one issue in it, and its own dates", got)
	}
	issue.Number, issue.EpicNumber = 44, 43
	if _, err := f.service.Import(ctx, f.olivia, f.acme.ID, issue); !errors.Is(err, issues.ErrInvalidEpic) {
		t.Errorf("Import(an issue in no epic) = %v, want %v", err, issues.ErrInvalidEpic)
	}
}

// Comments and replies of one time keep the order they came in.
func TestImportOrder(t *testing.T) {
	f := newFixture(t)
	in := imported(f)
	in.Comments[0].Replies[0].CreatedAt = in.Comments[0].CreatedAt
	in.Comments[0].Replies = slices.Repeat(in.Comments[0].Replies, 300)
	in.Comments = slices.Repeat(in.Comments, 3)
	got, err := f.service.Import(context.Background(), f.olivia, f.acme.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	var threads []string
	for _, c := range f.store.Comments[got.ID] {
		threads = append(threads, c.ThreadID.String())
		messages := []string{c.ID.String()}
		for _, r := range c.Replies {
			messages = append(messages, r.ID.String())
		}
		if !slices.IsSorted(messages) {
			t.Error("the IDs of a comment and its replies don't keep their order")
		}
	}
	if !slices.IsSorted(threads) {
		t.Errorf("the threads' IDs = %v; want them in order", threads)
	}
}

func TestImportDates(t *testing.T) {
	created := now.AddDate(0, -1, 0)
	closed, updated := created.AddDate(0, 0, 1), created.AddDate(0, 0, 2)
	for _, tc := range []struct {
		name        string
		status      issues.Status
		closed      *time.Time
		updated     time.Time
		wantUpdated time.Time
	}{
		{"open, never changed", issues.StatusTodo, nil, time.Time{}, created},
		{"open, changed since", issues.StatusTodo, nil, updated, updated},
		{"closed", issues.StatusDelivered, &closed, time.Time{}, closed},
		{"closed, changed since", issues.StatusCanceled, &closed, updated, updated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			in := imported(f)
			in.Status, in.ClosedAt, in.UpdatedAt = tc.status, tc.closed, tc.updated
			got, err := f.service.Import(context.Background(), f.olivia, f.acme.ID, in)
			if err != nil {
				t.Fatal(err)
			}
			if !got.UpdatedAt.Equal(tc.wantUpdated) || (got.ClosedAt == nil) != (tc.closed == nil) || (tc.closed != nil && !got.ClosedAt.Equal(*tc.closed)) {
				t.Errorf("Import() = updated %s, closed %v; want %s, %v", got.UpdatedAt, got.ClosedAt, tc.wantUpdated, tc.closed)
			}
		})
	}
}

func TestImportRefusals(t *testing.T) {
	owner := func(f *fixture) issues.Viewer { return f.olivia }
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		change func(f *fixture, in *issues.ImportedIssue)
		want   error
	}{
		{"a member", func(f *fixture) issues.Viewer { return f.max }, func(*fixture, *issues.ImportedIssue) {}, auth.ErrForbidden},
		{"no member", func(f *fixture) issues.Viewer { return f.nia }, func(*fixture, *issues.ImportedIssue) {}, orgs.ErrNotFound},
		{"no title", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Title = "" }, invalid("title.invalid")},
		{"no repository", owner, func(_ *fixture, in *issues.ImportedIssue) { in.RepositoryID = uuid.Nil }, invalid("repository.required")},
		{"an assignee who may not read it", owner, func(f *fixture, in *issues.ImportedIssue) { in.AssigneeID = f.gwen.ID }, invalid("assignee.unreadable")},
		{"a duplicate", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Status = issues.StatusDuplicate }, invalid("status.duplicate")},
		{"no number", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Number = 0 }, invalid("number.invalid")},
		{"a number too large", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Number = issues.MaxImportedNumber + 1 }, invalid("number.invalid")},
		{"a creator from outside", owner, func(f *fixture, in *issues.ImportedIssue) { in.CreatorID = f.nia.ID }, invalid("writer.invalid")},
		{"a comment from outside", owner, func(f *fixture, in *issues.ImportedIssue) { in.Comments[0].AuthorID = f.nia.ID }, invalid("writer.invalid")},
		{"a reply from outside", owner, func(f *fixture, in *issues.ImportedIssue) { in.Comments[0].Replies[0].AuthorID = f.nia.ID }, invalid("writer.invalid")},
		{"created in the future", owner, func(_ *fixture, in *issues.ImportedIssue) { in.CreatedAt = now.Add(time.Second) }, invalid("time.invalid")},
		{"no creation time", owner, func(_ *fixture, in *issues.ImportedIssue) { in.CreatedAt = time.Time{} }, invalid("time.invalid")},
		{"changed before it was created", owner, func(_ *fixture, in *issues.ImportedIssue) { in.UpdatedAt = in.CreatedAt.Add(-time.Second) }, invalid("time.invalid")},
		{"closed before it was created", owner, func(_ *fixture, in *issues.ImportedIssue) {
			at := in.CreatedAt.Add(-time.Second)
			in.Status, in.ClosedAt, in.UpdatedAt = issues.StatusCanceled, &at, in.CreatedAt
		}, invalid("time.invalid")},
		{"closed without a time", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Status = issues.StatusDelivered }, invalid("closedAt.invalid")},
		{"open with a closing time", owner, func(_ *fixture, in *issues.ImportedIssue) { in.ClosedAt = new(now) }, invalid("closedAt.invalid")},
		{"an empty comment", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Comments[0].Body = " " }, &orgs.ValidationError{}},
		{"a comment from the future", owner, func(_ *fixture, in *issues.ImportedIssue) { in.Comments[0].CreatedAt = now.Add(time.Second) }, invalid("time.invalid")},
		{"a reply too long", owner, func(_ *fixture, in *issues.ImportedIssue) {
			in.Comments[0].Replies[0].Body = strings.Repeat("x", 20001)
		}, &orgs.ValidationError{}},
		{"a reply from before its comment", owner, func(_ *fixture, in *issues.ImportedIssue) {
			in.Comments[0].Replies[0].CreatedAt = in.Comments[0].CreatedAt.Add(-time.Second)
		}, invalid("time.invalid")},
		{"too many messages", owner, func(_ *fixture, in *issues.ImportedIssue) {
			in.Comments[0].Replies = slices.Repeat(in.Comments[0].Replies, issues.MaxImportedMessages)
		}, invalid("comments.too_many")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			in := imported(f)
			tc.change(f, &in)
			_, err := f.service.Import(context.Background(), tc.viewer(f), f.acme.ID, in)
			failed(t, "Import()", err, tc.want)
			if len(f.store.Issues) != 0 {
				t.Errorf("a refused import kept %+v", f.store.Issues)
			}
		})
	}
}

// TestImportNamesFirstWriterFromOutside checks that of several writers from outside, the refusal names the first.
func TestImportNamesFirstWriterFromOutside(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := imported(f)
	in.Comments[0].AuthorID, in.Comments[0].Replies[0].AuthorID = uuid.New(), uuid.New()
	_, err := f.service.Import(context.Background(), f.olivia, f.acme.ID, in)
	refusal, ok := errors.AsType[*orgs.ValidationError](err)
	if !ok || refusal.Field != "comments[0].authorID" {
		t.Errorf("Import() = %v; want comments[0].authorID refused", err)
	}
}

// An import starts no work, whoever the issue is assigned to.
func TestImportAssignedToAnAgent(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	in := imported(f.fixture)
	in.AssigneeID = f.builder.ID
	got, err := f.service.Import(context.Background(), f.olivia, f.acme.ID, in)
	if err != nil || got.Assignee == nil || got.Assignee.ID != f.builder.ID || got.Task != nil {
		t.Fatalf("Import() = %+v, %v; want it assigned to Builder with no task", got, err)
	}
	if tasks := f.tasks.KeptTasks(); len(tasks) != 0 {
		t.Errorf("tasks = %+v; want none", tasks)
	}
}
