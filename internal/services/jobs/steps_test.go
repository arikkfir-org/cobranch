package jobs_test

import (
	"testing"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// TestStepsStarted finds when a run's earliest step started, and nothing while no step has.
func TestStepsStarted(t *testing.T) {
	at := func(seconds int) *time.Time {
		v := time.Date(2026, 12, 25, 12, 4, seconds, 0, time.UTC)
		return &v
	}
	tests := []struct {
		name  string
		steps []jobs.Step
		want  *time.Time
	}{
		{name: "no steps"},
		{name: "none started", steps: []jobs.Step{{Name: "cobranch-checkout"}, {Name: "build"}}},
		{name: "the first started", steps: []jobs.Step{{Name: "cobranch-checkout", StartedAt: at(5)}, {Name: "build"}}, want: at(5)},
		{name: "several started", steps: []jobs.Step{{Name: "cobranch-checkout", StartedAt: at(5)}, {Name: "build", StartedAt: at(9)}}, want: at(5)},
		{name: "a later step started earlier", steps: []jobs.Step{{Name: "restore", StartedAt: at(11)}, {Name: "postgres", StartedAt: at(10)}}, want: at(10)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := jobs.StepsStarted(tt.steps)
			if (got == nil) != (tt.want == nil) || (got != nil && !got.Equal(*tt.want)) {
				t.Errorf("StepsStarted() = %v, want %v", got, tt.want)
			}
		})
	}
}
