package jobs_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// TestNextStartSchedule follows a start that keeps failing on a clock of its own: it is tried again after 15 seconds,
// then twice as long each time up to an hour, with one try at ten minutes, from which it is stalled.
func TestNextStartSchedule(t *testing.T) {
	start := time.Date(2026, 12, 20, 18, 16, 0, 0, time.UTC)
	now, since, attemptCount := start, (*time.Time)(nil), 0
	var tries, stalled []string
	for range 11 {
		f := jobs.NextStart(errors.New("forbidden"), now, since, attemptCount)
		tries = append(tries, now.Sub(start).String())
		if f.Stalled {
			stalled = append(stalled, now.Sub(start).String())
		}
		if f.AttemptCount != attemptCount+1 || !f.Since.Equal(start) {
			t.Fatalf("at %s: attempt %d since %s, want attempt %d since %s", now.Sub(start), f.AttemptCount, f.Since, attemptCount+1, start)
		}
		now, since, attemptCount = f.RetryAt, &f.Since, f.AttemptCount
	}
	want := []string{"0s", "15s", "45s", "1m45s", "3m45s", "7m45s", "10m0s", "26m0s", "58m0s", "1h58m0s", "2h58m0s"}
	if !slices.Equal(tries, want) {
		t.Errorf("tried at %v, want %v", tries, want)
	}
	if !slices.Equal(stalled, want[6:]) {
		t.Errorf("stalled at %v, want from ten minutes on: %v", stalled, want[6:])
	}
}

func TestNextStart(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 30, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	forbidden := errors.New(`namespaces "cobranch-jobs-1" is forbidden: policy pss-labels at webhook.kube-system.svc`)
	tests := []struct {
		name         string
		err          error
		since        *time.Time
		attemptCount int
		wantReason   string
		wantRetryIn  time.Duration
		wantStalled  bool
	}{
		{name: "a first failure of no named step", err: forbidden, wantReason: jobs.CouldNotStart, wantRetryIn: 15 * time.Second},
		{name: "a named step, wrapped", err: fmt.Errorf("dispatching: %w", &jobs.StartError{Reason: jobs.CouldNotPrepareNamespace, Err: forbidden}),
			wantReason: jobs.CouldNotPrepareNamespace, wantRetryIn: 15 * time.Second},
		{name: "a third failure", err: forbidden, since: ago(45 * time.Second), attemptCount: 2, wantReason: jobs.CouldNotStart, wantRetryIn: time.Minute},
		{name: "the try before ten minutes lands on them", err: forbidden, since: ago(7*time.Minute + 45*time.Second), attemptCount: 5,
			wantReason: jobs.CouldNotStart, wantRetryIn: 2*time.Minute + 15*time.Second},
		{name: "just short of ten minutes", err: forbidden, since: ago(10*time.Minute - time.Second), attemptCount: 6, wantReason: jobs.CouldNotStart,
			wantRetryIn: time.Second},
		{name: "ten minutes", err: forbidden, since: ago(10 * time.Minute), attemptCount: 6, wantReason: jobs.CouldNotStart, wantRetryIn: 16 * time.Minute,
			wantStalled: true},
		{name: "many failures wait an hour", err: forbidden, since: ago(30 * time.Hour), attemptCount: 40, wantReason: jobs.CouldNotStart,
			wantRetryIn: time.Hour, wantStalled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := jobs.NextStart(tt.err, now, tt.since, tt.attemptCount)
			if f.Reason != tt.wantReason || f.Error != tt.err.Error() || f.RetryAt.Sub(now) != tt.wantRetryIn || f.Stalled != tt.wantStalled ||
				f.AttemptCount != tt.attemptCount+1 {
				t.Errorf("NextStart() = %+v, want reason %q, retry in %s, stalled %t", f, tt.wantReason, tt.wantRetryIn, tt.wantStalled)
			}
			if strings.Contains(f.Reason, "forbidden") {
				t.Errorf("members read the cluster's own error: %q", f.Reason)
			}
		})
	}
}

func TestNextPodWait(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 30, 0, 0, time.UTC)
	endsAt := now.Add(20 * time.Minute)
	unscheduled := &jobs.PodWait{Reason: jobs.PodUnscheduled, Message: "0/3 nodes are available: 3 Insufficient cpu."}
	unpulled := &jobs.PodWait{Reason: jobs.PodImageUnpulled, Message: "main: ImagePullBackOff: Back-off pulling image"}
	kept := func(reason string, ago time.Duration, stalled bool) *jobs.StartProblem {
		return &jobs.StartProblem{Reason: reason, Since: now.Add(-ago), Stalled: stalled}
	}
	tests := []struct {
		name        string
		wait        *jobs.PodWait
		kept        *jobs.StartProblem
		want        *jobs.FailedStart
		wantChanged bool
	}{
		{name: "a pod that starts, nothing kept"},
		{name: "a pod that starts after it waited is forgotten", kept: kept(jobs.PodUnscheduled, time.Minute, false), wantChanged: true},
		{name: "a pod first seen waiting", wait: unscheduled, wantChanged: true,
			want: &jobs.FailedStart{Error: unscheduled.Message, StartProblem: jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: now, RetryAt: endsAt}}},
		{name: "a pod that still waits changes nothing", wait: unscheduled, kept: kept(jobs.PodUnscheduled, time.Minute, false),
			want: &jobs.FailedStart{Error: unscheduled.Message,
				StartProblem: jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: now.Add(-time.Minute), RetryAt: endsAt}}},
		{name: "a pod that waits for something else", wait: unpulled, kept: kept(jobs.PodUnscheduled, time.Minute, false), wantChanged: true,
			want: &jobs.FailedStart{Error: unpulled.Message,
				StartProblem: jobs.StartProblem{Reason: jobs.PodImageUnpulled, Since: now.Add(-time.Minute), RetryAt: endsAt}}},
		{name: "a pod that waited ten minutes is stalled", wait: unscheduled, kept: kept(jobs.PodUnscheduled, 10*time.Minute, false), wantChanged: true,
			want: &jobs.FailedStart{Error: unscheduled.Message,
				StartProblem: jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: now.Add(-10 * time.Minute), RetryAt: endsAt, Stalled: true}}},
		{name: "a stalled pod that still waits changes nothing", wait: unscheduled, kept: kept(jobs.PodUnscheduled, 12*time.Minute, true),
			want: &jobs.FailedStart{Error: unscheduled.Message,
				StartProblem: jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: now.Add(-12 * time.Minute), RetryAt: endsAt, Stalled: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := jobs.NextPodWait(tt.wait, tt.kept, now, endsAt)
			if changed != tt.wantChanged || (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("NextPodWait() = %+v, %t, want %+v, %t", got, changed, tt.want, tt.wantChanged)
			}
		})
	}
}
