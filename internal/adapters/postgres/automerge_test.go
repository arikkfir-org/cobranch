package postgres

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/webhooks"
)

// newAutoMergeFixture is jobsFixture after Olivia's pushes into website of main at a, whose /cobranch.yaml requires
// annotation ci/build, and of feature at b on it, one commit ahead: feature stands Blocked until ci/build on b succeeds.
func newAutoMergeFixture(t *testing.T) *jobsFixture {
	t.Helper()
	f := newJobsFixture(t)
	ada := person("Ada Author", "ada@example.com")
	main := pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, ada))
	main.Requirements = []git.Requirements{{Branch: git.DefaultBranch, Annotations: []string{"ci/build"}}}
	main.MayMerge = true
	f.push(t, main)
	feature := pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}},
		commit(shaB, ada, shaA))
	feature.Facts, feature.MayMerge = []git.Facts{{Branch: "feature", Ahead: 1}}, true
	f.push(t, feature)
	return f
}

// pass has ci/build succeed on b, which feature stands Ready at then.
func (f *jobsFixture) pass(t *testing.T) {
	t.Helper()
	if _, err := f.c.SetAnnotation(context.Background(), f.olivia, f.website.ID, shaB,
		code.AnnotationInput{Name: "ci/build", Status: code.AnnotationSuccessful}); err != nil {
		t.Fatal(err)
	}
}

// queuedHead is the first letter of the head at which the auto-merge of website's live branch of name is queued, ""
// while it waits, and "off" while it is off.
func (f *jobsFixture) queuedHead(t *testing.T, name string) string {
	t.Helper()
	var head *string
	err := f.pool.QueryRow(context.Background(), `SELECT a.queued_head FROM auto_merges a JOIN branches b ON b.id = a.branch_id
		WHERE b.repo_id = $1 AND b.name = $2 AND b.archived_at IS NULL`, f.website.ID, name).Scan(&head)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "off"
	case err != nil:
		t.Fatal(err)
	case head == nil:
		return ""
	}
	return (*head)[:1]
}

// autoMergeEnded is why the auto-merge of website's live branch of name last went off, as Branch reads it.
func (f *jobsFixture) autoMergeEnded(t *testing.T, name string) *code.AutoMergeEnded {
	t.Helper()
	b, err := f.c.Branch(context.Background(), f.website.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	return b.AutoMergeEnded
}

// TestCodeStoreAutoMergeOnAndOff checks, step by step, that auto-merge turns on for whoever asks while it is off, that
// a change names the version it changes, and that turning it off says who did; each change records an event and audit
// rows that name who made it.
func TestCodeStoreAutoMergeOnAndOff(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	ctx := context.Background()
	olivia, maxim := auth.Principal{ID: f.olivia, DisplayName: "Olivia"}, auth.Principal{ID: f.max, DisplayName: "Max"}
	var version int64
	steps := []struct {
		name    string
		change  func() (code.AutoMergeAction, error)
		want    code.AutoMergeAction
		wantErr error
	}{
		{name: "on for Olivia", want: code.AutoMergeOn, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, olivia, "feature", 0, code.MethodMerge, &version)
		}},
		{name: "on again refused", wantErr: code.ErrAutoMergeChanged, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, maxim, "feature", 0, "", nil)
		}},
		{name: "a stale version refused", wantErr: code.ErrAutoMergeChanged, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, maxim, "feature", version+100, "", nil)
		}},
		{name: "taken over by Max", want: code.AutoMergeTakenOver, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, maxim, "feature", version, "", &version)
		}},
		{name: "changed by its holder", want: code.AutoMergeOn, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, maxim, "feature", code.AnyAutoMerge, code.MethodFastForward, &version)
		}},
		{name: "off at a stale version refused", wantErr: code.ErrAutoMergeChanged, change: func() (code.AutoMergeAction, error) {
			return code.AutoMergeOff, f.c.DisableAutoMerge(ctx, f.nia, f.website.ID, "feature", version-1)
		}},
		{name: "off by Nia", want: code.AutoMergeOff, change: func() (code.AutoMergeAction, error) {
			return code.AutoMergeOff, f.c.DisableAutoMerge(ctx, f.nia, f.website.ID, "feature", version)
		}},
		{name: "off again refused", wantErr: code.ErrAutoMergeOff, change: func() (code.AutoMergeAction, error) {
			return code.AutoMergeOff, f.c.DisableAutoMerge(ctx, f.nia, f.website.ID, "feature", code.AnyAutoMerge)
		}},
		{name: "no such branch", wantErr: repos.ErrNotFound, change: func() (code.AutoMergeAction, error) {
			return f.enable(ctx, olivia, "nothing", 0, "", nil)
		}},
	}
	for _, step := range steps {
		got, err := step.change()
		if !errors.Is(err, step.wantErr) || (err == nil && got != step.want) {
			t.Errorf("%s = %q, %v; want %q, %v", step.name, got, err, step.want, step.wantErr)
		}
	}
	f.checkTurnedOff(t)
}

// enable turns the auto-merge of website's branch of name on for actor, keeping its new version in version when not
// nil.
func (f *jobsFixture) enable(ctx context.Context, actor auth.Principal, name string, at int64, method code.MergeMethod,
	version *int64) (code.AutoMergeAction, error) {
	am, action, err := f.c.EnableAutoMerge(ctx, actor, f.website.ID, name, at, method)
	if err == nil && version != nil {
		if am.Version <= *version || am.Holder.ID != actor.ID || am.Since.IsZero() || am.Method != method {
			return action, errors.New("an auto-merge that is not the change's")
		}
		*version = am.Version
	}
	return action, err
}

// checkTurnedOff checks what TestCodeStoreAutoMergeOnAndOff left: feature's auto-merge off, turned off by Nia, and
// events and audit rows naming who made each change.
func (f *jobsFixture) checkTurnedOff(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if am, err := f.c.AutoMergeOf(ctx, f.website.ID, "feature"); err != nil || am != nil {
		t.Errorf("AutoMergeOf() = %+v, %v; want off", am, err)
	}
	ended := f.autoMergeEnded(t, "feature")
	if ended == nil || ended.Reason != code.AutoMergeTurnedOff || ended.By == nil || ended.By.ID != f.nia || ended.By.DisplayName == "" ||
		wrongUsername(t, f.pool, f.nia, ended.By.Username) {
		t.Errorf("AutoMergeEnded = %+v, want turned off by Nia", ended)
	}
	var actors []uuid.UUID
	rows, err := f.pool.Query(ctx, "SELECT actor_id FROM events WHERE kind = 'auto_merge.changed' AND subject_id = $1 ORDER BY seq", f.website.ID)
	if err != nil {
		t.Fatal(err)
	}
	actors, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if want := []uuid.UUID{f.olivia, f.max, f.max, f.nia}; err != nil || !slices.Equal(actors, want) {
		t.Errorf("auto_merge.changed events by %v, %v; want %v", actors, err, want)
	}
	var audited []string
	for _, r := range auditLog(t, f.pool, "auto_merges") {
		if r.Principal == nil {
			t.Errorf("audit row %s names nobody", r.Action)
			continue
		}
		audited = append(audited, r.Action)
	}
	if want := []string{"insert", "update", "update", "delete"}; !slices.Equal(audited, want) {
		t.Errorf("audit rows = %v, want %v", audited, want)
	}
}

// TestCodeStoreQueuesAutoMerges checks that a branch's merge is queued while it stands Ready with auto-merge on, at
// the head it stands Ready at, and dropped once it doesn't; that a Git server claims it for the merge queue, once, in
// a repository whose /cobranch.yaml sets no queue; and that a sweep queues again what stands Ready with none queued.
func TestCodeStoreQueuesAutoMerges(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	ctx := context.Background()
	olivia := auth.Principal{ID: f.olivia, DisplayName: "Olivia"}
	if _, err := f.enable(ctx, olivia, "feature", 0, "", nil); err != nil || f.queuedHead(t, "feature") != "" {
		t.Fatalf("on while Blocked = %v, queued at %q; want waiting", err, f.queuedHead(t, "feature"))
	}
	f.pass(t)
	if got := f.queuedHead(t, "feature"); got != "b" {
		t.Fatalf("queued at %q once Ready, want b", got)
	}
	front, claimed, err := f.c.ClaimQueueFront(ctx, time.Now().Add(time.Minute))
	if m := front.Merge; err != nil || !claimed || m.Branch != "feature" || m.Head != shaB || m.Holder.ID != f.olivia ||
		m.HolderEmail != "olivia@example.com" || m.OrgID != f.acme.ID || m.RepoID != f.website.ID || front.Number != 1 || front.Timeout != git.DefaultQueueTimeout {
		t.Fatalf("ClaimQueueFront() = %+v, %v, %v; want feature's at b, for Olivia, as candidate #1 with the default timeout", front, claimed, err)
	}
	if again, claimed, err := f.c.ClaimQueueFront(ctx, time.Now().Add(time.Minute)); err != nil || claimed {
		t.Errorf("ClaimQueueFront() while it is claimed = %+v, %v, %v; want none", again, claimed, err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE auto_merges SET queued_head = NULL, claimed_until = NULL"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		if n, err := f.c.RequeueAutoMerges(ctx); err != nil || n != want {
			t.Errorf("RequeueAutoMerges() = %d, %v; want %d", n, err, want)
		}
	}
	if got := f.queuedHead(t, "feature"); got != "b" {
		t.Errorf("queued at %q after the sweep, want b", got)
	}
	// A push by Olivia, who may merge, moves feature on: it stands Blocked at c, and its merge at b drops.
	p := pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: shaC}},
		commit(shaC, person("Ada Author", "ada@example.com"), shaB))
	p.Facts, p.MayMerge = []git.Facts{{Branch: "feature", Ahead: 2}}, true
	f.push(t, p)
	if got := f.queuedHead(t, "feature"); got != "" {
		t.Errorf("queued at %q once Blocked at c, want waiting", got)
	}
}

// TestOpenReviewCommentsHoldAutoMerge checks that a review's comment on a Ready branch with auto-merge on takes its
// merge out of the queue where main requires resolved threads, that resolving it queues the merge again without a
// push, and that opening it again drops it; and that none of it matters where main's file turns the requirement off.
func TestOpenReviewCommentsHoldAutoMerge(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		resolvedThreads bool
		wantCommented   string
		wantStatus      code.BranchStatus
	}{
		{name: "required", resolvedThreads: true, wantCommented: "", wantStatus: code.StatusBlocked},
		{name: "turned off", resolvedThreads: false, wantCommented: "b", wantStatus: code.StatusReady},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoMergeFixture(t)
			ctx := context.Background()
			if _, err := f.pool.Exec(ctx, "UPDATE merge_requirements SET resolved_threads = $1", tt.resolvedThreads); err != nil {
				t.Fatal(err)
			}
			if _, err := f.enable(ctx, auth.Principal{ID: f.olivia, DisplayName: "Olivia"}, "feature", 0, "", nil); err != nil {
				t.Fatal(err)
			}
			f.pass(t)
			if got := f.queuedHead(t, "feature"); got != "b" {
				t.Fatalf("queued at %q once Ready, want b", got)
			}
			// The review is of main's commit, not feature's head: its comment holds feature all the same.
			in := code.ReviewInput{State: code.ReviewNeutral, Branch: "feature", Comments: []code.ReviewComment{
				{Anchor: code.Anchor{SHA: shaA, Path: "README.md", StartLine: 1, EndLine: 1}, Body: "Typo"}}}
			if _, err := f.c.SubmitReview(ctx, f.olivia, f.website.ID, shaA, in); err != nil {
				t.Fatal(err)
			}
			b, err := f.c.Branch(ctx, f.website.ID, "feature")
			if err != nil || b.Status != tt.wantStatus || f.queuedHead(t, "feature") != tt.wantCommented {
				t.Fatalf("with an open comment: %s, %v, queued at %q; want %s, queued at %q", b.Status, err, f.queuedHead(t, "feature"), tt.wantStatus, tt.wantCommented)
			}
			wantOneOpenThread(t, b.Checks, tt.resolvedThreads)
			f.resolveThenReopen(t, tt.wantCommented)
		})
	}
}

// wantOneOpenThread checks that checks count one open review comment, unmet, where listed, and none otherwise.
func wantOneOpenThread(t *testing.T, checks []code.Check, listed bool) {
	t.Helper()
	i := slices.IndexFunc(checks, func(c code.Check) bool { return c.Kind == code.CheckThreads })
	if listed != (i >= 0) || (i >= 0 && (checks[i].Count != 1 || checks[i].Met)) {
		t.Errorf("checks = %+v, want one open thread counted only where required", checks)
	}
}

// resolveThenReopen resolves feature's one thread, opens it again and resolves it once more, checking that its
// auto-merge is queued at b while it is resolved and at wantOpen while it is open.
func (f *jobsFixture) resolveThenReopen(t *testing.T, wantOpen string) {
	t.Helper()
	ctx := context.Background()
	s := NewChatStore(f.pool)
	subj, err := s.Subject(ctx, f.website.ID, "feature")
	if err != nil {
		t.Fatal(err)
	}
	threads, _, err := s.Threads(ctx, subj, uuid.Nil, 10)
	if err != nil || len(threads) != 1 {
		t.Fatalf("Threads() = %+v, %v; want the comment's", threads, err)
	}
	for _, step := range []struct {
		resolved bool
		want     string
	}{{true, "b"}, {false, wantOpen}, {true, "b"}} {
		if _, err := s.Resolve(ctx, f.olivia, subj, threads[0].ID, chats.AnyVersion, step.resolved); err != nil {
			t.Fatal(err)
		}
		if got := f.queuedHead(t, "feature"); got != step.want {
			t.Errorf("resolved %v: queued at %q, want %q", step.resolved, got, step.want)
		}
	}
}

// TestCodeStoreEndsAutoMerge checks that a Git server's end of a claimed auto-merge turns it off for the holder, as a
// change of Cobranch's own, unless it changed since it was claimed.
func TestCodeStoreEndsAutoMerge(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	ctx := context.Background()
	if _, err := f.enable(ctx, auth.Principal{ID: f.olivia}, "feature", 0, "", nil); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	front, claimed, err := f.c.ClaimQueueFront(ctx, time.Now().Add(time.Minute))
	if err != nil || !claimed {
		t.Fatalf("ClaimQueueFront() = %v, %v", claimed, err)
	}
	m := front.Merge
	stale := m
	stale.Version++
	if err := f.c.EndAutoMerge(ctx, stale, code.AutoMergeRefused, "no"); err != nil || f.queuedHead(t, "feature") != "b" {
		t.Errorf("EndAutoMerge() of another version = %v, queued at %q; want it on, at b", err, f.queuedHead(t, "feature"))
	}
	if err := f.c.EndAutoMerge(ctx, m, code.AutoMergeRefused, "Merging would conflict"); err != nil {
		t.Fatal(err)
	}
	ended := f.autoMergeEnded(t, "feature")
	if f.queuedHead(t, "feature") != "off" || ended == nil || ended.Reason != code.AutoMergeRefused || ended.Head != shaB ||
		ended.Message != "Merging would conflict" || ended.By == nil || ended.By.ID != f.olivia {
		t.Errorf("after EndAutoMerge() feature's auto-merge is %q, ended %+v; want off, refused at b for Olivia", f.queuedHead(t, "feature"), ended)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'auto_merge.changed' AND actor_id = $1 AND details ->> 'reason' = 'refused'",
		auth.CobranchID); n != 1 {
		t.Errorf("%d auto_merge.changed events by Cobranch, want 1", n)
	}
}

// TestGitStoreEndsAutoMerges checks the pushes that turn a branch's auto-merge off as they apply, and why the branch
// says it went off.
func TestGitStoreEndsAutoMerges(t *testing.T) {
	t.Parallel()
	merge := func(f *jobsFixture, _ int64) git.Push {
		p := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
		p.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "feature", SHA: shaB}}}}
		p.MayMerge = true
		return p
	}
	onFeature := func(mayMerge bool) func(f *jobsFixture, _ int64) git.Push {
		return func(f *jobsFixture, _ int64) git.Push {
			p := pushOf(f.website.ID, f.nia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: shaC}},
				commit(shaC, person("Nia", "nia@example.com"), shaB))
			p.Facts, p.MayMerge = []git.Facts{{Branch: "feature", Ahead: 2}}, mayMerge
			return p
		}
	}
	tests := []struct {
		name string
		push func(f *jobsFixture, version int64) git.Push
		want *code.AutoMergeEnded // nil: still on
	}{
		{name: "merged by hand", push: merge, want: &code.AutoMergeEnded{Reason: code.AutoMergeMergedByHand, Head: shaB}},
		{name: "merged by its auto-merge", push: func(f *jobsFixture, version int64) git.Push {
			return autoMergePush(merge(f, version), version)
		}, want: &code.AutoMergeEnded{Reason: code.AutoMergeMerged, Head: shaB}},
		{name: "pushed by someone who may not merge", push: onFeature(false), want: &code.AutoMergeEnded{Reason: code.AutoMergePushed, Head: shaC}},
		{name: "pushed by someone who may merge", push: onFeature(true)},
		{name: "archived", push: func(f *jobsFixture, _ int64) git.Push {
			return pushOf(f.website.ID, f.nia, "", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: git.ZeroSHA}})
		}, want: &code.AutoMergeEnded{Reason: code.AutoMergeArchived, Head: shaB}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoMergeFixture(t)
			var version int64
			if _, err := f.enable(context.Background(), auth.Principal{ID: f.olivia}, "feature", 0, "", &version); err != nil {
				t.Fatal(err)
			}
			f.pass(t)
			p := tt.push(f, version)
			f.push(t, p)
			f.checkEnded(t, p.PusherID, tt.want)
		})
	}
}

// autoMergePush is p, a merge of feature at b into main, as the merge the auto-merge at version asked of Cobranch.
func autoMergePush(p git.Push, version int64) git.Push {
	p.Transport, p.AutoMergeVersion, p.MergeHead = git.TransportAPI, version, &git.Head{Branch: "feature", SHA: shaB}
	return p
}

// TestGitStoreRefusesStaleAutoMerges checks that the merge an auto-merge asked for records only while that auto-merge
// still waits for it: once it was taken over, turned off or no longer queued at that head while the merge was built,
// the push is refused, main stays where it was, and the change stands.
func TestGitStoreRefusesStaleAutoMerges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		change  func(t *testing.T, f *jobsFixture, version int64)
		wantOn  bool
		wantErr error
	}{
		{name: "taken over", wantOn: true, change: func(t *testing.T, f *jobsFixture, version int64) {
			if _, err := f.enable(context.Background(), auth.Principal{ID: f.max}, "feature", version, "", &version); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "turned off", change: func(t *testing.T, f *jobsFixture, version int64) {
			if err := f.c.DisableAutoMerge(context.Background(), f.nia, f.website.ID, "feature", version); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no longer queued at that head", wantOn: true, change: func(t *testing.T, f *jobsFixture, _ int64) {
			exec(context.Background(), t, f.pool, "UPDATE auto_merges SET queued_head = NULL")
		}},
		{name: "holder suspended", wantOn: true, wantErr: code.ErrAutoMergeHolderSuspended, change: func(t *testing.T, f *jobsFixture, _ int64) {
			exec(context.Background(), t, f.pool, "UPDATE principals SET suspended = true WHERE id = $1", f.olivia)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAutoMergeFixture(t)
			ctx := context.Background()
			var version int64
			if _, err := f.enable(ctx, auth.Principal{ID: f.olivia}, "feature", 0, "", &version); err != nil {
				t.Fatal(err)
			}
			f.pass(t)
			tt.change(t, f, version)
			p := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
			p.Brought, p.MayMerge = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "feature", SHA: shaB}}}}, true
			wantErr := cmp.Or(tt.wantErr, code.ErrAutoMergeChanged)
			if err := f.g.Record(ctx, autoMergePush(p, version)); !errors.Is(err, wantErr) {
				t.Fatalf("Record() = %v, want %v", err, wantErr)
			}
			main, err := f.c.Branch(ctx, f.website.ID, git.DefaultBranch)
			if err != nil || main.Head != shaA {
				t.Errorf("main = %s, %v; want it still at a", main.Head, err)
			}
			if on := f.queuedHead(t, "feature") != "off"; on != tt.wantOn {
				t.Errorf("feature's auto-merge on = %v, want %v", on, tt.wantOn)
			}
		})
	}
}

// checkEnded checks feature's auto-merge: on when want is nil, otherwise off for want's reason, at its head, by the
// pusher, whether feature is live or archived, which ArchivedBranchNamed then says too.
func (f *jobsFixture) checkEnded(t *testing.T, pusher uuid.UUID, want *code.AutoMergeEnded) {
	t.Helper()
	var ended *autoMergeEndedJSON
	var on, archived bool
	err := f.pool.QueryRow(context.Background(), `SELECT b.auto_merge_ended, a.branch_id IS NOT NULL, b.archived_at IS NOT NULL FROM branches b
		LEFT JOIN auto_merges a ON a.branch_id = b.id WHERE b.repo_id = $1 AND b.name = 'feature'`, f.website.ID).Scan(&ended, &on, &archived)
	if err != nil {
		t.Fatal(err)
	}
	if archived {
		b, err := f.c.ArchivedBranchNamed(context.Background(), f.website.ID, "feature")
		if err != nil || b.AutoMergeEnded == nil || b.AutoMergeEnded.Reason != want.Reason || b.AutoMergeEnded.By == nil {
			t.Errorf("ArchivedBranchNamed() = auto-merge ended %+v, %v; want %s", b.AutoMergeEnded, err, want.Reason)
		}
	}
	switch {
	case want == nil && (!on || ended != nil):
		t.Errorf("feature's auto-merge on = %v, ended %+v; want on", on, ended)
	case want != nil && (on || ended == nil || ended.Reason != want.Reason || ended.Head != want.Head || ended.By == nil || *ended.By != pusher):
		t.Errorf("feature's auto-merge on = %v, ended %+v; want off, %s at %s by %s", on, ended, want.Reason, want.Head[:1], pusher)
	}
}

// TestVisitorsReadNoAutoMerges checks that a visitor reads a public repository's branches without their auto-merges,
// which the table that keeps them, closed to visitors, would refuse, while a member reads them.
func TestVisitorsReadNoAutoMerges(t *testing.T) {
	t.Parallel()
	f := newVisitorsFixture(t)
	f.exec(t, `INSERT INTO auto_merges (branch_id, org_id, repo_id, principal_id)
		SELECT b.id, b.org_id, b.repo_id, (SELECT id FROM principals WHERE kind = 'user' ORDER BY id LIMIT 1)
		FROM branches b WHERE b.repo_id = $1 AND b.name = 'loose'`, f.ledger)
	store := NewCodeStore(f.pool)
	for _, tt := range []struct {
		name   string
		ctx    context.Context
		wantOn bool
	}{
		{name: "a visitor", ctx: auth.AsVisitor(context.Background())},
		{name: "a member", ctx: context.Background(), wantOn: true},
	} {
		b, err := store.Branch(tt.ctx, f.ledger, "loose")
		if err != nil || (b.AutoMerge != nil) != tt.wantOn {
			t.Errorf("%s's Branch() = auto-merge %+v, %v; want on = %v", tt.name, b.AutoMerge, err, tt.wantOn)
		}
	}
}

// TestWebhooksQueueAutoMergeChanges checks that each change of an auto-merge reaches the webhooks that want
// auto_merge.changed, with what happened, the branch, and the auto-merge's holder, method and why it went off, and no
// other webhook.
func TestWebhooksQueueAutoMergeChanges(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	org := createWebhook(t, store, f.olivia, f.acme.ID, uuid.Nil, "", webhooks.KindAutoMergeChanged)
	website := createWebhook(t, store, f.olivia, f.acme.ID, f.website.ID, "", webhooks.KindPush)
	var version int64
	if _, err := f.enable(ctx, auth.Principal{ID: f.olivia}, "feature", 0, code.MethodMerge, &version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.enable(context.Background(), auth.Principal{ID: f.max}, "feature", version, code.MethodFastForward, &version); err != nil {
		t.Fatal(err)
	}
	if err := f.c.DisableAutoMerge(context.Background(), f.nia, f.website.ID, "feature", version); err != nil {
		t.Fatal(err)
	}

	got, events := deliveriesQueued(t, store, org.ID, website.ID)
	kind := queued{org.ID, webhooks.KindAutoMergeChanged}
	if want := []queued{kind, kind, kind}; !slices.Equal(got, want) {
		t.Fatalf("deliveries queued = %v, want %v", got, want)
	}
	want := []struct {
		actor, action, holder, method, reason string
	}{
		{f.olivia.String(), "on", f.olivia.String(), "merge", ""},
		{f.max.String(), "taken_over", f.max.String(), "fast_forward", ""},
		{f.nia.String(), "off", f.max.String(), "fast_forward", "turned_off"},
	}
	for i, w := range want {
		e := events[i]
		actor, _ := e["actor"].(map[string]any)
		branch, _ := e["branch"].(map[string]any)
		am, _ := e["autoMerge"].(map[string]any)
		holder, _ := am["holder"].(map[string]any)
		method, _ := am["method"].(string)
		reason, _ := am["reason"].(string)
		if actor["id"] != w.actor || e["action"] != w.action || branch["name"] != "feature" || branch["id"] == nil ||
			holder["id"] != w.holder || method != w.method || reason != w.reason {
			t.Errorf("event %d = %v, want %+v", i, e, w)
		}
	}
}

// TestDeletedHolderEndsAutoMerge checks that deleting the principal that holds an auto-merge, such as an agent, turns
// it off as holder_cannot_merge, which the branch says, with event auto_merge.changed, rather than letting it go with
// its holder unsaid.
func TestDeletedHolderEndsAutoMerge(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	ctx := context.Background()
	builder := uuid.New()
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Builder', $2)", builder, f.acme.ID)
	if _, err := f.enable(ctx, auth.Principal{ID: builder, DisplayName: "Builder"}, "feature", 0, code.MethodMerge, nil); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, "DELETE FROM principals WHERE id = $1", builder)
	if on := f.queuedHead(t, "feature"); on != "off" {
		t.Errorf("feature's auto-merge = %q, want off", on)
	}
	ended := f.autoMergeEnded(t, "feature")
	if ended == nil || ended.Reason != code.AutoMergeHolderCannotMerge || ended.Message != "Builder is gone" || ended.Head != shaB || ended.By != nil {
		t.Errorf("feature's auto-merge ended %+v, want holder_cannot_merge at b: Builder is gone", ended)
	}
	var details map[string]any
	err := f.pool.QueryRow(ctx, `SELECT details FROM events WHERE kind = 'auto_merge.changed' AND details ->> 'action' = 'off'
		AND subject_id = $1`, f.website.ID).Scan(&details)
	if err != nil || details["holder"] != builder.String() || details["method"] != string(code.MethodMerge) ||
		details["reason"] != string(code.AutoMergeHolderCannotMerge) {
		t.Errorf("the event = %v, %v; want Builder's auto-merge by merge off, holder_cannot_merge", details, err)
	}
}

// TestClaimSkipsDeletingAutoMerges checks that no Git server claims the queued merge of a branch whose organization or
// repository is being deleted, whose work ends at once.
func TestClaimSkipsDeletingAutoMerges(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"organizations", "repositories"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			f := newAutoMergeFixture(t)
			if _, err := f.enable(context.Background(), auth.Principal{ID: f.olivia}, "feature", 0, "", nil); err != nil {
				t.Fatal(err)
			}
			f.pass(t)
			id := map[string]uuid.UUID{"organizations": f.acme.ID, "repositories": f.website.ID}[table]
			exec(context.Background(), t, f.pool, "UPDATE "+table+" SET deleting_at = now() WHERE id = $1", id)
			if m, claimed, err := f.c.ClaimQueueFront(context.Background(), time.Now().Add(time.Minute)); err != nil || claimed {
				t.Errorf("ClaimQueueFront() while deleting = %+v, %v, %v; want none", m, claimed, err)
			}
		})
	}
}

// TestOrgDeletionEndsAutoMerges checks that deleting an organization ends its branches' auto-merges at once, so a merge
// a Git server claimed before and records after doesn't land.
func TestOrgDeletionEndsAutoMerges(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	var version int64
	if _, err := f.enable(context.Background(), auth.Principal{ID: f.olivia}, "feature", 0, "", &version); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	if err := NewOrgStore(f.pool).Delete(context.Background(), f.olivia, f.acme.ID, orgs.AnyVersion, time.Now()); err != nil {
		t.Fatal(err)
	}
	if on := f.queuedHead(t, "feature"); on != "off" {
		t.Errorf("feature's auto-merge = %q once its organization is deleting, want off", on)
	}
	p := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
	p.Brought, p.MayMerge = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "feature", SHA: shaB}}}}, true
	if err := f.g.Record(context.Background(), autoMergePush(p, version)); !errors.Is(err, code.ErrAutoMergeChanged) {
		t.Errorf("Record() of the claimed merge = %v, want %v", err, code.ErrAutoMergeChanged)
	}
}

// TestQueueChangesAreEvents checks that a branch that joins the merge queue, and one that leaves it with its auto-merge
// still on, each record event auto_merge.changed by Cobranch, which webhooks get with the head; and that an auto-merge that goes off says only that.
func TestQueueChangesAreEvents(t *testing.T) {
	t.Parallel()
	f := newAutoMergeFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	hook := createWebhook(t, store, f.olivia, f.acme.ID, uuid.Nil, "", webhooks.KindAutoMergeChanged)
	var version int64
	if _, err := f.enable(ctx, auth.Principal{ID: f.olivia}, "feature", 0, "", &version); err != nil {
		t.Fatal(err)
	}
	f.pass(t)
	p := pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaB, New: shaC}},
		commit(shaC, person("Ada Author", "ada@example.com"), shaB))
	p.Facts, p.MayMerge = []git.Facts{{Branch: "feature", Ahead: 2}}, true
	f.push(t, p)
	if err := f.c.DisableAutoMerge(ctx, f.olivia, f.website.ID, "feature", code.AnyAutoMerge); err != nil {
		t.Fatal(err)
	}

	_, events := deliveriesQueued(t, store, hook.ID)
	want := []struct {
		actor  uuid.UUID
		action code.AutoMergeAction
		head   string
	}{
		{f.olivia, code.AutoMergeOn, ""},
		{auth.CobranchID, code.AutoMergeQueued, shaB},
		{auth.CobranchID, code.AutoMergeUnqueued, shaB},
		{f.olivia, code.AutoMergeOff, ""},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %d of them", events, len(want))
	}
	for i, w := range want {
		e := events[i]
		actor, _ := e["actor"].(map[string]any)
		branch, _ := e["branch"].(map[string]any)
		am, _ := e["autoMerge"].(map[string]any)
		holder, _ := am["holder"].(map[string]any)
		head, _ := am["head"].(string)
		if actor["id"] != w.actor.String() || e["action"] != string(w.action) || branch["name"] != "feature" ||
			holder["id"] != f.olivia.String() || head != w.head {
			t.Errorf("event %d = %v, want %+v", i, e, w)
		}
	}
}
