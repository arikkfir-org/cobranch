package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/repos"
)

// chatFixture is codeFixture with the chats' store, and the chat of website's feature branch.
type chatFixture struct {
	*codeFixture
	s       *ChatStore
	feature chats.Subject
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	f := &chatFixture{codeFixture: newCodeFixture(t)}
	f.s = NewChatStore(f.pool)
	var err error
	if f.feature, err = f.s.Subject(context.Background(), f.website.ID, "feature"); err != nil {
		t.Fatal(err)
	}
	return f
}

func v7() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func TestChatStoreSubject(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	if s := f.feature; s.RepoID != f.website.ID || s.OrgID != f.acme.ID || s.Branch != "feature" || s.Head != shaC || s.OrgSlug != f.acme.Slug ||
		s.RepoSlug != "website" || s.BranchID == uuid.Nil {
		t.Errorf("Subject(feature) = %+v", s)
	}
	// An archived branch's chat is found by its name, and by its ID; a name no branch had is not found.
	old, err := f.s.Subject(ctx, f.website.ID, "old")
	if err != nil || old.Branch != "old" || old.Head != shaA || !old.Archived || f.feature.Archived {
		t.Errorf("Subject(old) = %+v, %v; want the archived branch", old, err)
	}
	if byID, err := f.s.ArchivedBranch(ctx, f.website.ID, old.BranchID); err != nil || byID != old {
		t.Errorf("ArchivedBranch(old) = %+v, %v; want %+v", byID, err, old)
	}
	for name, at := range map[string][2]uuid.UUID{"a live branch's ID": {f.website.ID, f.feature.BranchID}, "another repository's": {f.secret.ID, old.BranchID},
		"an ID no branch has": {f.website.ID, uuid.New()}} {
		if got, err := f.s.ArchivedBranch(ctx, at[0], at[1]); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("ArchivedBranch(%s) = %+v, %v, want %v", name, got, err, repos.ErrNotFound)
		}
	}
	if _, err := f.s.Subject(ctx, f.website.ID, "nothing"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Subject(nothing) = %v, want %v", err, repos.ErrNotFound)
	}
	if held, err := f.s.HasCommit(ctx, f.website.ID, shaB); err != nil || !held {
		t.Errorf("HasCommit(b) = %v, %v", held, err)
	}
	if held, err := f.s.HasCommit(ctx, f.secret.ID, shaB); err != nil || held {
		t.Errorf("HasCommit(another repository's) = %v, %v", held, err)
	}
}

func TestChatStoreBranch(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	old, err := f.s.Subject(ctx, f.website.ID, "old")
	if err != nil {
		t.Fatal(err)
	}
	// A branch's ID finds it, live or archived, as its name does.
	tests := []struct {
		name    string
		id      uuid.UUID
		want    chats.Subject
		wantErr error
	}{
		{name: "a live branch", id: f.feature.BranchID, want: f.feature},
		{name: "an archived branch", id: old.BranchID, want: old},
		{name: "a branch never pushed", id: v7(), wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		if got, err := f.s.Branch(ctx, tt.id); !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("%s: Branch() = %+v, %v; want %+v, %v", tt.name, got, err, tt.want, tt.wantErr)
		}
	}
	// It finds the branch under the name it has now, as one restored under another name has.
	if _, err := f.pool.Exec(ctx, "UPDATE branches SET name = 'renamed' WHERE id = $1", f.feature.BranchID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.Branch(ctx, f.feature.BranchID); err != nil || got.Branch != "renamed" {
		t.Errorf("Branch(renamed) = %+v, %v; want it named renamed", got, err)
	}
}

// started starts a thread of by's on feature, and returns it.
func (f *chatFixture) started(t *testing.T, by uuid.UUID, body string) chats.Thread {
	t.Helper()
	thread, _, err := f.s.StartThread(context.Background(), chats.Poster{ID: by}, f.feature, v7(), v7(), nil, chats.MessageContent{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

// changed starts a thread of Max's on feature, then edits its message, resolves the thread, opens it again and deletes
// the message, and returns the thread and the message's ID.
func (f *chatFixture) changed(t *testing.T) (chats.Thread, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	thread := f.started(t, f.max, "Hello")
	id := thread.Messages[0].ID
	if _, err := f.s.Edit(ctx, f.max, f.feature, id, 1, "Hello, world"); err != nil {
		t.Fatal(err)
	}
	for i, resolved := range []bool{true, false} { // the edit made the thread's version 2
		if _, err := f.s.Resolve(ctx, f.nia, f.feature, thread.ID, int64(i+2), resolved); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.Delete(ctx, f.nia, f.feature, id, 2); err != nil {
		t.Fatal(err)
	}
	return thread, id
}

func TestChatStoreStartThread(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	anchor := &chats.Anchor{SHA: shaC, Path: "src/main.go", StartLine: 3, EndLine: 5}
	first, created, err := f.s.StartThread(ctx, chats.Poster{ID: f.max}, f.feature, v7(), v7(), anchor, chats.MessageContent{Body: "Why *this*?"})
	if err != nil || !created {
		t.Fatalf("StartThread() = %v, %v", created, err)
	}
	if first.StartedBy == nil || first.StartedBy.ID != f.max || first.Anchor == nil || *first.Anchor != *anchor || first.Version != 1 ||
		len(first.Messages) != 1 || first.Messages[0].Body != "Why *this*?" || first.Messages[0].Author.ID != f.max {
		t.Fatalf("StartThread() = %+v", first)
	}
	again, created, err := f.s.StartThread(ctx, chats.Poster{ID: f.nia}, f.feature, first.ID, v7(), nil, chats.MessageContent{Body: "Again"})
	if err != nil || created || again.ID != first.ID || len(again.Messages) != 1 {
		t.Errorf("StartThread(its ID again) = %+v, %v, %v; want the thread, not started again", again, created, err)
	}
	main, err := f.s.Subject(ctx, f.website.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.StartThread(ctx, chats.Poster{ID: f.max}, main, first.ID, v7(), nil, chats.MessageContent{Body: "Elsewhere"}); !errors.Is(err, chats.ErrIDTaken) {
		t.Errorf("StartThread(another chat's ID) = %v, want %v", err, chats.ErrIDTaken)
	}
}

func TestChatStorePost(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	first, second, reply := f.started(t, f.max, "Why?"), f.started(t, f.nia, "Ship it"), v7()
	if m, created, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, f.feature, first.ID, reply, chats.MessageContent{Body: "Because"}); err != nil || !created || m.ThreadID != first.ID ||
		m.Author.ID != f.nia {
		t.Fatalf("Post() = %+v, %v, %v", m, created, err)
	}
	if _, created, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, f.feature, first.ID, reply, chats.MessageContent{Body: "Because"}); err != nil || created {
		t.Errorf("Post(its ID again) = %v, %v; want it found", created, err)
	}
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, f.feature, second.ID, reply, chats.MessageContent{Body: "Because"}); !errors.Is(err, chats.ErrIDTaken) {
		t.Errorf("Post(another thread's message's ID) = %v, want %v", err, chats.ErrIDTaken)
	}
	main, err := f.s.Subject(ctx, f.website.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, main, first.ID, v7(), chats.MessageContent{Body: "Lost"}); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Post() to another chat's thread = %v, want %v", err, repos.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name IN ('chat_threads', 'chat_messages') AND principal_id = $1", f.nia); n != 4 {
		t.Errorf("Nia's audit rows = %d, want 4: a thread, two messages and the version of the thread she answered", n)
	}
}

func TestChatStoreThreadAnchored(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	tests := []struct {
		name   string
		anchor *chats.Anchor
	}{
		{name: "a thread on lines", anchor: &chats.Anchor{SHA: shaC, Path: "src/main.go", StartLine: 3, EndLine: 5}},
		{name: "a thread on none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for how, m := range f.answers(t, tt.anchor) {
				if want := tt.anchor != nil; m.ThreadAnchored != want {
					t.Errorf("%s: ThreadAnchored = %t, want %t", how, m.ThreadAnchored, want)
				}
			}
		})
	}
}

// answers starts a thread of Max's on feature, on anchor's lines if any, has Nia reply and edit her reply, and answers
// each message as each of the store's answers gives it: started, posted, edited, read alone, in its thread and in an
// update.
func (f *chatFixture) answers(t *testing.T, anchor *chats.Anchor) map[string]chats.Message {
	t.Helper()
	ctx := context.Background()
	thread, _, err := f.s.StartThread(ctx, chats.Poster{ID: f.max}, f.feature, v7(), v7(), anchor, chats.MessageContent{Body: "Why?"})
	if err != nil {
		t.Fatal(err)
	}
	posted, _, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, f.feature, thread.ID, v7(), chats.MessageContent{Body: "Because"})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := f.s.Edit(ctx, f.nia, f.feature, posted.ID, chats.AnyVersion, "Because, really")
	if err != nil {
		t.Fatal(err)
	}
	read, err := f.s.Message(ctx, f.feature, posted.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.s.Thread(ctx, f.feature, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	updates, err := f.s.Updates(ctx, f.feature, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]chats.Message{"started": thread.Messages[0], "posted": posted, "edited": edited, "read": read,
		"in its thread": again.Messages[1], "in an update": *updates[len(updates)-1].Message}
}

func TestChatStoreThreads(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	first, second, reply := f.started(t, f.max, "Why?"), f.started(t, f.nia, "Ship it"), v7()
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.nia}, f.feature, first.ID, reply, chats.MessageContent{Body: "Because"}); err != nil {
		t.Fatal(err)
	}
	page, after, err := f.s.Threads(ctx, f.feature, uuid.Nil, 10)
	if err != nil || len(page) != 2 || page[0].ID != second.ID || page[1].ID != first.ID || len(page[1].Messages) != 2 ||
		page[1].Messages[1].ID != reply || after == 0 {
		t.Fatalf("Threads() = %+v, %d, %v; want second, then first with its reply", page, after, err)
	}
	older, _, err := f.s.Threads(ctx, f.feature, second.ID, 10)
	if err != nil || len(older) != 1 || older[0].ID != first.ID {
		t.Errorf("Threads(before second) = %+v, %v; want first", older, err)
	}
	main, err := f.s.Subject(ctx, f.website.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if none, _, err := f.s.Threads(ctx, main, uuid.Nil, 10); err != nil || len(none) != 0 {
		t.Errorf("Threads(main) = %+v, %v; want none", none, err)
	}
	if _, err := f.s.Thread(ctx, main, first.ID); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Thread(another chat's) = %v, want %v", err, repos.ErrNotFound)
	}
	if _, err := f.s.Message(ctx, main, reply); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Message(another chat's) = %v, want %v", err, repos.ErrNotFound)
	}
}

func TestChatStoreEditResolve(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	thread := f.started(t, f.max, "Hello")
	id := thread.Messages[0].ID
	edited, err := f.s.Edit(ctx, f.max, f.feature, id, 1, "Hello, world")
	if err != nil || edited.Body != "Hello, world" || edited.EditedAt == nil || edited.Version != 2 {
		t.Fatalf("Edit() = %+v, %v", edited, err)
	}
	if _, err := f.s.Edit(ctx, f.max, f.feature, id, 1, "Stale"); !errors.Is(err, chats.ErrChanged) {
		t.Errorf("Edit(from version 1) = %v, want %v", err, chats.ErrChanged)
	}
	// The edit bumped the thread's version too, so its ETag covers its messages.
	resolved, err := f.s.Resolve(ctx, f.nia, f.feature, thread.ID, chats.AnyVersion, true)
	if err != nil || resolved.ResolvedAt == nil || resolved.ResolvedBy == nil || resolved.ResolvedBy.ID != f.nia || resolved.Version != 3 ||
		len(resolved.Messages) != 1 {
		t.Fatalf("Resolve() = %+v, %v", resolved, err)
	}
	if _, err := f.s.Resolve(ctx, f.max, f.feature, thread.ID, 1, false); !errors.Is(err, chats.ErrChanged) {
		t.Errorf("Resolve(from version 1) = %v, want %v", err, chats.ErrChanged)
	}
	reopened, err := f.s.Resolve(ctx, f.max, f.feature, thread.ID, 3, false)
	if err != nil || reopened.ResolvedAt != nil || reopened.ResolvedBy != nil || reopened.Version != 4 {
		t.Errorf("Resolve(open) = %+v, %v", reopened, err)
	}
}

func TestChatStoreDelete(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	id := f.started(t, f.max, "Hello").Messages[0].ID
	if err := f.s.Delete(ctx, f.nia, f.feature, id, 1); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	gone, err := f.s.Message(ctx, f.feature, id)
	if err != nil || gone.Body != "" || gone.DeletedAt == nil || gone.DeletedBy == nil || gone.DeletedBy.ID != f.nia {
		t.Errorf("Message() after Delete() = %+v, %v", gone, err)
	}
	if err := f.s.Delete(ctx, f.nia, f.feature, id, chats.AnyVersion); !errors.Is(err, chats.ErrChanged) {
		t.Errorf("Delete() again = %v, want %v", err, chats.ErrChanged)
	}
	if _, err := f.s.Edit(ctx, f.max, f.feature, id, chats.AnyVersion, "Back"); !errors.Is(err, chats.ErrChanged) {
		t.Errorf("Edit() of a deleted message = %v, want %v", err, chats.ErrChanged)
	}
}

func TestChatStoreUpdates(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	thread, id := f.changed(t)
	updates, err := f.s.Updates(ctx, f.feature, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []chats.UpdateKind{chats.ThreadStarted, chats.MessageEdited, chats.ThreadResolved, chats.ThreadReopened, chats.MessageDeleted}
	if len(updates) != len(want) {
		t.Fatalf("Updates() = %+v, want %v", updates, want)
	}
	for i, u := range updates {
		if u.Kind != want[i] || u.Thread.ID != thread.ID || (u.Message == nil) != (u.Kind == chats.ThreadResolved || u.Kind == chats.ThreadReopened) ||
			i > 0 && u.Cursor <= updates[i-1].Cursor {
			t.Errorf("update %d = %+v, want %s on %s in order", i, u, want[i], thread.ID)
		}
	}
	if u := updates[0]; u.Message == nil || u.Message.ID != id || u.Message.DeletedAt == nil || u.Thread.Version != 5 {
		t.Errorf("first update = %+v; want the message and thread as they are now", u)
	}
	if later, err := f.s.Updates(ctx, f.feature, updates[2].Cursor, 100); err != nil || len(later) != 2 || later[0].Kind != chats.ThreadReopened {
		t.Errorf("Updates(after the third) = %+v, %v; want the last two", later, err)
	}
	if _, after, err := f.s.Threads(ctx, f.feature, uuid.Nil, 10); err != nil || after != updates[len(updates)-1].Cursor {
		t.Errorf("Threads()' cursor = %d, %v; want %d", after, err, updates[len(updates)-1].Cursor)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind LIKE 'chat.%' AND subject_id = $1 AND org_id = $2", f.feature.BranchID, f.acme.ID); n != 5 {
		t.Errorf("chat events = %d, want 5", n)
	}
}

func TestChatStoreArchivedBranch(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	thread := f.started(t, f.max, "Hello")
	if _, err := f.pool.Exec(ctx, "UPDATE branches SET archived_at = now(), archive_cause = 'request' WHERE id = $1", f.feature.BranchID); err != nil {
		t.Fatal(err)
	}
	// An archived branch's chat stays open.
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.max}, f.feature, thread.ID, v7(), chats.MessageContent{Body: "Late"}); err != nil {
		t.Errorf("Post() to an archived branch's chat = %v, want it posted", err)
	}
	if kept, err := f.s.Thread(ctx, f.feature, thread.ID); err != nil || len(kept.Messages) != 2 {
		t.Errorf("Thread() of an archived branch's chat = %+v, %v; want both messages", kept, err)
	}
	// Its name finds it while no live branch has the name, and the live one once the name is pushed again.
	if subj, err := f.s.Subject(ctx, f.feature.RepoID, f.feature.Branch); err != nil || subj.BranchID != f.feature.BranchID {
		t.Errorf("Subject() of an archived branch = %+v, %v; want branch %s", subj, err, f.feature.BranchID)
	}
	again := v7()
	if _, err := f.pool.Exec(ctx, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at)
		SELECT $1, org_id, repo_id, name, head, now(), now() FROM branches WHERE id = $2`, again, f.feature.BranchID); err != nil {
		t.Fatal(err)
	}
	if subj, err := f.s.Subject(ctx, f.feature.RepoID, f.feature.Branch); err != nil || subj.BranchID != again {
		t.Errorf("Subject() of a name pushed again = %+v, %v; want the live branch %s", subj, err, again)
	}
	// Its ID still names the archived one, whose chat still takes messages.
	archived, err := f.s.ArchivedBranch(ctx, f.feature.RepoID, f.feature.BranchID)
	if err != nil || archived.BranchID != f.feature.BranchID {
		t.Fatalf("ArchivedBranch() once its name is pushed again = %+v, %v; want branch %s", archived, err, f.feature.BranchID)
	}
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.max}, archived, thread.ID, v7(), chats.MessageContent{Body: "Later"}); err != nil {
		t.Errorf("Post() to the archived branch's chat once its name is pushed again = %v", err)
	}
	// A branch deleted for good takes none.
	if _, err := f.pool.Exec(ctx, "DELETE FROM branches WHERE id = $1", f.feature.BranchID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Post(ctx, chats.Poster{ID: f.max}, archived, thread.ID, v7(), chats.MessageContent{Body: "Gone"}); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Post() to the chat of a branch deleted for good = %v, want %v", err, repos.ErrNotFound)
	}
}

func TestChatHub(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := ListenChats(ctx, f.pool)
	wake, stop := hub.Watch(f.feature.BranchID)
	defer stop()
	other, stopOther := hub.Watch(uuid.New())
	defer stopOther()
	// The first wake comes when the hub starts to listen; the next with the change.
	for _, what := range []string{"listening", "a change"} {
		if what == "a change" {
			drain(other)
			if _, _, err := f.s.StartThread(ctx, chats.Poster{ID: f.max}, f.feature, v7(), v7(), nil, chats.MessageContent{Body: "Hi"}); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-wake:
		case <-time.After(10 * time.Second):
			t.Fatalf("no wake on %s", what)
		}
	}
	select {
	case <-other:
		t.Error("a change to one chat woke another's watcher")
	case <-time.After(200 * time.Millisecond):
	}
}

// drain takes a wake from ch, if one waits.
func drain(ch <-chan struct{}) {
	select {
	case <-ch:
	case <-time.After(time.Second):
	}
}
