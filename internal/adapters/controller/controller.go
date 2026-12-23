// Package controller is the controller's loop, which it runs for its runs, its agents' tasks and its deliveries alike:
// on each poll it starts every queued one it can claim, then follows those that work to their end; every minute it
// queues the schedules' runs, and every sweep it cleans up after what ended otherwise. Any number of replicas may run
// it: each claims under a lease, and ending one twice ends it once
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "A run's life",
// https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/agents.mdx, "The agent's pod", and
// https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "A delivery's life").
package controller

import (
	"context"
	"log/slog"
	"time"
)

// maxStarts is the most a pass starts before it follows those that work, so that a long queue never holds up those
// that ended.
const maxStarts = 50

// scheduleEvery is how often the loop queues the schedules' runs: a schedule fires on whole minutes.
const scheduleEvery = time.Minute

// Runner starts, follows and sweeps the runs, the agents' tasks or the deliveries: runner.Service, taskrunner.Service,
// deliverer.Service.
type Runner interface {
	Dispatch(ctx context.Context) (bool, error)
	Follow(ctx context.Context) error
	Sweep(ctx context.Context) error
}

// Sweeper is a Runner that only sweeps: upkeep the controller does on its sweeps, with nothing to start or follow,
// such as rotating the ID token keys.
type Sweeper func(ctx context.Context) error

// Dispatch starts nothing.
func (Sweeper) Dispatch(context.Context) (bool, error) { return false, nil }

// Follow follows nothing.
func (Sweeper) Follow(context.Context) error { return nil }

// Sweep runs s.
func (s Sweeper) Sweep(ctx context.Context) error { return s(ctx) }

// Follower is a Runner that only follows: work the controller does on every poll of a loop of its own, with nothing
// to start or sweep, such as the look at Helm roots' version ranges.
type Follower func(ctx context.Context) error

// Dispatch starts nothing.
func (Follower) Dispatch(context.Context) (bool, error) { return false, nil }

// Follow runs f.
func (f Follower) Follow(ctx context.Context) error { return f(ctx) }

// Sweep sweeps nothing.
func (Follower) Sweep(context.Context) error { return nil }

// Scheduler is a Runner that also queues the schedules' runs: runner.Service.
type Scheduler interface {
	Schedule(ctx context.Context) error
}

// Run drives r, which works through what, until ctx ends: a sweep first and then every sweep, the schedules every
// minute if r is a Scheduler, and a pass every poll. A failure is logged, naming what, and the next pass tries again.
func Run(ctx context.Context, what string, r Runner, poll, sweep time.Duration) {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	scheduler, schedules := r.(Scheduler)
	var sweptAt, scheduledAt time.Time
	for {
		if time.Since(sweptAt) >= sweep {
			if err := r.Sweep(ctx); err != nil {
				slog.ErrorContext(ctx, "Sweeping failed", "work", what, "error", err)
			}
			sweptAt = time.Now()
		}
		if schedules && time.Since(scheduledAt) >= scheduleEvery {
			if err := scheduler.Schedule(ctx); err != nil {
				slog.ErrorContext(ctx, "Queueing the schedules' runs failed", "work", what, "error", err)
			}
			scheduledAt = time.Now()
		}
		pass(ctx, what, r)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// pass starts the queued ones, up to maxStarts, until none waits or claiming fails, then follows those that work.
func pass(ctx context.Context, what string, r Runner) {
	for range maxStarts {
		if ctx.Err() != nil {
			return
		}
		started, err := r.Dispatch(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "Starting failed", "work", what, "error", err)
		}
		if !started {
			break // none waits, or the database itself failed: wait for the next pass
		}
	}
	if err := r.Follow(ctx); err != nil {
		slog.ErrorContext(ctx, "Following failed", "work", what, "error", err)
	}
}
