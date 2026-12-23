// Package mirrormetrics records what the mirror worker does and how the installation's mirrors stand as metrics
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/monitoring.mdx): the syncs by how they
// ended, the drift they found, the mirrors by where they stand and by their remotes' protection, and the lag of the one
// furthest behind. An operator alerts on them; nothing here names a mirror, whose history says the rest.
package mirrormetrics

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"cobranch.dev/internal/services/mirrors"
)

// meterName is the instrumentation scope of the mirror worker's metrics.
const meterName = "cobranch.dev/internal/adapters/mirrormetrics"

// The attributes of the mirror worker's metrics, each of a few values.
const (
	// attrResult is how a sync ended: synced, failed or waiting.
	attrResult = attribute.Key("cobranch.mirror.sync.result")
	// attrTrigger is what made a sync's mirror due: push, reconcile, request or change.
	attrTrigger = attribute.Key("cobranch.mirror.sync.trigger")
	// attrStanding is where a mirror stands: in_sync, pending, syncing, failed, waiting, paused, deleting or checking.
	attrStanding = attribute.Key("cobranch.mirror.standing")
	// attrProtection is how a mirror's remote is kept read-only: enforced, unverified or broken.
	attrProtection = attribute.Key("cobranch.mirror.protection")
)

// standings are every standing a mirror has, so each is reported, at zero too.
var standings = []mirrors.Standing{mirrors.StandingInSync, mirrors.StandingPending, mirrors.StandingSyncing, mirrors.StandingFailed,
	mirrors.StandingWaiting, mirrors.StandingPaused, mirrors.StandingDeleting, mirrors.StandingChecking}

// protections are every protection a mirror's remote has, so each is reported, at zero too.
var protections = []mirrors.Protection{mirrors.ProtectionEnforced, mirrors.ProtectionUnverified, mirrors.ProtectionBroken}

// Store is what the metrics read and watch: the mirror worker's store, and its count of the mirrors.
type Store interface {
	mirrors.SyncStore
	// Standings counts the installation's mirrors by where they stand.
	Standings(ctx context.Context) (mirrors.Standings, error)
}

// store is a mirrors.SyncStore that counts the syncs it records.
type store struct {
	Store
	syncs metric.Int64Counter
	drift metric.Int64Counter
}

// Observe returns s as the mirror worker uses it, counting each sync it records and the drift it found, and reports
// the mirrors by where they stand and the longest lag whenever metrics are collected. It makes its instruments from
// mp, or from the process's meter provider when mp is nil.
func Observe(mp metric.MeterProvider, s Store) (mirrors.SyncStore, error) {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	meter := mp.Meter(meterName)
	out := &store{Store: s}
	var err, e error
	out.syncs, e = meter.Int64Counter("cobranch.mirror.syncs", metric.WithUnit("{sync}"),
		metric.WithDescription("Each sync of a mirror, a check that found nothing to do included, by how it ended and what made it due."))
	err = errors.Join(err, e)
	out.drift, e = meter.Int64Counter("cobranch.mirror.drift", metric.WithUnit("{ref}"),
		metric.WithDescription("Each ref a sync found that someone else wrote to a mirror's remote."))
	err = errors.Join(err, e)
	mirrorCount, e := meter.Int64ObservableGauge("cobranch.mirror.count", metric.WithUnit("{mirror}"),
		metric.WithDescription("The installation's mirrors, by where they stand."))
	err = errors.Join(err, e)
	protectionCount, e := meter.Int64ObservableGauge("cobranch.mirror.protection.count", metric.WithUnit("{mirror}"),
		metric.WithDescription("The installation's mirrors, by how their remotes are kept read-only."))
	err = errors.Join(err, e)
	lag, e := meter.Float64ObservableGauge("cobranch.mirror.lag", metric.WithUnit("s"),
		metric.WithDescription("How long the mirror furthest behind its repository has been behind; zero when none is."))
	err = errors.Join(err, e)
	if err != nil {
		return nil, fmt.Errorf("making the mirror worker's instruments: %w", err)
	}
	if _, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		found, err := s.Standings(ctx)
		if err != nil {
			return fmt.Errorf("counting the mirrors for their metrics: %w", err)
		}
		for _, standing := range standings {
			o.ObserveInt64(mirrorCount, found.MirrorCounts[standing], metric.WithAttributes(attrStanding.String(string(standing))))
		}
		for _, protection := range protections {
			o.ObserveInt64(protectionCount, found.ProtectionCounts[protection], metric.WithAttributes(attrProtection.String(string(protection))))
		}
		o.ObserveFloat64(lag, found.Lag.Seconds())
		return nil
	}, mirrorCount, protectionCount, lag); err != nil {
		return nil, fmt.Errorf("observing the mirrors: %w", err)
	}
	return out, nil
}

// Finish records how the sync of c ended, as the store does, and counts it once it is recorded: not one whose claim
// no longer held, which the store dropped and whose mirror is synced again, nor the removal of a mirror being
// deleted, which is no sync.
func (s *store) Finish(ctx context.Context, c mirrors.Claimed, o mirrors.Outcome) (bool, error) {
	held, err := s.Store.Finish(ctx, c, o)
	if err != nil || !held || c.State == mirrors.StateDeleting {
		return held, err //nolint:wrapcheck // the store's own error, which the worker wraps
	}
	s.syncs.Add(ctx, 1, metric.WithAttributes(attrResult.String(string(o.Result())), attrTrigger.String(string(c.Trigger))))
	if len(o.Drift) > 0 {
		s.drift.Add(ctx, int64(len(o.Drift)))
	}
	return held, nil
}
