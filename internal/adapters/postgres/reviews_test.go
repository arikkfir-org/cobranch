package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

func TestCodeStoreSubmitReview(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	changes, err := f.c.SubmitReview(ctx, f.max, f.website.ID, f.shaD, code.ReviewInput{State: code.ReviewChangesRequested, Body: "Rename the handler"})
	if err != nil {
		t.Fatal(err)
	}
	if changes.Reviewer == nil || changes.Reviewer.ID != f.max || changes.Reviewer.DisplayName == "" ||
		wrongUsername(t, f.pool, f.max, changes.Reviewer.Username) || changes.ReviewerKind != auth.KindUser || changes.SHA != f.shaD ||
		changes.State != code.ReviewChangesRequested || changes.Body != "Rename the handler" || changes.SubmittedAt.IsZero() {
		t.Fatalf("SubmitReview() = %+v", changes)
	}
	approved, err := f.c.SubmitReview(ctx, f.max, f.website.ID, f.shaD, code.ReviewInput{State: code.ReviewApproved})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.c.SubmitReview(ctx, f.nia, f.website.ID, shaB, code.ReviewInput{State: code.ReviewNeutral}); err != nil {
		t.Errorf("SubmitReview() on another commit = %v", err)
	}

	list, err := f.c.Reviews(ctx, f.website.ID, f.shaD, uuid.Nil, 10)
	if err != nil || len(list) != 2 || list[0].ID != changes.ID || list[1].ID != approved.ID {
		t.Errorf("Reviews(d) = %+v, %v; want the two of Max's, in order", list, err)
	}
	c, _, err := f.c.Commit(ctx, f.website.ID, f.shaD)
	if err != nil || len(c.Reviews) != 2 || c.Reviews[1].ID != approved.ID {
		t.Errorf("Commit(d).Reviews = %+v, %v; want the two of Max's", c.Reviews, err)
	}
	if got, err := f.c.Review(ctx, f.website.ID, approved.ID); err != nil || got.ID != approved.ID || got.State != code.ReviewApproved {
		t.Errorf("Review() = %+v, %v; want %+v", got, err, approved)
	}

	for name, call := range map[string]func() error{
		"a review of a commit the repository doesn't hold": func() error {
			_, err := f.c.SubmitReview(ctx, f.max, f.website.ID, f.shaE, code.ReviewInput{State: code.ReviewApproved})
			return err
		},
		"another repository's commit": func() error {
			_, err := f.c.SubmitReview(ctx, f.max, f.secret.ID, f.shaD, code.ReviewInput{State: code.ReviewApproved})
			return err
		},
		"the reviews of a commit the repository doesn't hold": func() error { _, err := f.c.Reviews(ctx, f.website.ID, f.shaE, uuid.Nil, 10); return err },
		"another repository's review":                         func() error { _, err := f.c.Review(ctx, f.secret.ID, approved.ID); return err },
		"a review that isn't there":                           func() error { _, err := f.c.Review(ctx, f.website.ID, uuid.New()); return err },
	} {
		if err := call(); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("%s: %v, want %v", name, err, repos.ErrNotFound)
		}
	}

	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'reviews' AND principal_id = $1", f.max); n != 2 {
		t.Errorf("Max's audit rows = %d, want 2", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'review.submitted' AND actor_id = $1 AND org_id = $2", f.max, f.acme.ID); n != 2 {
		t.Errorf("Max's review.submitted events = %d, want 2", n)
	}
}

func TestCodeStoreReviewsPages(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	var ids []uuid.UUID
	for _, state := range []code.ReviewState{code.ReviewNeutral, code.ReviewApproved} {
		r, err := f.c.SubmitReview(ctx, f.max, f.website.ID, f.shaD, code.ReviewInput{State: state, Body: "Reviewed"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	other, err := f.c.SubmitReview(ctx, f.nia, f.website.ID, shaB, code.ReviewInput{State: code.ReviewApproved})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		after uuid.UUID
		limit int
		want  []uuid.UUID
	}{
		{name: "every one", limit: 10, want: ids},
		{name: "the first page", limit: 1, want: ids[:1]},
		{name: "after the first", after: ids[0], limit: 1, want: ids[1:]},
		{name: "after the last", after: ids[1], limit: 10},
		{name: "after another commit's", after: other.ID, limit: 10},
		{name: "after one that isn't there", after: uuid.New(), limit: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.c.Reviews(ctx, f.website.ID, f.shaD, tt.after, tt.limit)
			found := make([]uuid.UUID, 0, len(got))
			for _, r := range got {
				found = append(found, r.ID)
			}
			if err != nil || !slices.Equal(found, tt.want) {
				t.Errorf("Reviews(d) = %v, %v; want %v", found, err, tt.want)
			}
		})
	}
}

func TestCodeStoreReviewComments(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	in := code.ReviewInput{State: code.ReviewChangesRequested, Branch: "feature", Comments: []code.ReviewComment{
		{Anchor: code.Anchor{SHA: shaC, Path: "src/main.go", StartLine: 3, EndLine: 5}, Body: "Rename *this*"},
		{Anchor: code.Anchor{SHA: shaA, Path: "README.md", StartLine: 1, EndLine: 1}, Body: "Typo"},
	}}
	review, err := f.c.SubmitReview(ctx, f.max, f.website.ID, shaC, in)
	if err != nil {
		t.Fatal(err)
	}
	threads, _, err := f.s.Threads(ctx, f.feature, uuid.Nil, 10)
	if err != nil || len(threads) != 2 {
		t.Fatalf("Threads() = %+v, %v; want the review's two comments", threads, err)
	}
	for i, th := range threads { // newest first
		c := in.Comments[len(in.Comments)-1-i]
		if th.ReviewID == nil || *th.ReviewID != review.ID || th.ReviewedSHA != shaC || th.Anchor == nil || *th.Anchor != c.Anchor || th.StartedBy == nil || th.StartedBy.ID != f.max ||
			len(th.Messages) != 1 || th.Messages[0].Body != c.Body || th.Messages[0].Author == nil || th.Messages[0].Author.ID != f.max {
			t.Errorf("thread %d = %+v, want comment %+v of review %s", i, th, c, review.ID)
		}
	}
	if updates, err := f.s.Updates(ctx, f.feature, 0, 10); err != nil || len(updates) != 2 || updates[0].Kind != chats.ThreadStarted ||
		updates[0].Thread.ID != threads[1].ID || updates[0].Message == nil {
		t.Errorf("Updates() = %+v, %v; want the two threads started, in order", updates, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'chat_threads' AND principal_id = $1", f.max); n != 2 {
		t.Errorf("Max's chat_threads audit rows = %d, want 2", n)
	}

	// A review that is gone leaves its comments in the chat, with their answers.
	if _, err := f.pool.Exec(ctx, "DELETE FROM reviews WHERE id = $1", review.ID); err != nil {
		t.Fatal(err)
	}
	if kept, err := f.s.Thread(ctx, f.feature, threads[0].ID); err != nil || kept.ReviewID != nil || kept.ReviewedSHA != "" || len(kept.Messages) != 1 {
		t.Errorf("Thread() of a review that is gone = %+v, %v; want it kept, of no review", kept, err)
	}

	// A branch archived since the service found it refuses the comments, and the review with them.
	if _, err := f.pool.Exec(ctx, "UPDATE branches SET archived_at = now(), archive_cause = 'request' WHERE id = $1", f.feature.BranchID); err != nil {
		t.Fatal(err)
	}
	for _, branch := range []string{"feature", "nowhere"} {
		in.Branch = branch
		if _, err := f.c.SubmitReview(ctx, f.max, f.website.ID, shaC, in); !errors.Is(err, chats.ErrBranchArchived) {
			t.Errorf("SubmitReview() with comments on %s = %v, want %v", branch, err, chats.ErrBranchArchived)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM reviews WHERE repo_id = $1", f.website.ID); n != 0 {
		t.Errorf("reviews = %d, want none of the refused", n)
	}
}

func TestCodeStoreReviewReplies(t *testing.T) {
	t.Parallel()
	f := newChatFixture(t)
	ctx := context.Background()
	open, resolved, onMain, deleted := threadsToAnswer(t, f)
	comment := code.ReviewComment{Anchor: code.Anchor{SHA: shaC, Path: "src/main.go", StartLine: 3, EndLine: 3}, Body: "And here"}
	unknown := func(i int) string { return fmt.Sprintf("replies[%d].threadID", i) }
	// Each case runs on the threads the ones before it left, in order.
	tests := []struct {
		name       string
		in         code.ReviewInput
		wantErr    string               // the field of its thread.unknown
		wantPosted map[uuid.UUID]string // thread → the reply the review posted to it
	}{
		{name: "a reply to an open thread", in: code.ReviewInput{State: code.ReviewApproved, Branch: "feature",
			Replies: []code.ReviewReply{{ThreadID: open.ID, Body: "Fixed, thanks"}}}, wantPosted: map[uuid.UUID]string{open.ID: "Fixed, thanks"}},
		{name: "a reply to a resolved thread, which stays resolved", in: code.ReviewInput{State: code.ReviewNeutral, Branch: "feature",
			Replies: []code.ReviewReply{{ThreadID: resolved.ID, Body: "Agreed"}}}, wantPosted: map[uuid.UUID]string{resolved.ID: "Agreed"}},
		{name: "replies beside a comment, a body and a verdict", in: code.ReviewInput{State: code.ReviewChangesRequested, Body: "One more round", Branch: "feature",
			Comments: []code.ReviewComment{comment},
			Replies:  []code.ReviewReply{{ThreadID: open.ID, Body: "Not quite"}, {ThreadID: resolved.ID, Body: "Still fine"}}},
			wantPosted: map[uuid.UUID]string{open.ID: "Not quite", resolved.ID: "Still fine"}},
		{name: "a thread of another branch", in: code.ReviewInput{State: code.ReviewApproved, Branch: "feature",
			Replies: []code.ReviewReply{{ThreadID: onMain, Body: "Here"}}}, wantErr: unknown(0)},
		{name: "a deleted thread", in: code.ReviewInput{State: code.ReviewApproved, Branch: "feature",
			Replies: []code.ReviewReply{{ThreadID: deleted, Body: "Here"}}}, wantErr: unknown(0)},
		{name: "one reply of several to no thread refuses the review whole", in: code.ReviewInput{State: code.ReviewChangesRequested, Branch: "feature",
			Comments: []code.ReviewComment{comment},
			Replies:  []code.ReviewReply{{ThreadID: open.ID, Body: "First"}, {ThreadID: v7(), Body: "Second"}}}, wantErr: unknown(1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkReviewReplies(t, f, tt.in, tt.wantErr, tt.wantPosted, resolved.ID) })
	}

	// Each reply appends its event, after the review's comments; a message posted on its own names no review.
	updates, err := f.s.Updates(ctx, f.feature, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var posted []string
	for _, u := range updates {
		if u.Kind == chats.MessagePosted && u.Message != nil && u.Message.ReviewID != nil {
			posted = append(posted, u.Message.Body)
		}
	}
	if want := []string{"Fixed, thanks", "Agreed", "Not quite", "Still fine"}; !slices.Equal(posted, want) {
		t.Errorf("replies posted = %q, want %q", posted, want)
	}
	if thread, err := f.s.Thread(ctx, f.feature, open.ID); err != nil || thread.Messages[0].ReviewID != nil {
		t.Errorf("Thread() = %+v, %v; want its first message of no review", thread, err)
	}

	// A review that is gone leaves its replies in their threads.
	if _, err := f.pool.Exec(ctx, "DELETE FROM reviews WHERE repo_id = $1", f.website.ID); err != nil {
		t.Fatal(err)
	}
	if thread, err := f.s.Thread(ctx, f.feature, open.ID); err != nil || len(thread.Messages) != 3 || thread.Messages[1].ReviewID != nil {
		t.Errorf("Thread() of reviews that are gone = %+v, %v; want its replies kept, of no review", thread, err)
	}
}

// threadsToAnswer starts Nia's threads for a review to answer: one open on feature, one resolved there, one on main,
// and one deleted since.
func threadsToAnswer(t *testing.T, f *chatFixture) (open, resolved chats.Thread, onMain, deleted uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	open = f.started(t, f.nia, "Why this bound?")
	resolved = f.started(t, f.nia, "Typo here")
	if _, err := f.s.Resolve(ctx, f.nia, f.feature, resolved.ID, resolved.Version, true); err != nil {
		t.Fatal(err)
	}
	main, err := f.s.Subject(ctx, f.website.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	thread, _, err := f.s.StartThread(ctx, chats.Poster{ID: f.nia}, main, v7(), v7(), nil, chats.MessageContent{Body: "On main"})
	if err != nil {
		t.Fatal(err)
	}
	gone := f.started(t, f.nia, "Gone soon")
	if _, err := f.pool.Exec(ctx, "DELETE FROM chat_threads WHERE id = $1", gone.ID); err != nil {
		t.Fatal(err)
	}
	return open, resolved, thread.ID, gone.ID
}

// checkReviewReplies submits Max's review in of feature's head, c, and checks that it was refused with thread.unknown of
// field wantErr, writing nothing, or that it posted each reply of wantPosted as the last message of its thread, naming
// the review, and left resolved alone of them resolved.
func checkReviewReplies(t *testing.T, f *chatFixture, in code.ReviewInput, wantErr string, wantPosted map[uuid.UUID]string, resolved uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	reviews := count(t, f.pool, "SELECT count(*) FROM reviews WHERE repo_id = $1", f.website.ID)
	messages := count(t, f.pool, "SELECT count(*) FROM chat_messages")
	review, err := f.c.SubmitReview(ctx, f.max, f.website.ID, shaC, in)
	if wantErr != "" {
		var invalid *orgs.ValidationError
		if !errors.As(err, &invalid) || invalid.Field != wantErr || invalid.Code != "thread.unknown" {
			t.Fatalf("SubmitReview() error = %v, want thread.unknown of %q", err, wantErr)
		}
		if n := count(t, f.pool, "SELECT count(*) FROM reviews WHERE repo_id = $1", f.website.ID); n != reviews {
			t.Errorf("reviews = %d, want %d: the refused review written", n, reviews)
		}
		if n := count(t, f.pool, "SELECT count(*) FROM chat_messages"); n != messages {
			t.Errorf("messages = %d, want %d: the refused review's posted", n, messages)
		}
		return
	}
	if err != nil {
		t.Fatalf("SubmitReview() error = %v", err)
	}
	if n, sent := count(t, f.pool, "SELECT count(*) FROM chat_messages"), len(in.Comments)+len(in.Replies); n != messages+sent {
		t.Errorf("messages = %d, want %d more than %d", n, sent, messages)
	}
	for threadID, body := range wantPosted {
		thread, err := f.s.Thread(ctx, f.feature, threadID)
		if err != nil {
			t.Fatal(err)
		}
		last := thread.Messages[len(thread.Messages)-1]
		if last.Body != body || last.ReviewID == nil || *last.ReviewID != review.ID || last.Author == nil || last.Author.ID != f.max {
			t.Errorf("thread %s's last message = %+v, want %q of review %s by Max", threadID, last, body, review.ID)
		}
		if (thread.ResolvedAt != nil) != (threadID == resolved) {
			t.Errorf("thread %s resolved at %v, want it as it was", threadID, thread.ResolvedAt)
		}
	}
}
