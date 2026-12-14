package gitserver

import (
	"context"
	"log/slog"
	"time"
)

// AutoMerges makes the merges branches' auto-merges queue: code.AutoMerger.
type AutoMerges interface {
	MergeNext(ctx context.Context) (bool, error)
	Requeue(ctx context.Context) (int, error)
}

// RunAutoMerges makes the merges that branches' auto-merges queue, for their holders, until ctx ends: every queued one
// it can claim, then again on each wake, and every sweep, after queueing again those of the Ready branches whose
// merges dropped, in case a notification was lost
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md, "When it merges"). Every
// replica of the Git server runs it; each claims a merge before it makes it.
func RunAutoMerges(ctx context.Context, m AutoMerges, wake <-chan struct{}, sweep time.Duration) {
	ticker := time.NewTicker(sweep)
	defer ticker.Stop()
	requeue(ctx, m)
	for {
		drainAutoMerges(ctx, m)
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
			requeue(ctx, m)
		}
	}
}

// requeue queues again the merges of the Ready branches whose merges dropped, logging a failure.
func requeue(ctx context.Context, m AutoMerges) {
	if _, err := m.Requeue(ctx); err != nil {
		slog.ErrorContext(ctx, "Queueing auto-merges again failed", "error", err)
	}
}

// drainAutoMerges makes queued merges until none waits, ctx ends, or the database fails. A merge that fails drops from
// the queue until the next sweep, and the rest go on.
func drainAutoMerges(ctx context.Context, m AutoMerges) {
	for ctx.Err() == nil {
		claimed, err := m.MergeNext(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "Making an auto-merge failed", "error", err)
		}
		if !claimed {
			return // none waits, or the database itself failed: wait before asking again
		}
	}
}
