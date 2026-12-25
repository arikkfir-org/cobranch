package codetest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// JobPerformance finds how each of jobIDs did in Performance, as code.Store does: over each of code.PerformanceDays,
// counting none for a job Performance doesn't hold.
func (s *Store) JobPerformance(_ context.Context, _ uuid.UUID, jobIDs []uuid.UUID) (map[uuid.UUID][]code.Performance, error) {
	return s.performance(jobIDs)
}

// TargetPerformance finds how the target of each of environmentIDs did in Performance, as code.Store does, by
// environment.
func (s *Store) TargetPerformance(_ context.Context, _ uuid.UUID, environmentIDs []uuid.UUID) (map[uuid.UUID][]code.Performance, error) {
	return s.performance(environmentIDs)
}

// performance is what Performance holds for each of ids, and for any other, none over each of code.PerformanceDays.
func (s *Store) performance(ids []uuid.UUID) (map[uuid.UUID][]code.Performance, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	out := make(map[uuid.UUID][]code.Performance, len(ids))
	for _, id := range ids {
		spans, ok := s.Performance[id]
		for _, days := range code.PerformanceDays {
			if !ok {
				spans = append(spans, code.Performance{Days: days})
			}
		}
		out[id] = spans
	}
	return out, nil
}
