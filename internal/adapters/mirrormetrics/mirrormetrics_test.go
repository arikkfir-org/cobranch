package mirrormetrics

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"cobranch.dev/internal/services/mirrors"
)

// fakeStore is a Store that records nothing: its Finish answers held and finishErr, its Standings found.
type fakeStore struct {
	held      bool
	finishErr error
	found     mirrors.Standings
}

func (f *fakeStore) Claim(context.Context, time.Duration) (mirrors.Claimed, bool, error) {
	return mirrors.Claimed{}, false, nil
}

func (f *fakeStore) Finish(context.Context, mirrors.Claimed, mirrors.Outcome) (bool, error) {
	return f.held, f.finishErr
}

func (f *fakeStore) Standings(context.Context) (mirrors.Standings, error) { return f.found, nil }

// collect reads reader's metrics as "name{attributes}" to value.
func collect(t *testing.T, reader sdkmetric.Reader) map[string]float64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					got[m.Name+dp.Attributes.Encoded(attribute.DefaultEncoder())] = float64(dp.Value)
				}
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					got[m.Name+dp.Attributes.Encoded(attribute.DefaultEncoder())] = float64(dp.Value)
				}
			case metricdata.Gauge[float64]:
				for _, dp := range data.DataPoints {
					got[m.Name+dp.Attributes.Encoded(attribute.DefaultEncoder())] = dp.Value
				}
			default:
				t.Fatalf("recorded %s as %T", m.Name, m.Data)
			}
		}
	}
	return got
}

func TestObserve(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	fake := &fakeStore{held: true, found: mirrors.Standings{Lag: 90 * time.Second,
		MirrorCounts:     map[mirrors.Standing]int64{mirrors.StandingInSync: 4, mirrors.StandingFailed: 1},
		ProtectionCounts: map[mirrors.Protection]int64{mirrors.ProtectionUnverified: 3, mirrors.ProtectionBroken: 2}}}
	store, err := Observe(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), fake)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repair := mirrors.Outcome{Synced: true, Drift: []mirrors.Drift{{Ref: "refs/heads/main"}, {Ref: "refs/heads/stray"}}}
	for i, o := range []mirrors.Outcome{repair, {Synced: true}, {Reason: "the remote refused the token"}} {
		if held, err := store.Finish(ctx, mirrors.Claimed{Trigger: mirrors.TriggerReconcile}, o); err != nil || !held {
			t.Fatalf("Finish() of sync %d = %v, %v", i, held, err)
		}
	}
	// The removal of a mirror being deleted is no sync, whether it let its remote go or will try again.
	for _, o := range []mirrors.Outcome{{Removed: true}, {Reason: "GitHub refused"}} {
		if held, err := store.Finish(ctx, mirrors.Claimed{Mirror: mirrors.Mirror{State: mirrors.StateDeleting}, Trigger: mirrors.TriggerReconcile}, o); err != nil || !held {
			t.Fatalf("Finish() of a removal = %v, %v", held, err)
		}
	}
	// A sync the store dropped isn't counted, nor is its drift: its mirror changed, or was claimed again, while it synced.
	fake.held = false
	if held, err := store.Finish(ctx, mirrors.Claimed{Trigger: mirrors.TriggerPush}, repair); err != nil || held {
		t.Errorf("Finish() of a claim that no longer holds = %v, %v, want false", held, err)
	}
	// A sync the store couldn't record isn't counted: its mirror is claimed and synced again.
	fake.finishErr = errors.New("the database is down")
	if _, err := store.Finish(ctx, mirrors.Claimed{Trigger: mirrors.TriggerPush}, mirrors.Outcome{Synced: true}); !errors.Is(err, fake.finishErr) {
		t.Errorf("Finish() without a database = %v, want the store's error", err)
	}
	const result, trigger, standing = "cobranch.mirror.sync.result=", ",cobranch.mirror.sync.trigger=reconcile", "cobranch.mirror.count" + "cobranch.mirror.standing="
	const protection = "cobranch.mirror.protection.count" + "cobranch.mirror.protection="
	want := map[string]float64{
		"cobranch.mirror.syncs" + result + "synced" + trigger: 2, "cobranch.mirror.syncs" + result + "failed" + trigger: 1,
		"cobranch.mirror.drift": 2, "cobranch.mirror.lag": 90,
		standing + "in_sync": 4, standing + "failed": 1, standing + "pending": 0, standing + "syncing": 0, standing + "waiting": 0, standing + "paused": 0,
		standing + "deleting": 0, standing + "checking": 0,
		protection + "enforced": 0, protection + "unverified": 3, protection + "broken": 2,
	}
	if got := collect(t, reader); !maps.Equal(got, want) {
		t.Errorf("the metrics are %s, want %s", fmt.Sprint(got), fmt.Sprint(want))
	}
}
