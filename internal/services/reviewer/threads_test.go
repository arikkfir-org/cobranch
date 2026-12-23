package reviewer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/harness"
	"cobranch.dev/internal/services/reviewer"
)

var (
	openID     = uuid.MustParse("0190f1b2-0000-7000-8000-000000000001")
	answeredID = uuid.MustParse("0190f1b2-0000-7000-8000-000000000002")
	resolvedID = uuid.MustParse("0190f1b2-0000-7000-8000-000000000003")
	othersID   = uuid.MustParse("0190f1b2-0000-7000-8000-000000000004")
	critic     = &chats.Principal{ID: agentID, DisplayName: "Critic"}
	dana       = &chats.Principal{ID: uuid.MustParse("0190f1b2-0000-7000-8000-00000000da9a"), DisplayName: "Dana"}
)

func (a *api) BranchThreads(_ context.Context, _, _, branch string) ([]chats.Thread, error) {
	if branch != "feature" {
		return nil, errors.New("another branch's threads")
	}
	return slices.Clone(a.threads), a.threadErr
}

func (a *api) Reply(_ context.Context, _, _, _ string, thread, id uuid.UUID, body string) error {
	if id.Version() != 7 {
		return errors.New("the API answered 400, id.invalid: an ID a poster picks is a UUIDv7")
	}
	if slices.Contains(a.messageIDs, id) {
		return nil
	}
	a.messageIDs = append(a.messageIDs, id)
	a.posted = append(a.posted, thread.String()[35:]+": "+body)
	return nil
}

func (a *api) Resolve(_ context.Context, _, _, _ string, thread uuid.UUID, resolved bool) error {
	a.settled = append(a.settled, fmt.Sprintf("%s: %v", thread.String()[35:], resolved))
	return nil
}

// thread is a thread that by started on a.go's line 4 at an earlier commit, with messages from by and then each of
// replies' authors, resolved by Dana when resolved.
func thread(id uuid.UUID, by *chats.Principal, resolved bool, replies ...string) chats.Thread {
	t := chats.Thread{ID: id, StartedBy: by, CreatedAt: created.Add(-time.Hour), Outdated: true,
		Anchor:   &chats.Anchor{SHA: strings.Repeat("c", 40), Path: "a.go", StartLine: 4, EndLine: 4},
		Messages: []chats.Message{{ID: uuid.New(), ThreadID: id, Author: by, Body: "Finding " + id.String()[35:] + ".", CreatedAt: created.Add(-time.Hour)}}}
	for _, r := range replies {
		t.Messages = append(t.Messages, chats.Message{ID: uuid.New(), ThreadID: id, Author: dana, Body: r, CreatedAt: created.Add(-time.Minute)})
	}
	if resolved {
		t.ResolvedAt, t.ResolvedBy = new(created.Add(-time.Second)), dana
	}
	return t
}

// earlier is a branch the reviewer reviewed before: its chat holds, newest first, another's thread, a thread of the
// reviewer's that Dana resolved, one she answered, and one nobody answered.
func earlier() *api {
	return &api{diff: change("a.go"), threads: []chats.Thread{thread(othersID, dana, false), thread(resolvedID, critic, true, "Fixed.", "Really."),
		thread(answeredID, critic, false, "Done in cccc."), thread(openID, critic, false)}}
}

func TestEarlierThreads(t *testing.T) {
	t.Parallel()
	t.Run("a branch the reviewer opened no thread on", func(t *testing.T) {
		t.Parallel()
		a := &api{diff: change("a.go"), threads: []chats.Thread{thread(othersID, dana, false)}}
		kit, err := reviewer.New(a).Prepare(context.Background(), work())
		if err != nil {
			t.Fatal(err)
		}
		reviews(t, a, kit)
		says(t, kit.Lead, nil, []string{"Your earlier threads"})
	})
	t.Run("threads that can't be read", func(t *testing.T) {
		t.Parallel()
		a := &api{diff: change("a.go"), threadErr: errors.New("the API answered 502")}
		if _, err := reviewer.New(a).Prepare(context.Background(), work()); err == nil || !strings.Contains(err.Error(), "reading the branch's threads") {
			t.Fatalf("Prepare() = %v, want the threads' failure", err)
		}
	})
	t.Run("a branch reviewed before", func(t *testing.T) {
		t.Parallel()
		a := earlier()
		kit, err := reviewer.New(a).Prepare(context.Background(), work())
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range kit.Tools {
			names = append(names, tool.Spec().Name)
		}
		if !slices.Equal(names, []string{"read_diff", "submit_review", "read_threads", "settle_thread"}) {
			t.Fatalf("tools %v", names)
		}
		says(t, kit.Lead, []string{"You opened 2 threads on this branch that are still open, and 1 that are resolved.",
			"Your verdict counts what still stands", "never another's"}, nil)
		r := run(t, kit, "read_threads", `{}`)
		failedAs(t, r, "")
		says(t, r.out, []string{
			"## Thread " + openID.String() + ": open\nOn a.go, lines 4 to 4, at commit cccccccccccc, which the branch has since removed: " +
				"`git diff cccccccccccc aaaaaaaaaaaa -- a.go` in your workspace",
			"From you at 2026-11-02 11:00 UTC:\nFinding 1.", "From Dana at 2026-11-02 11:59 UTC:\nDone in cccc.",
			"## Thread " + resolvedID.String() + ": resolved by Dana at 2026-11-02 11:59 UTC", "Its first message of 3:", "Finding 3.",
			"Threads 0 to 2 of 3."}, []string{othersID.String(), "Fixed.", "Really."})
		if i, j := strings.Index(r.out, openID.String()), strings.Index(r.out, resolvedID.String()); i > j {
			t.Error("the threads aren't oldest first")
		}
		failedAs(t, run(t, kit, "read_threads", `{"from":3}`), "from is a thread's number, from 0 to 2")
	})
}

func TestThreadsSayWhereTheirLinesAre(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		outdated bool
		position *chats.Position
		want     string
		never    string
	}{
		{name: "at the commit reviewed, its lines alone", position: &chats.Position{Side: code.SideHead, Path: "a.go", StartLine: 4, EndLine: 4},
			want: "at commit cccccccccccc.", never: "now lines"},
		{name: "lines a push moved, where they are now", outdated: true, position: &chats.Position{Side: code.SideHead, Path: "b.go", StartLine: 9, EndLine: 9},
			want: "at commit cccccccccccc, now lines 9 to 9 of b.go at the branch's head.", never: "git diff"},
		{name: "lines rewritten since, the lines in their place", outdated: true,
			position: &chats.Position{Side: code.SideHead, Path: "b.go", StartLine: 9, EndLine: 10, Changed: true},
			want:     "at commit cccccccccccc, rewritten since: lines 9 to 10 of b.go at the branch's head took their place.", never: "git diff"},
		{name: "lines the branch removes, at its base", outdated: true, position: &chats.Position{Side: code.SideBase, Path: "a.go", StartLine: 4, EndLine: 4},
			want: "at commit cccccccccccc, which the branch removes: lines 4 to 4 of a.go at its base.", never: "git diff"},
		{name: "lines the branch shows no longer, how to find what became of them", outdated: true,
			want: "which the branch has since removed: `git diff cccccccccccc aaaaaaaaaaaa -- a.go`", never: "now lines"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			th := thread(openID, critic, false)
			th.Outdated, th.Position = tt.outdated, tt.position
			kit, err := reviewer.New(&api{diff: change("a.go"), threads: []chats.Thread{th}}).Prepare(context.Background(), work())
			if err != nil {
				t.Fatal(err)
			}
			says(t, run(t, kit, "read_threads", `{}`).out, []string{tt.want}, []string{tt.never})
		})
	}
}

func TestSettleThread(t *testing.T) {
	t.Parallel()
	arg := func(id uuid.UUID, outcome, body string) string {
		return fmt.Sprintf(`{"thread":%q,"outcome":%q,"body":%q}`, id, outcome, body)
	}
	tests := []struct {
		name, args       string
		want, wantErr    string
		posted, resolved []string
	}{
		{name: "a fix it verified", args: arg(answeredID, "resolve", "Fixed in cccc: the bound is checked."),
			want:   "Thread " + answeredID.String() + ": resolve. 1 of your open threads are left to settle.",
			posted: []string{"2: Fixed in cccc: the bound is checked."}, resolved: []string{"2: true"}},
		{name: "one that still stands, with nothing new", args: arg(openID, "stands", ""),
			want: "Thread " + openID.String() + ": stands. 1 of your open threads are left to settle."},
		{name: "one that still stands, with something new", args: arg(openID, "stands", "Still off by one at line 9."),
			want: "Thread " + openID.String() + ": stands.", posted: []string{"1: Still off by one at line 9."}},
		{name: "a problem that came back", args: arg(resolvedID, "reopen", "Back: the check is gone again."),
			want: "Thread " + resolvedID.String() + ": reopen. 2 of your open threads", posted: []string{"3: Back: the check is gone again."}, resolved: []string{"3: false"}},
		{name: "a resolve that doesn't say why", args: arg(openID, "resolve", " "), wantErr: "resolve needs a body: one line saying why"},
		{name: "a reopen that doesn't say why", args: arg(resolvedID, "reopen", ""), wantErr: "reopen needs a body"},
		{name: "another's thread", args: arg(othersID, "resolve", "Accepted: fine."), wantErr: "thread " + othersID.String() + " isn't one read_threads lists"},
		{name: "a resolved thread that stands", args: arg(resolvedID, "stands", ""), wantErr: "thread " + resolvedID.String() + " is resolved"},
		{name: "an outcome that isn't one", args: arg(openID, "close", "Done."), wantErr: "outcome is resolve, reopen or stands"},
		{name: "arguments that aren't an object", args: `[]`, wantErr: "settle_thread takes an object of thread, outcome and body"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := earlier()
			kit, err := reviewer.New(a).Prepare(context.Background(), work())
			if err != nil {
				t.Fatal(err)
			}
			r := run(t, kit, "settle_thread", tt.args)
			if failedAs(t, r, tt.wantErr) && !strings.HasPrefix(r.out, tt.want) {
				t.Errorf("settle_thread = %q, want %q", r.out, tt.want)
			}
			if !slices.Equal(a.posted, tt.posted) || !slices.Equal(a.settled, tt.resolved) {
				t.Errorf("posted %v and settled %v, want %v and %v", a.posted, a.settled, tt.posted, tt.resolved)
			}
		})
	}
}

// TestSettleThreadAgain checks that a call run again after a restart, with its key, finds its own change and succeeds
// without posting again.
func TestSettleThreadAgain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		outcome  string
		id       uuid.UUID
		resolved *time.Time
	}{
		{outcome: "resolve", id: answeredID, resolved: &created},
		{outcome: "reopen", id: resolvedID},
	}
	for _, tt := range tests {
		t.Run(tt.outcome, func(t *testing.T) {
			t.Parallel()
			a := earlier()
			call := harness.Call{ID: "c", Name: "settle_thread", Key: uuid.Must(uuid.NewV7()).String(),
				Arguments: json.RawMessage(fmt.Sprintf(`{"thread":%q,"outcome":%q,"body":"Fixed in cccc: done."}`, tt.id, tt.outcome))}
			for range 2 {
				kit, err := reviewer.New(a).Prepare(context.Background(), work())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := kit.Tools[3].Run(context.Background(), call); err != nil {
					t.Fatalf("settle_thread: %v", err)
				}
				// The API's thread is then as the call left it, which the task run again reads.
				i := slices.IndexFunc(a.threads, func(th chats.Thread) bool { return th.ID == tt.id })
				a.threads[i].ResolvedAt = tt.resolved
			}
			if len(a.posted) != 1 || len(a.settled) != 2 {
				t.Errorf("posted %v and settled %v, want one message", a.posted, a.settled)
			}
		})
	}
}

// TestVerdictWaitsForThreads checks that a review is refused while an open thread of the reviewer's is unsettled, and
// taken once each is resolved or left standing.
func TestVerdictWaitsForThreads(t *testing.T) {
	t.Parallel()
	a := earlier()
	kit, err := reviewer.New(a).Prepare(context.Background(), work())
	if err != nil {
		t.Fatal(err)
	}
	failedAs(t, run(t, kit, "submit_review", `{"state":"approved"}`),
		"settle your open threads with settle_thread first, so your verdict counts what still stands: "+openID.String()+", "+answeredID.String())
	failedAs(t, run(t, kit, "settle_thread", fmt.Sprintf(`{"thread":%q,"outcome":"resolve","body":"Accepted: it stays."}`, answeredID)), "")
	failedAs(t, run(t, kit, "submit_review", `{"state":"approved"}`), "settle your open threads with settle_thread first, so your verdict counts what still stands: "+openID.String())
	failedAs(t, run(t, kit, "settle_thread", fmt.Sprintf(`{"thread":%q,"outcome":"stands"}`, openID)), "")
	failedAs(t, run(t, kit, "submit_review", `{"state":"changes_requested","body":"One thread still stands."}`), "")
	submittedOnce(t, a, true, &code.ReviewInput{State: code.ReviewChangesRequested, Body: "One thread still stands."})
}
