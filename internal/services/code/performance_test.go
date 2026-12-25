package code_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// spans are how something did over 7, 30 and 90 days, with this many successes in each.
func spans(successCounts ...int) []code.Performance {
	out := make([]code.Performance, len(successCounts))
	for i, n := range successCounts {
		out[i] = code.Performance{Days: code.PerformanceDays[i], SuccessCount: n, FailureCount: 9, Wait: time.Duration(n) * time.Second, Run: time.Minute}
	}
	return out
}

// daysOf is the days p counts over, 0 for none.
func daysOf(p *code.Performance) int {
	if p == nil {
		return 0
	}
	return p.Days
}

func TestEstimate(t *testing.T) {
	tests := []struct {
		name     string
		spans    []code.Performance
		wantDays int
	}{
		{name: "enough succeeded in 7 days", spans: spans(5, 20, 60), wantDays: 7},
		{name: "too few in 7 days, enough in 30", spans: spans(4, 5, 60), wantDays: 30},
		{name: "enough only in 90 days", spans: spans(0, 4, 5), wantDays: 90},
		{name: "too few in 90 days", spans: spans(1, 2, 4)},
		{name: "failures alone say nothing", spans: spans(0, 0, 0)},
		{name: "nothing ended", spans: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := code.Estimate(tt.spans)
			if daysOf(got) != tt.wantDays {
				t.Fatalf("Estimate() = %+v, want over %d days", got, tt.wantDays)
			}
			if got != nil && (got.SuccessCount < code.EstimateSuccessCount || got.Run != time.Minute) {
				t.Errorf("Estimate() = %+v, want that span as it is", got)
			}
		})
	}
}

// TestRunsAreEstimated reads a run in a list and by its number: one that is queued or runs says what to estimate it
// from, when enough of its job's runs succeeded, and only a run read by its number says how its job did.
func TestRunsAreEstimated(t *testing.T) {
	tests := []struct {
		name     string
		state    jobs.State
		spans    []code.Performance
		wantDays int
	}{
		{name: "a queued run", state: jobs.StateQueued, spans: spans(5, 20, 60), wantDays: 7},
		{name: "a running run, from the fewest days that say enough", state: jobs.StateRunning, spans: spans(2, 7, 60), wantDays: 30},
		{name: "a running run of a job that rarely succeeded", state: jobs.StateRunning, spans: spans(0, 1, 4)},
		{name: "a run that waits for a member", state: jobs.StateWaiting, spans: spans(5, 20, 60)},
		{name: "a run that succeeded", state: jobs.StateSucceeded, spans: spans(5, 20, 60)},
		{name: "a run that failed", state: jobs.StateFailed, spans: spans(5, 20, 60)},
		{name: "a run that was cancelled", state: jobs.StateCancelled, spans: spans(5, 20, 60)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			job := code.Principal{ID: uuid.New(), DisplayName: "ci/build"}
			f.store.Performance = map[uuid.UUID][]code.Performance{job.ID: tt.spans}
			r := f.store.AddRun(f.repo, code.Run{Job: job, State: tt.state, QueuedAt: now})
			page, err := f.service.Runs(t.Context(), f.max, f.repo, code.RunsQuery{})
			if err != nil || len(page.Runs) != 1 {
				t.Fatalf("Runs() = %+v, %v", page, err)
			}
			if listed := page.Runs[0]; daysOf(listed.Estimate) != tt.wantDays || listed.Performance != nil {
				t.Errorf("listed: estimate %+v and performance %+v, want an estimate over %d days and no performance", listed.Estimate, listed.Performance, tt.wantDays)
			}
			one, err := f.service.Run(t.Context(), f.max, f.repo, r.Number)
			if err != nil {
				t.Fatal(err)
			}
			if daysOf(one.Estimate) != tt.wantDays || len(one.Performance) != len(code.PerformanceDays) || one.Performance[0] != tt.spans[0] {
				t.Errorf("by number: estimate %+v and performance %+v, want an estimate over %d days and how its job did", one.Estimate, one.Performance, tt.wantDays)
			}
		})
	}
}

// checkListedDelivery checks a delivery read among others, in a list or as its environment's newest: it says what to
// estimate it from, over wantDays days, and not how its target did.
func checkListedDelivery(t *testing.T, where string, d code.Delivery, wantDays int) {
	t.Helper()
	if daysOf(d.Estimate) != wantDays || d.Performance != nil {
		t.Errorf("%s: estimate %+v and performance %+v, want an estimate over %d days and no performance", where, d.Estimate, d.Performance, wantDays)
	}
}

// TestDeliveriesAreEstimated reads a delivery in its environment's list, as its environment's newest and by its
// number: one that renders a commit and applies it says what to estimate it from while it is queued or runs, and how
// its target did when read by its number. A resync, a teardown and a dry delivery say neither.
func TestDeliveriesAreEstimated(t *testing.T) {
	tests := []struct {
		name     string
		delivery code.Delivery
		spans    []code.Performance
		wantDays int
		counted  bool
	}{
		{name: "a queued delivery", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryQueued}, spans: spans(5, 20, 60), wantDays: 7, counted: true},
		{name: "a rendering delivery, from the fewest days that say enough", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryRendering},
			spans: spans(1, 4, 9), wantDays: 90, counted: true},
		{name: "an applying delivery", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryApplying}, spans: spans(5, 20, 60), wantDays: 7, counted: true},
		{name: "a delivery to a target that rarely succeeded", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryApplying}, spans: spans(0, 0, 4), counted: true},
		{name: "a delivery that waits for a member", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryWaiting}, spans: spans(5, 20, 60), counted: true},
		{name: "a delivery that succeeded", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliverySucceeded}, spans: spans(5, 20, 60), counted: true},
		{name: "a queued resync", delivery: code.Delivery{Kind: code.Resync, State: code.DeliveryQueued}, spans: spans(5, 20, 60)},
		{name: "a queued teardown", delivery: code.Delivery{Kind: code.Teardown, State: code.DeliveryQueued}, spans: spans(5, 20, 60)},
		{name: "a dry delivery", delivery: code.Delivery{Kind: code.DeliverCommit, State: code.DeliveryRendering, DryRun: true}, spans: spans(5, 20, 60)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			e := f.store.AddEnvironment(f.repo, code.Environment{Target: code.Principal{ID: uuid.New(), DisplayName: "production"}, Branch: "main"})
			f.store.Performance = map[uuid.UUID][]code.Performance{e.ID: tt.spans}
			tt.delivery.EnvironmentID, tt.delivery.QueuedAt = e.ID, now
			d := f.store.AddDelivery(f.repo, tt.delivery)
			page, err := f.service.Deliveries(t.Context(), f.max, f.repo, e.ID, nil, 0, 0)
			if err != nil || len(page.Deliveries) != 1 {
				t.Fatalf("Deliveries() = %+v, %v", page, err)
			}
			checkListedDelivery(t, "listed", page.Deliveries[0], tt.wantDays)
			envs, err := f.service.Environments(t.Context(), f.max, f.repo, "")
			if err != nil || len(envs) != 1 || envs[0].Latest == nil {
				t.Fatalf("Environments() = %+v, %v, want the environment with its newest delivery", envs, err)
			}
			checkListedDelivery(t, "its environment's newest", *envs[0].Latest, tt.wantDays)
			one, err := f.service.Delivery(t.Context(), f.max, f.repo, d.Number)
			if err != nil {
				t.Fatal(err)
			}
			if daysOf(one.Estimate) != tt.wantDays || (len(one.Performance) == len(code.PerformanceDays)) != tt.counted {
				t.Errorf("by number: estimate %+v and performance %+v, want an estimate over %d days, and how its target did: %t", one.Estimate, one.Performance, tt.wantDays, tt.counted)
			}
		})
	}
}

// TestDeliveryStreamSaysTheEstimate follows a delivery that applies: the delivery its stream sends says what to
// estimate it from and how its target did, as Delivery answers it, so its page keeps saying how long it has left.
func TestDeliveryStreamSaysTheEstimate(t *testing.T) {
	t.Parallel()
	f := newFixture()
	e := f.store.AddEnvironment(f.repo, code.Environment{Target: code.Principal{ID: uuid.New(), DisplayName: "production"}, Branch: "main"})
	f.store.Performance = map[uuid.UUID][]code.Performance{e.ID: spans(2, 7, 60)}
	d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, State: code.DeliveryApplying, QueuedAt: now})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events, err := f.service.FollowDeliveryLog(ctx, f.max, f.repo, d.Number, nil)
	if err != nil {
		t.Fatalf("FollowDeliveryLog() error = %v", err)
	}
	select {
	case event := <-events:
		if got := event.Delivery; event.Kind != code.LogEventState || daysOf(got.Estimate) != 30 || len(got.Performance) != len(code.PerformanceDays) {
			t.Errorf("the stream sent %s with estimate %+v and performance %+v, want its state, an estimate over 30 days and how its target did",
				event.Kind, got.Estimate, got.Performance)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the stream sent nothing")
	}
}
