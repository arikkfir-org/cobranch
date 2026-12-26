package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/issues"
)

// imported is newIssue as Max's issue of number, delivered, made on 2 January 2026 and closed two days later, with
// Max's comment of the day between and Olivia's reply an hour after it.
func (f *issueChatFixture) imported(number int) (issues.Issue, []issues.ImportedComment) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	commented, closed := created.AddDate(0, 0, 1), created.AddDate(0, 0, 2)
	issue := issues.Issue{ID: v7(), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Number: number, Title: "Show pushes", Status: issues.StatusDelivered,
		CreatedBy: &issues.Principal{ID: f.max}, CreatedAt: created, UpdatedAt: closed, ClosedAt: &closed, Version: 1}
	return issue, []issues.ImportedComment{{ThreadID: v7(),
		ImportedMessage: issues.ImportedMessage{ID: v7(), AuthorID: f.max, CreatedAt: commented, Body: "Seen in Safari"},
		Replies:         []issues.ImportedMessage{{ID: v7(), AuthorID: f.olivia, CreatedAt: commented.Add(time.Hour), Body: "And in Firefox"}}}}
}

func TestIssueStoreImport(t *testing.T) {
	t.Parallel()
	f := newIssueChatFixture(t)
	ctx := context.Background()
	issue, comments := f.imported(42)
	got, err := f.is.Import(ctx, f.olivia, issue, comments)
	if err != nil {
		t.Fatal(err)
	}
	if got.Identifier() != "ACME-42" || got.CreatedBy == nil || got.CreatedBy.ID != f.max || !got.CreatedAt.Equal(issue.CreatedAt) ||
		!got.UpdatedAt.Equal(issue.UpdatedAt) || got.ClosedAt == nil || !got.ClosedAt.Equal(*issue.ClosedAt) || got.Status != issues.StatusDelivered {
		t.Errorf("Import() = %+v; want ACME-42 as Max made it", got)
	}
	chat, err := f.s.Issue(ctx, f.acme.ID, 42)
	if err != nil {
		t.Fatal(err)
	}
	threads, _, err := f.s.Threads(ctx, chat, uuid.Nil, 10)
	if err != nil || len(threads) != 1 || len(threads[0].Messages) != 2 || !threads[0].CreatedAt.Equal(comments[0].CreatedAt) {
		t.Fatalf("Threads() = %+v, %v; want the comment's with its reply", threads, err)
	}
	for i, want := range []issues.ImportedMessage{comments[0].ImportedMessage, comments[0].Replies[0]} {
		if m := threads[0].Messages[i]; m.Body != want.Body || m.Author == nil || m.Author.ID != want.AuthorID || !m.CreatedAt.Equal(want.CreatedAt) {
			t.Errorf("message %d = %+v; want %+v", i, m, want)
		}
	}
	events, err := f.is.Activity(ctx, issue.ID)
	if err != nil || len(events) != 1 || events[0].Kind != "issue.imported" || events[0].Actor == nil || events[0].Actor.ID != f.olivia {
		t.Errorf("Activity() = %+v, %v; want issue.imported by Olivia alone", events, err)
	}
	var actions []string
	if err := f.pool.QueryRow(ctx, "SELECT coalesce(array_agg(kind || ' ' || (event ->> 'action')), '{}') FROM recent_events WHERE event -> 'issue' ->> 'id' = $1",
		issue.ID.String()).Scan(&actions); err != nil || !slices.Equal(actions, []string{"issue.changed imported"}) {
		t.Errorf("its webhook events = %q, %v; want one, issue.changed with action imported", actions, err)
	}
	for table, ids := range map[string][]uuid.UUID{"issues": {issue.ID}, "chat_messages": {comments[0].ID, comments[0].Replies[0].ID}} {
		if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = $1 AND principal_id = $2 AND after->>'id' = ANY ($3::text[])",
			table, f.olivia, ids); n != len(ids) {
			t.Errorf("%d audit rows of %s by Olivia, want %d", n, table, len(ids))
		}
	}
}

// TestIssueStoreImportEpic checks that an imported epic keeps its status and its dates as an issue is imported into it,
// even one that a live branch names and moves, and follows the issue from its next change.
func TestIssueStoreImportEpic(t *testing.T) {
	t.Parallel()
	f := newIssueChatFixture(t)
	ctx := context.Background()
	epic, _ := f.imported(42)
	epic.Kind = issues.KindEpic
	if _, err := f.is.Import(ctx, f.olivia, epic, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewCodeStore(f.pool).DescribeBranch(ctx, f.olivia, f.website.ID, "feature", code.AnyDescription, "Closes ACME-43"); err != nil {
		t.Fatal(err)
	}
	issue, comments := f.imported(43)
	issue.Epic, issue.Status, issue.ClosedAt = &issues.RelatedIssue{ID: epic.ID}, issues.StatusTodo, nil
	storedIssue, err := f.is.Import(ctx, f.olivia, issue, comments)
	if err != nil || storedIssue.Status != issues.StatusInProgress {
		t.Fatalf("Import(ACME-43) = %+v, %v; want its branch to move it to In progress", storedIssue, err)
	}
	got, err := f.is.Get(ctx, f.acme.ID, 42)
	if err != nil || got.Status != issues.StatusDelivered || !got.UpdatedAt.Equal(epic.UpdatedAt) || got.ClosedAt == nil || !got.ClosedAt.Equal(*epic.ClosedAt) {
		t.Errorf("the epic with an issue imported = %+v, %v; want it as it was imported", got, err)
	}
	next := storedIssue
	next.Status = issues.StatusTodo
	if _, err := f.is.Update(ctx, f.olivia, next, next.Version, []issues.Change{{Field: "status", From: string(storedIssue.Status), To: string(next.Status)}}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.is.Get(ctx, f.acme.ID, 42); err != nil || got.Status != issues.StatusTodo || got.ClosedAt != nil {
		t.Errorf("the epic once its issue changed = %+v, %v; want it in Todo", got, err)
	}
}

func TestIssueStoreImportNumbers(t *testing.T) {
	t.Parallel()
	f := newIssueChatFixture(t) // with ACME-1
	ctx := context.Background()
	for _, tt := range []struct {
		number, wantNext int
		want             error
	}{
		{number: 42, wantNext: 43},
		{number: 7, wantNext: 44},
		{number: 42, wantNext: 45, want: issues.ErrNumberTaken},
		{number: 1, wantNext: 46, want: issues.ErrNumberTaken},
		{number: issues.MaxImportedNumber, wantNext: issues.MaxImportedNumber + 1},
	} {
		issue, comments := f.imported(tt.number)
		if _, err := f.is.Import(ctx, f.olivia, issue, comments); !errors.Is(err, tt.want) {
			t.Fatalf("Import(%d) = %v, want %v", tt.number, err, tt.want)
		}
		next, err := f.is.Create(ctx, f.olivia, issues.Issue{ID: v7(), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: "Next", Status: issues.StatusTodo,
			CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
		if err != nil || next.Number != tt.wantNext {
			t.Errorf("the issue created after Import(%d) = number %d, %v; want %d", tt.number, next.Number, err, tt.wantNext)
		}
	}
}

func TestIssueStoreImportFailed(t *testing.T) {
	t.Parallel()
	f := newIssueChatFixture(t)
	ctx := context.Background()
	issue, comments := f.imported(42)
	comments[0].Replies[0].AuthorID = uuid.New()
	if _, err := f.is.Import(ctx, f.olivia, issue, comments); err == nil {
		t.Fatal("Import() took a reply by nobody")
	}
	if _, err := f.is.Get(ctx, f.acme.ID, 42); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Get() = %v, want %v", err, issues.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM chat_threads WHERE id = $1", comments[0].ThreadID); n != 0 {
		t.Errorf("a failed import left %d threads", n)
	}
	if n := count(t, f.pool, "SELECT last FROM issue_numbers WHERE org_id = $1", f.acme.ID); n != 1 {
		t.Errorf("a failed import moved the last number to %d", n)
	}
}

// TestIssueImportMigrationDown checks that rolling migration 00173 back takes issues.import from every role, and keeps
// an imported issue, whose activity says it was created.
func TestIssueImportMigrationDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := schemaDatabase(t)
	owners := "SELECT count(*) FROM roles WHERE id = $1 AND permissions @> '{issues.import}'"
	if n := count(t, pool, owners, auth.RoleOwner); n != 1 {
		t.Error("Owner doesn't hold issues.import")
	}
	org := insertOrganizationWithAgents(ctx, t, pool, nil)
	issue, actor := v7(), v7()
	exec(ctx, t, pool, "INSERT INTO principals (id, kind, display_name) VALUES ($1, 'user', 'Olivia')", actor)
	exec(ctx, t, pool, "INSERT INTO issues (id, org_id, repo_id, number, title, status) VALUES ($1, $2, $3, 42, 'Imported', 'todo')", issue, org, insertRepository(ctx, t, pool, org))
	exec(ctx, t, pool, "INSERT INTO events (actor_id, org_id, kind, subject_id, details) VALUES ($1, $2, 'issue.imported', $3, '{}')", actor, org, issue)
	if _, err := newSchema(t, pool, migrations.FS, migrations.Go...).provider.DownTo(ctx, 172); err != nil {
		t.Fatalf("rolling 00173 back = %v", err)
	}
	if n := count(t, pool, owners, auth.RoleOwner); n != 0 {
		t.Error("Owner holds issues.import after the rollback")
	}
	if n := count(t, pool, "SELECT count(*) FROM events WHERE subject_id = $1 AND kind = 'issue.created'", issue); n != 1 {
		t.Errorf("%d issue.created events of the imported issue, want 1", n)
	}
}
