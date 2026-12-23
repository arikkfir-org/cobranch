package gitserver

import (
	"context"
	"log/slog"
	"time"
)

// MergeQueues runs the repositories' merge queues: code.MergeQueuer.
type MergeQueues interface {
	Next(ctx context.Context) (bool, error)
	Requeue(ctx context.Context) (int, error)
}

// RunMergeQueues runs the merge queues, which make the merges that branches' auto-merges wait for, until ctx ends: it
// settles each candidate that is due and builds the next one, then again on each wake, and every sweep, after queueing
// again the merges of the Ready branches that have none queued, in case a notification was lost
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx). A candidate's timeout
// needs no wake: the sweep finds it due. Every replica of the Git server runs it; each claims a branch or a candidate
// before it acts on it.
func RunMergeQueues(ctx context.Context, queues MergeQueues, wake <-chan struct{}, sweep time.Duration) {
	ticker := time.NewTicker(sweep)
	defer ticker.Stop()
	requeue(ctx, queues)
	for {
		drainMergeQueues(ctx, queues)
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
			requeue(ctx, queues)
		}
	}
}

// requeue queues again the merges of the Ready branches that have none queued, logging a failure.
func requeue(ctx context.Context, queues MergeQueues) {
	if _, err := queues.Requeue(ctx); err != nil {
		slog.ErrorContext(ctx, "Queueing auto-merges again failed", "error", err)
	}
}

// drainMergeQueues settles due candidates and builds new ones until none waits, ctx ends, or the database fails. A
// candidate or a branch that fails waits for its claim to lapse, and the rest go on.
func drainMergeQueues(ctx context.Context, queues MergeQueues) {
	for ctx.Err() == nil {
		claimed, err := queues.Next(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "Running a merge queue failed", "error", err)
		}
		if !claimed {
			return // none waits, or the database itself failed: wait before asking again
		}
	}
}
