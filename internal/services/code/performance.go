package code

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/jobs"
)

// PerformanceDays are how many of their last days Cobranch counts a job's runs and a target's deliveries over,
// fewest first (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/performance.mdx).
var PerformanceDays = []int{7, 30, 90}

// EstimateSuccessCount is how many of a job's runs, or of a target's deliveries, must have succeeded over some days
// for Cobranch to estimate the next from them.
const EstimateSuccessCount = 5

// Performance is how a job's runs, or a target's deliveries, that ended in their last Days days did. One that was
// cancelled counts as neither a success nor a failure.
type Performance struct {
	Days         int
	SuccessCount int
	FailureCount int
	// Wait is how long those that succeeded waited before they began, on average, and Run how long they ran from
	// then; both 0 when none succeeded.
	Wait time.Duration
	Run  time.Duration
}

// PerformanceStore reads how a repository's jobs and targets did.
type PerformanceStore interface {
	// JobPerformance finds how each of the repository's jobs of jobIDs did over each of PerformanceDays, in their
	// order: for a job with no run that ended then, counting none.
	JobPerformance(ctx context.Context, repoID uuid.UUID, jobIDs []uuid.UUID) (map[uuid.UUID][]Performance, error)
	// TargetPerformance finds how the target of each of the repository's environments of environmentIDs did, as
	// JobPerformance has a job, by environment.
	TargetPerformance(ctx context.Context, repoID uuid.UUID, environmentIDs []uuid.UUID) (map[uuid.UUID][]Performance, error)
}

// Estimate picks what to estimate the next run or delivery from: the first of spans, which are in PerformanceDays'
// order, in which EstimateSuccessCount succeeded, so the newest history that says enough; nil when none does.
func Estimate(spans []Performance) *Performance {
	for _, p := range spans {
		if p.SuccessCount >= EstimateSuccessCount {
			return &p
		}
	}
	return nil
}

// estimated reports whether Cobranch estimates r: it is queued or runs. One that waits for a member isn't, since
// nobody knows when they start it.
func (r Run) estimated() bool {
	return r.State == jobs.StateQueued || r.State == jobs.StateRunning
}

// counted reports whether d counts in its target's performance: it renders a commit and applies it. A resync, a
// teardown and a dry delivery do other work.
func (d Delivery) counted() bool {
	return d.Kind == DeliverCommit && !d.DryRun
}

// estimated reports whether Cobranch estimates d: it counts in its target's performance, and is queued or runs.
func (d Delivery) estimated() bool {
	return d.counted() && (d.State == DeliveryQueued || d.State == DeliveryRendering || d.State == DeliveryApplying)
}

// estimateRuns sets the Estimate of each of the repository's runs that Cobranch estimates, from how its job did.
func (s *Service) estimateRuns(ctx context.Context, repoID uuid.UUID, runs []Run) error {
	var jobIDs []uuid.UUID
	for _, r := range runs {
		if r.estimated() {
			jobIDs = append(jobIDs, r.Job.ID)
		}
	}
	if len(jobIDs) == 0 {
		return nil
	}
	spans, err := s.store.JobPerformance(ctx, repoID, jobIDs)
	if err != nil {
		return fmt.Errorf("reading how the jobs did: %w", err)
	}
	for i := range runs {
		if runs[i].estimated() {
			runs[i].Estimate = Estimate(spans[runs[i].Job.ID])
		}
	}
	return nil
}

// estimateDeliveries sets the Estimate of each of the repository's deliveries that Cobranch estimates, from how its
// target did.
func (s *Service) estimateDeliveries(ctx context.Context, repoID uuid.UUID, deliveries []*Delivery) error {
	var environmentIDs []uuid.UUID
	for _, d := range deliveries {
		if d.estimated() {
			environmentIDs = append(environmentIDs, d.EnvironmentID)
		}
	}
	if len(environmentIDs) == 0 {
		return nil
	}
	spans, err := s.store.TargetPerformance(ctx, repoID, environmentIDs)
	if err != nil {
		return fmt.Errorf("reading how the targets did: %w", err)
	}
	for _, d := range deliveries {
		if d.estimated() {
			d.Estimate = Estimate(spans[d.EnvironmentID])
		}
	}
	return nil
}

// readRunPerformance sets r's Performance, how its job did, and its Estimate if Cobranch estimates it.
func (s *Service) readRunPerformance(ctx context.Context, r *Run) error {
	spans, err := s.store.JobPerformance(ctx, r.RepoID, []uuid.UUID{r.Job.ID})
	if err != nil {
		return fmt.Errorf("reading how run #%d's job did: %w", r.Number, err)
	}
	r.Performance = spans[r.Job.ID]
	if r.estimated() {
		r.Estimate = Estimate(r.Performance)
	}
	return nil
}

// readDeliveryPerformance sets d's Performance, how its target did, if d counts in it, and its Estimate if Cobranch
// estimates it.
func (s *Service) readDeliveryPerformance(ctx context.Context, repoID uuid.UUID, d *Delivery) error {
	if !d.counted() {
		return nil
	}
	spans, err := s.store.TargetPerformance(ctx, repoID, []uuid.UUID{d.EnvironmentID})
	if err != nil {
		return fmt.Errorf("reading how delivery #%d's target did: %w", d.Number, err)
	}
	d.Performance = spans[d.EnvironmentID]
	if d.estimated() {
		d.Estimate = Estimate(d.Performance)
	}
	return nil
}
