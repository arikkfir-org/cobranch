package jobs

import (
	"errors"
	"time"
)

// How the controller tries a failed start again, and when it says so
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.md, "A start that fails").
const (
	// firstStartRetry is how long after a start first failed it is tried again; each failure after it waits twice as
	// long as the one before, up to maxStartRetry, for as long as it stays queued.
	firstStartRetry = 15 * time.Second
	maxStartRetry   = time.Hour
	// StalledAfter is how long a start must have kept failing before its run, delivery or root is stalled: its lists
	// say it can't start, and whoever follows events hears it, once.
	StalledAfter = 10 * time.Minute
)

// What members read of a failed start, by the step that failed: CouldNotStart for a step that names none.
const (
	CouldNotStart            = "Cobranch couldn't start it"
	CouldNotPrepareNamespace = "Cobranch couldn't prepare this organization's job namespace"
	CouldNotCreatePod        = "Cobranch couldn't create its pod"
	CouldNotReachCluster     = "Cobranch couldn't reach the cluster"
)

// StartProblem is what a queued run, a queued delivery or a waiting root of a delivery says of its start, which the
// controller tried and failed, and tries again. Its cause is often the installation's, so it reads the same to
// everyone who reads its subject; operators read the error itself.
type StartProblem struct {
	// Reason names the step that failed, in Cobranch's words: never the cluster's own message.
	Reason string
	// Since is when the start first failed, of the failures in a row.
	Since time.Time
	// AttemptCount counts those failures.
	AttemptCount int
	// RetryAt is when it is tried again.
	RetryAt time.Time
	// Stalled is whether it has failed for StalledAfter.
	Stalled bool
}

// FailedStart is a failed start as a store keeps it: a StartProblem, and the error operators read.
type FailedStart struct {
	StartProblem
	// Error is the failure's own error, whole.
	Error string
}

// StartError is a failed step of a start, with the reason members read of it.
type StartError struct {
	Reason string
	Err    error
}

func (e *StartError) Error() string { return e.Err.Error() }
func (e *StartError) Unwrap() error { return e.Err }

// NextStart is the failed start of something whose start just failed with err at now, after attemptCount failures
// in a row since since (nil for none): tried again after firstStartRetry, then twice as long each time up to
// maxStartRetry, and once more when it has failed for StalledAfter, which is when it is stalled.
func NextStart(err error, now time.Time, since *time.Time, attemptCount int) FailedStart {
	f := FailedStart{Error: err.Error(), StartProblem: StartProblem{Reason: CouldNotStart, Since: now, AttemptCount: attemptCount + 1}}
	var step *StartError
	if errors.As(err, &step) {
		f.Reason = step.Reason
	}
	if since != nil {
		f.Since = *since
	}
	wait := maxStartRetry
	if f.AttemptCount <= 9 { // 15s doubled eight times is past an hour
		wait = min(firstStartRetry<<(f.AttemptCount-1), maxStartRetry)
	}
	f.RetryAt = now.Add(wait)
	stalledAt := f.Since.Add(StalledAfter)
	if f.Stalled = !now.Before(stalledAt); !f.Stalled && f.RetryAt.After(stalledAt) {
		f.RetryAt = stalledAt
	}
	return f
}
