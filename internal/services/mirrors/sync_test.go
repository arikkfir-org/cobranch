package mirrors_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/secrets"
)

func sha(letter string) string { return strings.Repeat(letter, 40) }

func TestPlan(t *testing.T) {
	wanted := []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}, {Name: "refs/heads/cobranch/settings", SHA: sha("b")}, {Name: "refs/tags/v1", SHA: sha("c")}}
	tests := []struct {
		name     string
		remote   []git.Ref
		reserved []string
		want     []mirrors.Command
	}{
		{name: "an empty remote gets every ref", want: []mirrors.Command{
			{Ref: "refs/heads/cobranch/settings", Old: git.ZeroSHA, New: sha("b")}, {Ref: "refs/heads/main", Old: git.ZeroSHA, New: sha("a")},
			{Ref: "refs/tags/v1", Old: git.ZeroSHA, New: sha("c")}}},
		{name: "an equal remote gets nothing", remote: wanted},
		{name: "a remote behind, with a branch, a tag and notes of its own, and its host's refs", reserved: []string{"refs/pull/"}, remote: []git.Ref{
			{Name: "refs/heads/main", SHA: sha("d")}, {Name: "refs/heads/cobranch/settings", SHA: sha("b")}, {Name: "refs/heads/stray", SHA: sha("e")},
			{Name: "refs/tags/v0", SHA: sha("f")}, {Name: "refs/pull/1/head", SHA: sha("e")}, {Name: "refs/notes/commits", SHA: sha("e")}},
			want: []mirrors.Command{{Ref: "refs/heads/main", Old: sha("d"), New: sha("a")}, {Ref: "refs/heads/stray", Old: sha("e"), New: git.ZeroSHA},
				{Ref: "refs/notes/commits", Old: sha("e"), New: git.ZeroSHA},
				{Ref: "refs/tags/v0", Old: sha("f"), New: git.ZeroSHA}, {Ref: "refs/tags/v1", Old: git.ZeroSHA, New: sha("c")}}},
		{name: "a remote whose host reserves nothing keeps no ref of its own", remote: append([]git.Ref{{Name: "refs/pull/1/head", SHA: sha("e")}}, wanted...),
			want: []mirrors.Command{{Ref: "refs/pull/1/head", Old: sha("e"), New: git.ZeroSHA}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mirrors.Plan(wanted, tt.remote, tt.reserved); fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("Plan() = %v, want %v", got, tt.want)
			}
		})
	}
}

// syncFixture is a Syncer over fakes: one claimable mirror, its repository's snapshot, its secret and its remote.
type syncFixture struct {
	claimed *mirrors.Claimed
	// finished is what Finish recorded; held is what it answers.
	finished []mirrors.Outcome
	held     bool
	storeErr error

	snapshot    git.Snapshot
	snapshotErr error
	receiveErr  error

	// remote is what the remote holds; listErr and pushErr fail its calls; keeps says a push changes nothing.
	remote           []git.Ref
	listErr, pushErr error
	keeps            bool
	// afterPush, when set, is what the remote holds once a push was tried, whatever came of it.
	afterPush []git.Ref
	pushed    [][]mirrors.Command
	target    mirrors.Target
	// pushedOnto is what the last push was told the remote held; slowPush has a push run until its sync's time is up.
	pushedOnto map[string]string
	slowPush   bool
	// finishedLate says Finish was called with its context done.
	finishedLate bool
}

func (f *syncFixture) Claim(context.Context, time.Duration) (mirrors.Claimed, bool, error) {
	if f.storeErr != nil || f.claimed == nil {
		return mirrors.Claimed{}, false, f.storeErr
	}
	c := *f.claimed
	f.claimed = nil
	return c, true, nil
}

func (f *syncFixture) Finish(ctx context.Context, _ mirrors.Claimed, o mirrors.Outcome) (bool, error) {
	f.finished, f.finishedLate = append(f.finished, o), ctx.Err() != nil
	return f.held, nil
}

func (f *syncFixture) Snapshot(context.Context, uuid.UUID) (git.Snapshot, error) {
	return f.snapshot, f.snapshotErr
}

func (f *syncFixture) Receive(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error) {
	if f.receiveErr != nil {
		return nil, f.receiveErr
	}
	return map[uuid.UUID]secrets.Received{ids[0]: {Value: []byte("token")}}, nil
}

func (f *syncFixture) List(_ context.Context, t mirrors.Target) ([]git.Ref, error) {
	f.target = t
	return f.remote, f.listErr
}

func (f *syncFixture) Push(ctx context.Context, _ mirrors.Target, _ uuid.UUID, snapshot git.Snapshot, commands []mirrors.Command, remoteRefs map[string]string) error {
	f.pushed, f.pushedOnto = append(f.pushed, commands), remoteRefs
	if f.slowPush {
		<-ctx.Done()
		return fmt.Errorf("pushing a step of the history: %w", ctx.Err())
	}
	if f.afterPush != nil {
		f.remote = f.afterPush
		return f.pushErr
	}
	if f.pushErr == nil && !f.keeps {
		f.remote = snapshot.Refs
	}
	return f.pushErr
}

// syncCase is a mirror that is due, and what comes of its sync.
type syncCase struct {
	name string
	set  func(*syncFixture)
	want mirrors.Outcome
	// wantRetry is how long the mirror waits for its next sync; wantAtOnce says it waits no time, and neither that
	// it isn't due again.
	wantRetry  time.Duration
	wantAtOnce bool
	wantPush   bool
}

func syncCases() []syncCase {
	main := []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}
	movesMain := []mirrors.Command{{Ref: "refs/heads/main", Old: sha("b"), New: sha("a")}}
	notEmpty := "The remote already holds refs that the first sync would move or delete: confirm its plan, or aim the mirror at an empty repository."
	return []syncCase{
		{name: "a first sync onto an empty remote", want: mirrors.Outcome{Synced: true, Checked: true}, wantPush: true},
		{name: "a first sync onto a remote that holds the same", set: func(f *syncFixture) { f.remote = main },
			want: mirrors.Outcome{Synced: true, Checked: true}},
		{name: "a first sync onto a remote that holds something else waits for its plan to be confirmed", set: func(f *syncFixture) {
			f.remote = []git.Ref{{Name: "refs/heads/main", SHA: sha("b")}}
		}, want: mirrors.Outcome{Checked: true, Waiting: true, Plan: movesMain, Reason: notEmpty}},
		{name: "a first sync carries out the plan someone confirmed", set: func(f *syncFixture) {
			f.remote, f.claimed.ConfirmedPlanID = []git.Ref{{Name: "refs/heads/main", SHA: sha("b")}}, mirrors.PlanID(movesMain)
		}, want: mirrors.Outcome{Synced: true, Checked: true}, wantPush: true},
		{name: "a first sync waits again when the remote moved since its plan was confirmed", set: func(f *syncFixture) {
			f.remote, f.claimed.ConfirmedPlanID = []git.Ref{{Name: "refs/heads/main", SHA: sha("c")}}, mirrors.PlanID(movesMain)
		}, want: mirrors.Outcome{Checked: true, Waiting: true, Plan: []mirrors.Command{{Ref: "refs/heads/main", Old: sha("c"), New: sha("a")}}, Reason: notEmpty}},
		{name: "a first sync onto a remote that holds only the step ref a failed sync left deletes it", set: func(f *syncFixture) {
			f.remote = []git.Ref{{Name: mirrors.StepRef, SHA: sha("e")}}
		}, want: mirrors.Outcome{Synced: true, Checked: true}, wantPush: true},
		{name: "a later sync writes over what the remote holds", set: func(f *syncFixture) {
			f.claimed.SyncedGeneration, f.remote = 3, []git.Ref{{Name: "refs/heads/main", SHA: sha("b")}, {Name: "refs/heads/stray", SHA: sha("c")}}
		}, want: mirrors.Outcome{Synced: true, Checked: true}, wantPush: true},
		{name: "without a secret", set: func(f *syncFixture) { f.claimed.SecretID = uuid.Nil },
			want: mirrors.Outcome{Reason: "The mirror's secret was deleted: give it another."}, wantRetry: time.Hour},
		{name: "with a secret it may not read", set: func(f *syncFixture) { f.receiveErr = &secrets.RefusedError{} },
			want:      mirrors.Outcome{Reason: "The mirror may not read its secret: someone who may grant secrets grants it Secret reader on it."},
			wantRetry: time.Hour},
		{name: "a remote that refuses the listing, at its third failure", set: func(f *syncFixture) {
			f.claimed.Attempts, f.listErr = 2, &mirrors.RemoteError{Message: "The remote refused the mirror's credential."}
		}, want: mirrors.Outcome{Reason: "The remote refused the mirror's credential."}, wantRetry: 4 * time.Minute},
		{name: "a remote that moved under the push is synced again at once", set: func(f *syncFixture) {
			f.pushErr = &mirrors.RemoteError{Message: "The remote's refs moved while the mirror synced.", Moved: true}
		}, want: mirrors.Outcome{Checked: true, Reason: "The remote's refs moved while the mirror synced."}, wantPush: true, wantAtOnce: true},
		{name: "a remote that takes the push and holds something else", set: func(f *syncFixture) { f.keeps = true },
			want: mirrors.Outcome{Checked: true, Reason: "The remote doesn't hold what was pushed to it."}, wantPush: true, wantAtOnce: true},
		{name: "a repository that can't be read fails without saying why", set: func(f *syncFixture) { f.snapshotErr = errors.New("the bucket is down") },
			want: mirrors.Outcome{Reason: "The sync failed inside Cobranch; its operator's logs say why."}, wantRetry: time.Minute},
		{name: "failures never wait longer than the longest wait", set: func(f *syncFixture) {
			f.claimed.Attempts, f.listErr = 40, &mirrors.RemoteError{Message: "The remote's host has no address."}
		}, want: mirrors.Outcome{Reason: "The remote's host has no address."}, wantRetry: time.Hour},
	}
}

// assertRetry fails t unless a sync that started at before is due again at dueAt as tt wants: after its wait, at
// once, or never.
func assertRetry(t *testing.T, tt syncCase, before, dueAt time.Time) {
	t.Helper()
	switch wait := dueAt.Sub(before); {
	case tt.wantRetry > 0 && (wait < tt.wantRetry || wait > tt.wantRetry+time.Minute):
		t.Errorf("the sync is due again after %s, want %s", wait, tt.wantRetry)
	case tt.wantAtOnce && (dueAt.IsZero() || wait > time.Minute):
		t.Errorf("the sync is due again at %s, want at once", dueAt)
	case tt.want.Synced && (wait < 9*time.Minute || wait > 12*time.Minute):
		t.Errorf("the mirror's next check is due after %s, want the reconcile interval of ten minutes, a tenth more or less", wait)
	case tt.wantRetry == 0 && !tt.wantAtOnce && !tt.want.Synced && !dueAt.IsZero():
		t.Errorf("the sync is due again at %s, want it left until someone changes the mirror", dueAt)
	}
}

func TestSyncerProcess(t *testing.T) {
	for _, tt := range syncCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := &syncFixture{held: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}},
				claimed: &mirrors.Claimed{Generation: 4, Mirror: mirrors.Mirror{ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(), SecretID: uuid.New(),
					URL: "https://git.example.com/w.git", Username: "git", CACertificate: "ca"}}}
			if tt.set != nil {
				tt.set(f)
			}
			listed := make(map[string]string, len(f.remote))
			for _, ref := range f.remote {
				listed[ref.Name] = ref.SHA
			}
			syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour,
				ReconcileInterval: 10 * time.Minute})
			before := time.Now()
			processed, err := syncer.Process(t.Context())
			if err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			got := f.finished[0]
			dueAt := got.DueAt
			got.DueAt, got.StartedAt, got.Pushed, got.RemoteRefs = time.Time{}, time.Time{}, nil, nil
			if !reflect.DeepEqual(got, tt.want) || (len(f.pushed) > 0) != tt.wantPush {
				t.Errorf("the sync ended %+v after pushes %v, want %+v", got, f.pushed, tt.want)
			}
			assertRetry(t, tt, before, dueAt)
			f.assertReached(t, got.Checked, listed)
		})
	}
}

// assertReached fails t unless a sync that checked the remote reached it as its mirror says, and a push was told the
// remote held what it listed.
func (f *syncFixture) assertReached(t *testing.T, checked bool, listed map[string]string) {
	t.Helper()
	if len(f.pushed) > 0 && !reflect.DeepEqual(f.pushedOnto, listed) {
		t.Errorf("the push was told the remote holds %v, want %v", f.pushedOnto, listed)
	}
	if checked && (f.target.URL != "https://git.example.com/w.git" || string(f.target.Credential) != "token" || f.target.CACertificate != "ca" ||
		f.target.Limits != (mirrors.Limits{})) {
		t.Errorf("the remote was reached as %+v", f.target)
	}
}

// TestSyncerProcessOutlastsLease syncs a mirror whose push would outlast the worker's lease on it: the sync stops
// before the lease ends, so no other worker claims the mirror while it pushes, and is due again at once, to carry on.
func TestSyncerProcessOutlastsLease(t *testing.T) {
	f := &syncFixture{held: true, slowPush: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}},
		claimed: &mirrors.Claimed{Generation: 4, Mirror: mirrors.Mirror{ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(), SecretID: uuid.New(),
			URL: "https://git.example.com/w.git"}}}
	lease := 200 * time.Millisecond
	syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{Lease: lease, RetryMin: time.Minute, RetryMax: time.Hour, ReconcileInterval: 10 * time.Minute})
	started := time.Now()
	processed, err := syncer.Process(t.Context())
	took := time.Since(started)
	if err != nil || !processed || len(f.finished) != 1 {
		t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
	}
	got := f.finished[0]
	switch {
	case took >= lease:
		t.Errorf("the sync took %s, outlasting its lease of %s", took, lease)
	case f.finishedLate:
		t.Error("the sync was recorded under the context its time ran out on")
	case got.Synced || !got.Checked || got.Reason != "The push takes longer than one sync: the next sync carries on from what this one sent.":
		t.Errorf("the sync ended %+v, want a reason that the next sync carries on", got)
	case got.DueAt.After(time.Now()):
		t.Errorf("the mirror is due again at %s, want at once", got.DueAt)
	}
}

func TestSyncerProcessNothingDue(t *testing.T) {
	f := &syncFixture{}
	syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{})
	if processed, err := syncer.Process(t.Context()); processed || err != nil {
		t.Errorf("Process() with nothing due = %v, %v", processed, err)
	}
	f.storeErr = errors.New("the database is down")
	if processed, err := syncer.Process(t.Context()); processed || err == nil {
		t.Errorf("Process() without a database = %v, %v", processed, err)
	}
}

func TestFindDrift(t *testing.T) {
	left := map[string]string{"refs/heads/main": sha("a"), "refs/heads/next": sha("b"), "refs/tags/v1": sha("c")}
	tests := []struct {
		name                 string
		left, remote, wanted map[string]string
		want                 []mirrors.Drift
	}{
		{name: "a remote no sync has left anything on", remote: left, wanted: left},
		{name: "a remote as the last sync left it", left: left, remote: left, wanted: left},
		{name: "a remote behind its repository, as the last sync left it", left: left, remote: left,
			wanted: map[string]string{"refs/heads/main": sha("d"), "refs/heads/new": sha("e")}},
		{name: "a ref moved, one created and one deleted by someone else", left: left, wanted: left,
			remote: map[string]string{"refs/heads/main": sha("f"), "refs/heads/next": sha("b"), "refs/heads/stray": sha("e")},
			want: []mirrors.Drift{{Ref: "refs/heads/main", Expected: sha("a"), Found: sha("f")}, {Ref: "refs/heads/stray", Expected: git.ZeroSHA, Found: sha("e")},
				{Ref: "refs/tags/v1", Expected: sha("c"), Found: git.ZeroSHA}}},
		{name: "the step ref a failed sync left is the mirror's own", left: left, wanted: left,
			remote: map[string]string{"refs/heads/main": sha("a"), "refs/heads/next": sha("b"), "refs/tags/v1": sha("c"), mirrors.StepRef: sha("e")}},
		{name: "a ref already where the repository has it, and one both deleted", left: left,
			remote: map[string]string{"refs/heads/main": sha("d"), "refs/heads/next": sha("b")},
			wanted: map[string]string{"refs/heads/main": sha("d"), "refs/heads/next": sha("b")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mirrors.FindDrift(tt.left, tt.remote, tt.wanted); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("FindDrift() = %v, want %v", got, tt.want)
			}
		})
	}
}

// driftCase is a mirror whose remote someone else wrote to since its last sync, and what comes of its next.
type driftCase struct {
	name string
	set  func(*syncFixture)
	// want is how the sync ends; wantRemoteRefs what it says the remote holds, nil for no news.
	want           mirrors.Outcome
	wantRemoteRefs map[string]string
}

func driftCases() []driftCase {
	main, stray := "refs/heads/main", "refs/heads/stray"
	left := map[string]string{main: sha("a")}
	drift := []mirrors.Drift{{Ref: main, Expected: sha("a"), Found: sha("f")}, {Ref: stray, Expected: git.ZeroSHA, Found: sha("e")}}
	repair := []mirrors.Command{{Ref: main, Old: sha("f"), New: sha("a")}, {Ref: stray, Old: sha("e"), New: git.ZeroSHA}}
	return []driftCase{
		{name: "a check that finds the remote as it was left pushes nothing and has no news",
			set:  func(f *syncFixture) { f.remote = f.snapshot.Refs },
			want: mirrors.Outcome{Synced: true, Checked: true}},
		{name: "a mirror that repairs puts the remote back as it was left and records what it found",
			want: mirrors.Outcome{Synced: true, Checked: true, Pushed: repair, Drift: drift}},
		{name: "a mirror that pauses on drift waits with its plan, and keeps what its last sync left",
			set: func(f *syncFixture) { f.claimed.OnDrift = mirrors.OnDriftPause },
			want: mirrors.Outcome{Checked: true, Waiting: true, Plan: repair, Drift: drift,
				Reason: "Someone else wrote to the remote, and the mirror pauses on drift: confirm its plan to put the remote back."}},
		{name: "a mirror that pauses on drift waits again when another plan was confirmed", set: func(f *syncFixture) {
			f.claimed.OnDrift, f.claimed.ConfirmedPlanID = mirrors.OnDriftPause, mirrors.PlanID(repair[:1])
		}, want: mirrors.Outcome{Checked: true, Waiting: true, Plan: repair, Drift: drift,
			Reason: "Someone else wrote to the remote, and the mirror pauses on drift: confirm its plan to put the remote back."}},
		{name: "a mirror that pauses on drift repairs once its plan is confirmed", set: func(f *syncFixture) {
			f.claimed.OnDrift, f.claimed.ConfirmedPlanID = mirrors.OnDriftPause, mirrors.PlanID(repair)
		}, want: mirrors.Outcome{Synced: true, Checked: true, Pushed: repair, Drift: drift}},
		{name: "a mirror that pauses on drift follows its repository when nobody else wrote", set: func(f *syncFixture) {
			f.claimed.OnDrift, f.remote, f.claimed.RemoteRefs = mirrors.OnDriftPause, []git.Ref{{Name: main, SHA: sha("b")}}, map[string]string{main: sha("b")}
		}, want: mirrors.Outcome{Synced: true, Checked: true, Pushed: []mirrors.Command{{Ref: main, Old: sha("b"), New: sha("a")}}}, wantRemoteRefs: left},
		{name: "the step ref a failed sync left is deleted, never drift, even by a mirror that pauses on drift", set: func(f *syncFixture) {
			f.claimed.OnDrift, f.remote = mirrors.OnDriftPause, []git.Ref{{Name: main, SHA: sha("a")}, {Name: mirrors.StepRef, SHA: sha("e")}}
		}, want: mirrors.Outcome{Synced: true, Checked: true, Pushed: []mirrors.Command{{Ref: mirrors.StepRef, Old: sha("e"), New: git.ZeroSHA}}}},
		{name: "a repair the remote refuses keeps the drift, so the next sync doesn't find it again",
			set:            func(f *syncFixture) { f.pushErr = &mirrors.RemoteError{Message: "The remote refused the push."} },
			want:           mirrors.Outcome{Checked: true, Reason: "The remote refused the push.", Drift: drift},
			wantRemoteRefs: map[string]string{main: sha("f"), stray: sha("e")}},
		{name: "a push that failed halfway leaves what it wrote as the mirror's own", set: func(f *syncFixture) {
			f.remote, f.claimed.RemoteRefs = []git.Ref{{Name: main, SHA: sha("b")}, {Name: stray, SHA: sha("e")}}, map[string]string{main: sha("b"), stray: sha("e")}
			f.pushErr, f.afterPush = &mirrors.RemoteError{Message: "The remote hung up."}, []git.Ref{{Name: main, SHA: sha("a")}, {Name: stray, SHA: sha("e")}}
		}, want: mirrors.Outcome{Checked: true, Reason: "The remote hung up."}, wantRemoteRefs: map[string]string{main: sha("a"), stray: sha("e")}},
		{name: "what someone else writes during a push isn't taken for the mirror's own", set: func(f *syncFixture) {
			f.remote, f.claimed.RemoteRefs = []git.Ref{{Name: main, SHA: sha("b")}}, map[string]string{main: sha("b")}
			f.pushErr, f.afterPush = &mirrors.RemoteError{Message: "The remote's refs moved while the mirror synced.", Moved: true}, []git.Ref{{Name: main, SHA: sha("f")}}
		}, want: mirrors.Outcome{Checked: true, Reason: "The remote's refs moved while the mirror synced."}},
	}
}

// TestSyncerDrift syncs a mirror whose remote someone else wrote to since its last sync.
func TestSyncerDrift(t *testing.T) {
	left := map[string]string{"refs/heads/main": sha("a")}
	foreign := []git.Ref{{Name: "refs/heads/main", SHA: sha("f")}, {Name: "refs/heads/stray", SHA: sha("e")}}
	for _, tt := range driftCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := &syncFixture{held: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}}, remote: foreign,
				claimed: &mirrors.Claimed{Generation: 5, SyncedGeneration: 4, RemoteRefs: left, Mirror: mirrors.Mirror{ID: uuid.New(), RepoID: uuid.New(),
					PrincipalID: uuid.New(), SecretID: uuid.New(), URL: "https://git.example.com/w.git", OnDrift: mirrors.OnDriftRepair,
					SyncedAt: time.Now().Add(-time.Hour)}}}
			if tt.set != nil {
				tt.set(f)
			}
			syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour,
				ReconcileInterval: 10 * time.Minute})
			if processed, err := syncer.Process(t.Context()); err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			got := f.finished[0]
			if !reflect.DeepEqual(got.RemoteRefs, tt.wantRemoteRefs) {
				t.Errorf("the sync says the remote holds %v, want %v", got.RemoteRefs, tt.wantRemoteRefs)
			}
			got.DueAt, got.StartedAt, got.RemoteRefs = time.Time{}, time.Time{}, nil
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("the sync ended %+v, want %+v", got, tt.want)
			}
		})
	}
}
