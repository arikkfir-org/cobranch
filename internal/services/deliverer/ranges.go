package deliverer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
)

// maxBackoffDoublings bounds how often a chart's backoff doubles, far past DriftInterval, so that it never overflows.
const maxBackoffDoublings = 10

// chartBackoff is a chart whose reads failed at the look at version ranges: how many in a row, and when it is read
// again.
type chartBackoff struct {
	failureCount int
	retryAt      time.Time
}

// FollowRanges is the look at version ranges: it reads the tags of each registry's chart a Helm root names by a range,
// once for each range however many environments name it, and queues a delivery of each environment in sync whose release was made
// from another version than the newest its root's range admits now (newerCharts). The controller runs it every
// VersionRangeInterval, apart from the drift look, so that a chart pushed into a range starts delivering within that
// interval. Each environment's reads have one interval, so that a slow registry holds up the look by that at most: a
// read that outlasts it fails, and a chart whose read failed is left alone until its backoff ends
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md, "A version range").
func (s *Service) FollowRanges(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.FollowRanges")
	defer span.End()
	defer func() { record(span, err) }()
	observations, err := s.store.RangeObservations(ctx)
	if err != nil {
		return fmt.Errorf("listing the environments that follow a range of a registry's chart: %w", err)
	}
	waiting := s.backingOff(observations)
	reads := map[ChartSource]chartRead{}
	var errs []error
	driftedCount := 0
	for _, o := range observations {
		o.Releases = slices.DeleteFunc(slices.Clone(o.Releases), func(r Release) bool { return waiting[r.Source] })
		readCtx, cancel := context.WithTimeout(ctx, s.settings.VersionRangeInterval)
		differences := s.newerCharts(readCtx, o, reads)
		cancel()
		if len(differences) == 0 {
			continue
		}
		drifted, err := s.store.Drifted(ctx, o, driftReason(differences), true)
		if drifted {
			driftedCount++
		}
		errs = append(errs, wrapIf(err, "queueing environment "+o.Environment.ID.String()+"'s delivery"))
	}
	s.backOff(reads)
	span.SetAttributes(attribute.Int("cobranch.environments.observed", len(observations)), attribute.Int("cobranch.charts.read", len(reads)),
		attribute.Int("cobranch.environments.drifted", driftedCount))
	return errors.Join(errs...)
}

// backingOff answers the charts whose backoff hasn't ended, which this look doesn't read, and forgets the ended
// backoff of each chart the observations no longer name.
func (s *Service) backingOff(observations []Observation) map[ChartSource]bool {
	named := map[ChartSource]bool{}
	for _, o := range observations {
		for _, r := range o.Releases {
			named[r.Source] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	waiting := map[ChartSource]bool{}
	for source, b := range s.chartBackoffs {
		switch {
		case s.now().Before(b.retryAt):
			waiting[source] = true
		case !named[source]:
			delete(s.chartBackoffs, source)
		}
	}
	return waiting
}

// backOff keeps how this look's reads went: a chart read forgets its backoff, and one whose reads failed n times in a
// row waits VersionRangeInterval doubled n times, at most DriftInterval, before a look reads it again.
func (s *Service) backOff(reads map[ChartSource]chartRead) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for source, read := range reads {
		if read.err == nil {
			delete(s.chartBackoffs, source)
			continue
		}
		b := s.chartBackoffs[source]
		b.failureCount++
		wait := s.settings.VersionRangeInterval << min(b.failureCount, maxBackoffDoublings)
		b.retryAt = s.now().Add(min(wait, s.settings.DriftInterval))
		s.chartBackoffs[source] = b
	}
}
