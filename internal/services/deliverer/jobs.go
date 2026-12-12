package deliverer

import (
	"slices"
	"strings"

	"cobranch.dev/internal/services/jobs"
)

// JobRun is the newest run of one of the jobs of a delivery's commit: the job's name and the run's state.
type JobRun struct {
	Job   string
	State jobs.State
}

// CommitJobs says what a delivery of a commit does about the commit's jobs, given the newest run of each: the chain
// is commit, push, jobs, delivery, and a step that failed stops it. It answers awaits, naming the jobs still to
// end, for the delivery to wait, or problem, naming the jobs that failed or were cancelled, for it to fail without
// rendering, planning or applying anything; both are empty when every job succeeded, or the commit ran none. A job
// that failed counts before one still running: the delivery won't start whatever the others do.
func CommitJobs(runs []JobRun) (awaits, problem string) {
	var running, failed []string
	for _, r := range runs {
		switch r.State {
		case jobs.StateWaiting, jobs.StateQueued, jobs.StateRunning:
			running = append(running, r.Job)
		case jobs.StateFailed:
			failed = append(failed, r.Job+" failed")
		case jobs.StateCancelled:
			failed = append(failed, r.Job+" was cancelled")
		case jobs.StateSucceeded:
		}
	}
	slices.Sort(running)
	slices.Sort(failed)
	switch {
	case len(failed) > 0:
		return "", "job " + strings.Join(failed, ", ") + ": a commit is delivered once its jobs succeeded"
	case len(running) > 0:
		return "waits for job " + strings.Join(running, ", "), ""
	}
	return "", ""
}
