package deliverer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
)

// maxNamedDifferences is how many differences a resync's reason names; it counts the rest.
const maxNamedDifferences = 5

// Schedule reconciles the environments that are due, as Store's Schedule finds them: it queues the teardown of each
// nothing gives a branch any more and the next try of each whose delivery failed, and compares each of the others
// with its cluster, every DriftInterval where its target sets none, queueing a resync of those that differ. The
// controller calls it every minute. It goes on past an environment it fails to compare, and answers what failed.
func (s *Service) Schedule(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.Schedule")
	defer span.End()
	defer func() { record(span, err) }()
	queuedCount, observations, err := s.store.Schedule(ctx, s.settings.DriftInterval)
	span.SetAttributes(attribute.Int("cobranch.deliveries.scheduled", queuedCount), attribute.Int("cobranch.environments.observed", len(observations)))
	errs := []error{wrapIf(err, "scheduling the environments")}
	driftedCount := 0
	reads := map[ChartSource]chartRead{}
	for _, o := range observations {
		drifted, err := s.observe(ctx, o, reads)
		if drifted {
			driftedCount++
		}
		errs = append(errs, err)
	}
	span.SetAttributes(attribute.Int("cobranch.environments.drifted", driftedCount))
	return errors.Join(errs...)
}

// observe compares one environment with its cluster, its render and its Helm releases, and, when they differ, queues
// its resync, or a delivery of its revision when a release differs, saying how; it answers whether it did. One in dry
// mode that matches is recorded so. An environment whose cluster this installation can't open is left as it stands:
// its next delivery says why. A release whose root names a range of chart versions differs too when the range admits
// another version now (newerCharts), each chart and range read once a look, its read kept in reads.
func (s *Service) observe(ctx context.Context, o Observation, reads map[ChartSource]chartRead) (bool, error) {
	target, why, err := s.open(ctx, o.Environment)
	if err != nil || why != "" {
		return false, err
	}
	differences, err := target.Drift(ctx, o.Environment, o.Manifests)
	if err != nil {
		return false, fmt.Errorf("comparing environment %s with its cluster: %w", o.Environment.ID, err)
	}
	releaseDifferences, err := releaseDrift(ctx, target, o)
	if err != nil {
		return false, fmt.Errorf("comparing environment %s with its cluster: %w", o.Environment.ID, err)
	}
	releaseDifferences = append(releaseDifferences, s.newerCharts(ctx, o, reads)...)
	differences = append(differences, releaseDifferences...)
	if len(differences) == 0 {
		if !o.DryRun {
			return false, nil
		}
		// Nothing delivers to an environment in dry mode, so nothing else would say that it matches again.
		return false, wrapIf(s.store.Matched(ctx, o), "recording that environment "+o.Environment.ID.String()+" matches its render")
	}
	drifted, err := s.store.Drifted(ctx, o, driftReason(differences), len(releaseDifferences) > 0)
	if err != nil {
		return false, fmt.Errorf("queueing environment %s's resync: %w", o.Environment.ID, err)
	}
	return drifted, nil
}

// driftReason says how an environment drifted: its first differences, and how many more there are.
func driftReason(differences []string) string {
	named := differences[:min(len(differences), maxNamedDifferences)]
	reason := "drift: " + strings.Join(named, "; ")
	if more := len(differences) - len(named); more > 0 {
		reason += fmt.Sprintf("; and %d more", more)
	}
	return reason
}
