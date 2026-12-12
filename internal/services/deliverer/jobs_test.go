package deliverer_test

import (
	"testing"

	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/jobs"
)

// TestCommitJobs holds a delivery to its commit's jobs: it waits while one has yet to end, fails once one failed or
// was cancelled, and goes ahead when all succeeded or the commit ran none.
func TestCommitJobs(t *testing.T) {
	run := func(job string, state jobs.State) deliverer.JobRun { return deliverer.JobRun{Job: job, State: state} }
	tests := []struct {
		name        string
		runs        []deliverer.JobRun
		wantAwaits  string
		wantProblem string
	}{
		{name: "a commit that ran no jobs"},
		{name: "every job succeeded", runs: []deliverer.JobRun{run("ci/build", jobs.StateSucceeded), run("scan", jobs.StateSucceeded)}},
		{name: "a job waits for a member to start it", runs: []deliverer.JobRun{run("ci/build", jobs.StateWaiting)},
			wantAwaits: "waits for job ci/build"},
		{name: "jobs queued and running", wantAwaits: "waits for job ci/build, scan",
			runs: []deliverer.JobRun{run("scan", jobs.StateRunning), run("fmt", jobs.StateSucceeded), run("ci/build", jobs.StateQueued)}},
		{name: "a job failed", runs: []deliverer.JobRun{run("fmt", jobs.StateFailed), run("ci/build", jobs.StateSucceeded)},
			wantProblem: "job fmt failed: a commit is delivered once its jobs succeeded"},
		{name: "a job was cancelled", runs: []deliverer.JobRun{run("scan", jobs.StateCancelled)},
			wantProblem: "job scan was cancelled: a commit is delivered once its jobs succeeded"},
		{name: "a job failed while another runs", runs: []deliverer.JobRun{run("scan", jobs.StateRunning), run("fmt", jobs.StateFailed),
			run("ci/build", jobs.StateCancelled)},
			wantProblem: "job ci/build was cancelled, fmt failed: a commit is delivered once its jobs succeeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			awaits, problem := deliverer.CommitJobs(tt.runs)
			if awaits != tt.wantAwaits || problem != tt.wantProblem {
				t.Errorf("CommitJobs() = %q, %q, want %q, %q", awaits, problem, tt.wantAwaits, tt.wantProblem)
			}
		})
	}
}
