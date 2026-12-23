package gitserver_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/gitserver"
)

// mergeQueues is merge queues whose steps wait to be taken, which counts the steps taken and the sweeps asked of it,
// failing the first step with err.
type mergeQueues struct {
	mu                    sync.Mutex
	waiting, taken, swept int
	err                   error
}

func (q *mergeQueues) Requeue(context.Context) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.swept++
	return 0, nil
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

// waitFor waits until q took taken steps, after its one sweep, for at most five seconds.
func (q *mergeQueues) waitFor(t *testing.T, taken int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		q.mu.Lock()
		got, swept := q.taken, q.swept
		q.mu.Unlock()
		if got == taken && swept == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("took %d steps of the merge queues, want %d", got, taken)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRunMergeQueues checks that the Git servers' loop sweeps and takes every step that waits as it starts, past one
// that fails, then those a wake brings, and stops when its context ends.
func TestRunMergeQueues(t *testing.T) {
	t.Parallel()
	queues := &mergeQueues{waiting: 2, err: errors.New("disk full")}
	wake := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		gitserver.RunMergeQueues(ctx, queues, wake, time.Hour)
		close(done)
	}()
	queues.waitFor(t, 2)
	queues.add(1)
	wake <- struct{}{}
	queues.waitFor(t, 3)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunMergeQueues() still runs after its context ended")
	}
}
