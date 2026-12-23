package jobs

import (
	"errors"
	"time"
)

// How the controller tries a failed start again, and when it says so
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "A start that fails").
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

// What members read of a pod the cluster took and hasn't started, by what it waits for.
const (
	PodUnscheduled     = "The cluster has no node for its pod"
	PodImageUnpulled   = "The cluster can't pull an image of its pod"
	PodContainerUnmade = "The cluster can't create a container of its pod"
	PodWaitsOnCluster  = "Its pod waits for the cluster"
)

// StartProblem is what a queued run, a queued delivery or a waiting root of a delivery says of its start, which the
// controller tried and failed, and tries again, and what a running run or root says of its pod, which the cluster took
// and hasn't started. Its cause is often the installation's, so it reads the same to everyone who reads its subject;
// operators read the error itself.
type StartProblem struct {
	// Reason names the step that failed, or what the pod waits for, in Cobranch's words: never the cluster's own
	// message.
	Reason string
	// Since is when the start first failed, of the failures in a row, or when its pod was first seen waiting.
	Since time.Time
	// AttemptCount counts those failures; zero for a pod that waits, which the cluster starts by itself.
	AttemptCount int
	// RetryAt is when it is tried again, or when a pod that still waits fails its run, root or task.
	RetryAt time.Time
	// Stalled is whether it has failed, or waited, for StalledAfter.
	Stalled bool
}

// PodWait is why the cluster hasn't started a pod it took: no node fits it, an image can't be pulled, a container
// can't be created.
type PodWait struct {
	// Reason is one of Cobranch's sentences above, which members read.
	Reason string
	// Message is the cluster's own, which operators read.
	Message string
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

// NextPodWait is what to keep of a running run's or root's pod, which waits as wait says (nil when it doesn't), over
// kept, what is kept of it now (nil for nothing), at now: the failed start to keep, nil to forget it, and whether
// anything changed. A pod that still waits at endsAt fails what it runs, and one that has waited for StalledAfter is
// stalled, as a start that kept failing is.
func NextPodWait(wait *PodWait, kept *StartProblem, now, endsAt time.Time) (*FailedStart, bool) {
	if wait == nil {
		return nil, kept != nil
	}
	f := FailedStart{Error: wait.Message, StartProblem: StartProblem{Reason: wait.Reason, Since: now, RetryAt: endsAt}}
	if kept != nil {
		f.Since = kept.Since
	}
	f.Stalled = !now.Before(f.Since.Add(StalledAfter))
	return &f, kept == nil || kept.Reason != f.Reason || kept.Stalled != f.Stalled
}
