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
	pushed           [][]mirrors.Command
	target           mirrors.Target
}

func (f *syncFixture) Claim(context.Context, time.Duration) (mirrors.Claimed, bool, error) {
	if f.storeErr != nil || f.claimed == nil {
		return mirrors.Claimed{}, false, f.storeErr
	}
	c := *f.claimed
	f.claimed = nil
	return c, true, nil
}

func (f *syncFixture) Finish(_ context.Context, _ mirrors.Claimed, o mirrors.Outcome) (bool, error) {
	f.finished = append(f.finished, o)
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

func (f *syncFixture) Push(_ context.Context, _ mirrors.Target, _ uuid.UUID, snapshot git.Snapshot, commands []mirrors.Command) error {
	f.pushed = append(f.pushed, commands)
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
	notEmpty := "The remote already holds branches or tags that the first sync would move or delete: confirm its plan, or aim the mirror at an empty repository."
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
			f.pushErr = &mirrors.RemoteError{Message: "The remote's branches or tags moved while the mirror synced.", Moved: true}
		}, want: mirrors.Outcome{Checked: true, Reason: "The remote's branches or tags moved while the mirror synced."}, wantPush: true, wantAtOnce: true},
		{name: "a remote that takes the push and holds something else", set: func(f *syncFixture) { f.keeps = true },
			want: mirrors.Outcome{Checked: true, Reason: "The remote doesn't hold what was pushed to it."}, wantPush: true, wantAtOnce: true},
		{name: "a repository that can't be read fails without saying why", set: func(f *syncFixture) { f.snapshotErr = errors.New("the bucket is down") },
			want: mirrors.Outcome{Reason: "The sync failed inside Cobranch; its operator's logs say why."}, wantRetry: time.Minute},
		{name: "failures never wait longer than the longest wait", set: func(f *syncFixture) {
			f.claimed.Attempts, f.listErr = 40, &mirrors.RemoteError{Message: "The remote's host has no address."}
		}, want: mirrors.Outcome{Reason: "The remote's host has no address."}, wantRetry: time.Hour},
	}
}

// assertRetry fails t unless a sync that started at before is due again at retryAt as tt wants: after its wait, at
// once, or never.
func assertRetry(t *testing.T, tt syncCase, before, retryAt time.Time) {
	t.Helper()
	switch wait := retryAt.Sub(before); {
	case tt.wantRetry > 0 && (wait < tt.wantRetry || wait > tt.wantRetry+time.Minute):
		t.Errorf("the sync is due again after %s, want %s", wait, tt.wantRetry)
	case tt.wantAtOnce && (retryAt.IsZero() || wait > time.Minute):
		t.Errorf("the sync is due again at %s, want at once", retryAt)
	case tt.wantRetry == 0 && !tt.wantAtOnce && !retryAt.IsZero():
		t.Errorf("the sync is due again at %s, want it left until someone changes the mirror", retryAt)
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
			syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour})
			before := time.Now()
			processed, err := syncer.Process(t.Context())
			if err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			got := f.finished[0]
			retryAt := got.RetryAt
			got.RetryAt = time.Time{}
			if !reflect.DeepEqual(got, tt.want) || (len(f.pushed) > 0) != tt.wantPush {
				t.Errorf("the sync ended %+v after pushes %v, want %+v", got, f.pushed, tt.want)
			}
			assertRetry(t, tt, before, retryAt)
			if got.Checked && (f.target.URL != "https://git.example.com/w.git" || string(f.target.Credential) != "token" || f.target.CACertificate != "ca") {
				t.Errorf("the remote was reached as %+v", f.target)
			}
		})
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
