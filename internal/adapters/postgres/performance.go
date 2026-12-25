package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// JobPerformance finds how each of the repository's jobs of jobIDs did over each of code.PerformanceDays
// (code.PerformanceStore).
func (s *CodeStore) JobPerformance(ctx context.Context, repoID uuid.UUID, jobIDs []uuid.UUID) (map[uuid.UUID][]code.Performance, error) {
	rows, err := s.db.Of(Repositories, repoID).JobPerformance(ctx, performanceDays(), repoID, jobIDs)
	if err != nil {
		return nil, fmt.Errorf("reading how the jobs of repository %s did: %w", repoID, err)
	}
	spans := noPerformance(jobIDs)
	for _, r := range rows {
		keepPerformance(spans[r.PrincipalID], r.Days, r.SuccessCount, r.FailureCount, r.WaitSeconds, r.RunSeconds)
	}
	return spans, nil
}

// TargetPerformance finds how the target of each of the repository's environments of environmentIDs did over each
// of code.PerformanceDays, by environment (code.PerformanceStore).
func (s *CodeStore) TargetPerformance(ctx context.Context, repoID uuid.UUID, environmentIDs []uuid.UUID) (map[uuid.UUID][]code.Performance, error) {
	rows, err := s.db.Of(Repositories, repoID).TargetPerformance(ctx, performanceDays(), repoID, environmentIDs)
	if err != nil {
		return nil, fmt.Errorf("reading how the targets of repository %s did: %w", repoID, err)
	}
	spans := noPerformance(environmentIDs)
	for _, r := range rows {
		keepPerformance(spans[r.EnvironmentID], r.Days, r.SuccessCount, r.FailureCount, r.WaitSeconds, r.RunSeconds)
	}
	return spans, nil
}

// performanceDays are code.PerformanceDays as a query takes them.
func performanceDays() []int32 {
	days := make([]int32, len(code.PerformanceDays))
	for i, d := range code.PerformanceDays {
		days[i] = int32(d) //nolint:gosec // a few days
	}
	return days
}

// noPerformance is how each of ids did over each of code.PerformanceDays when nothing of it ended then.
func noPerformance(ids []uuid.UUID) map[uuid.UUID][]code.Performance {
	spans := make(map[uuid.UUID][]code.Performance, len(ids))
	for _, id := range ids {
		spans[id] = make([]code.Performance, len(code.PerformanceDays))
		for i, days := range code.PerformanceDays {
			spans[id][i].Days = days
		}
	}
	return spans
}

// keepPerformance sets the one of spans over days to what a query summed over them: the counts, and the average
// wait and run of those that succeeded.
func keepPerformance(spans []code.Performance, days, successCount, failureCount int32, waitSeconds, runSeconds float64) {
	for i := range spans {
		if spans[i].Days != int(days) {
			continue
		}
		spans[i].SuccessCount, spans[i].FailureCount = int(successCount), int(failureCount)
		if successCount > 0 {
			spans[i].Wait = time.Duration(waitSeconds / float64(successCount) * float64(time.Second))
			spans[i].Run = time.Duration(runSeconds / float64(successCount) * float64(time.Second))
		}
	}
}
