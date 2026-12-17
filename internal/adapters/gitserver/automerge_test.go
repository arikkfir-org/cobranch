package gitserver_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// TestAutoMerge checks that a Git server makes the merge a branch's auto-merge queues once it stands Ready, as a merge
// commit of its holder's that ends the auto-merge as merged, and turns it off instead for a holder who may not merge,
// leaving main where it was.
func TestAutoMerge(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		holder     auth.Principal
		wantStatus string
		wantEnded  code.AutoMergeReason
	}{
		{name: "merges for its holder", holder: auth.Principal{ID: olivia, Kind: auth.KindUser, DisplayName: "Olivia"},
			wantStatus: "merged", wantEnded: code.AutoMergeMerged},
		{name: "a holder who may not merge", holder: auth.Principal{ID: gwen, Kind: auth.KindUser, DisplayName: "Gwen Guest"},
			wantStatus: "ready", wantEnded: code.AutoMergeHolderCannotMerge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _, feature := branchToMerge(t, mergeCase{settings: requireAnnotation})
			store := postgres.NewCodeStore(s.pool)
			before := query[string](t, s.pool, "SELECT sha FROM refs WHERE repo_id = $1 AND name = 'refs/heads/main'", website)
			if _, _, err := store.EnableAutoMerge(t.Context(), tt.holder, website, "feature", 0, code.MethodMerge); err != nil {
				t.Fatal(err)
			}
			annotate(t, s, feature, code.AnnotationSuccessful) // feature stands Ready, which queues its merge
			merger := code.NewAutoMerger(store, s.server(t.TempDir()))
			if claimed, err := merger.MergeNext(t.Context()); !claimed || err != nil {
				t.Fatalf("MergeNext() = %v, %v; want the queued merge made", claimed, err)
			}
			s.process()
			checkAutoMerged(t, s, before, tt.holder, tt.wantStatus, tt.wantEnded)
		})
	}
}

// checkAutoMerged checks that feature stands at wantStatus, merged by a merge commit of Olivia's that moved main from
// before, or with main left there, and that its auto-merge went off for wantEnded, naming holder.
func checkAutoMerged(t *testing.T, s *stack, before string, holder auth.Principal, wantStatus string, wantEnded code.AutoMergeReason) {
	t.Helper()
	main := query[string](t, s.pool, "SELECT sha FROM refs WHERE repo_id = $1 AND name = 'refs/heads/main'", website)
	merged := wantStatus == "merged"
	if got := branchMerge(t, s, "feature"); got.Status != wantStatus || merged == (main == before) {
		t.Errorf("feature = %+v, main moved = %v; want %s", got, main != before, wantStatus)
	}
	b, err := postgres.NewCodeStore(s.pool).Branch(t.Context(), website, "feature")
	if err != nil || b.AutoMerge != nil || b.AutoMergeEnded == nil || b.AutoMergeEnded.Reason != wantEnded ||
		b.AutoMergeEnded.By == nil || b.AutoMergeEnded.By.ID != holder.ID {
		t.Errorf("feature's auto-merge = %+v, ended %+v (%v); want off, %s, for %s", b.AutoMerge, b.AutoMergeEnded, err, wantEnded, holder.DisplayName)
	}
	if !merged {
		return
	}
	author := query[string](t, s.pool, "SELECT author_name || ' <' || author_email || '>' FROM commits WHERE repo_id = $1 AND sha = $2", website, main)
	if author != "Olivia Owner <olivia@cobranch.example>" {
		t.Errorf("the merge commit's author = %s, want Olivia", author)
	}
}

// autoMerges is a queue of merges that counts the merges and sweeps asked of it, failing the first merge with err.
type autoMerges struct {
	mu                  sync.Mutex
	queued, made, swept int
	err                 error
}

func (a *autoMerges) MergeNext(context.Context) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.queued == 0 {
		return false, nil
	}
	a.queued--
	a.made++
	if a.made == 1 && a.err != nil {
		return true, a.err
	}
	return true, nil
}

func (a *autoMerges) Requeue(context.Context) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.swept++
	return 0, nil
}

// mergeQueues is merge queues whose steps wait to be taken, which counts the steps taken, failing the first with err.
type mergeQueues struct {
	mu             sync.Mutex
	waiting, taken int
	err            error
}

func (q *mergeQueues) Next(context.Context) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waiting == 0 {
		return false, nil
	}
	q.waiting--
	q.taken++
	if q.taken == 1 && q.err != nil {
		return true, q.err
	}
	return true, nil
}

// add has n more steps wait.
func (q *mergeQueues) add(n int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting += n
}

// waitFor waits until q took taken steps, for at most five seconds.
func (q *mergeQueues) waitFor(t *testing.T, taken int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		q.mu.Lock()
		got := q.taken
		q.mu.Unlock()
		if got == taken {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("took %d steps of the merge queues, want %d", got, taken)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// counts are the merges made and the sweeps made so far.
func (a *autoMerges) counts() (int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.made, a.swept
}

// queue queues n more merges.
func (a *autoMerges) queue(n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queued += n
}

// TestRunAutoMerges checks that the Git servers' loop sweeps and makes every queued merge as it starts, past one that
// fails, then those a wake brings, and stops when its context ends.
func TestRunAutoMerges(t *testing.T) {
	t.Parallel()
	m := &autoMerges{queued: 2, err: errors.New("disk full")}
	queues := &mergeQueues{waiting: 2, err: errors.New("disk full")}
	wake := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		gitserver.RunAutoMerges(ctx, m, queues, wake, time.Hour)
		close(done)
	}()
	waitFor(t, m, 2, 1)
	queues.waitFor(t, 2)
	m.queue(3)
	queues.add(1)
	wake <- struct{}{}
	waitFor(t, m, 5, 1)
	queues.waitFor(t, 3)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunAutoMerges() still runs after its context ended")
	}
}

// waitFor waits until m made merges and swept sweeps, for at most five seconds.
func waitFor(t *testing.T, m *autoMerges, merges, sweeps int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		made, swept := m.counts()
		if made == merges && swept == sweeps {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("made %d merges and %d sweeps, want %d and %d", made, swept, merges, sweeps)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
