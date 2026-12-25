package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/jobs"
)

// lateSlack is how long past its timeout a run's pod may stay unended before the controller ends the run itself: the
// pod's own deadline counts from when its node takes it, and one never scheduled has none.
const lateSlack = 5 * time.Minute

// Follow ends the runs whose pods ended, vanished or outlived their timeouts, keeping their logs and removing their
// pods, the webhook runs whose receivers didn't report within theirs, and the runs of agents as their tasks end. A run
// it fails to follow is followed again on the next pass; Follow goes on with the rest and answers what failed.
func (s *Service) Follow(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "runner.Service.Follow")
	defer span.End()
	defer func() { record(span, err) }()
	running, err := s.store.Running(ctx)
	if err != nil {
		return fmt.Errorf("listing the running runs: %w", err)
	}
	span.SetAttributes(attribute.Int("cobranch.runs.count", len(running)))
	byOrg := map[uuid.UUID][]Running{}
	for _, r := range running {
		byOrg[r.OrgID] = append(byOrg[r.OrgID], r)
	}
	errs := []error{s.expireWebhooks(ctx), s.followTasks(ctx)}
	for orgID, runs := range byOrg {
		pods, err := s.cluster.Pods(ctx, orgID)
		if err != nil {
			errs = append(errs, fmt.Errorf("listing organization %s's pods: %w", orgID, err))
			continue
		}
		for _, r := range runs {
			pod, ok := pods[r.ID]
			if err := s.follow(ctx, r, pod, ok); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// follow ends r as its pod, which ok says it has, ended: Succeeded or Failed with the pod, Failed when the pod vanished
// or the run outlived its timeout, and leaves it running otherwise.
func (s *Service) follow(ctx context.Context, r Running, pod Pod, ok bool) error {
	elapsed := s.now().Sub(r.StartedAt)
	timeout := s.timeout(jobs.Job{Timeout: jobs.Duration(r.Timeout)})
	switch {
	case !ok && elapsed < s.settings.VanishGrace:
		return nil
	case !ok:
		return s.end(ctx, r, pod, jobs.StateFailed, "its pod vanished")
	case pod.Outcome == Succeeded:
		return s.end(ctx, r, pod, jobs.StateSucceeded, "succeeded")
	case pod.Outcome == Failed:
		return s.end(ctx, r, pod, jobs.StateFailed, pod.Reason)
	case elapsed > timeout+lateSlack:
		return s.end(ctx, r, pod, jobs.StateFailed, "timed out after "+timeout.String()+" without its pod running")
	}
	if err := s.keepStepsStart(ctx, r, pod); err != nil {
		return err
	}
	failed, changed := jobs.NextPodWait(pod.Wait, r.PodWait, s.now(), r.StartedAt.Add(timeout+lateSlack))
	if !changed {
		return nil
	}
	return wrapIf(s.store.KeepPodWait(ctx, r.ID, failed), "keeping what run "+r.ID.String()+"'s pod waits for")
}

// keepStepsStart keeps when r's first step started, once its pod says one did, so the run's page can tell how long it
// waited while it still runs.
func (s *Service) keepStepsStart(ctx context.Context, r Running, pod Pod) error {
	at := jobs.StepsStarted(pod.Steps)
	if r.StepsStartedAt != nil || at == nil {
		return nil
	}
	return wrapIf(s.store.KeepStepsStart(ctx, r.ID, *at), "keeping when run "+r.ID.String()+"'s first step started")
}

// end keeps the run's pod's steps and logs, ends the run in state with reason unless it ended already, and removes its
// pod. It settles the run's artifacts before it ends the run.
func (s *Service) end(ctx context.Context, r Running, pod Pod, state jobs.State, reason string) error {
	if err := s.keep(ctx, r.OrgID, r.RepoID, r.ID, pod, s.now()); err != nil {
		return err
	}
	if err := s.keepArtifacts(ctx, r.RepoID, r.ID, state == jobs.StateSucceeded); err != nil {
		return err
	}
	if _, err := s.store.Finish(ctx, r.ID, state, reason); err != nil {
		return fmt.Errorf("ending run %s: %w", r.ID, err)
	}
	if err := s.cluster.Remove(ctx, r.OrgID, r.ID); err != nil {
		return fmt.Errorf("removing run %s's pod: %w", r.ID, err)
	}
	return nil
}

// keep keeps what the run's pod leaves once it goes: each of its containers' logs, in the archive, which the scanner
// then searches, and then its steps as they stand at the run's end, in the store. A step still running then, as in a
// pod that outlived its run's timeout or whose run a member cancelled, is kept as stopped (stopped). A pod that vanished
// leaves neither. The steps come last because keeping them tells the repository's publication check that what it read
// changed: a check that began before then goes stale, and one that begins after finds the logs in the archive.
func (s *Service) keep(ctx context.Context, orgID, repoID, runID uuid.UUID, pod Pod, end time.Time) error {
	logs, err := s.cluster.Logs(ctx, orgID, runID, s.settings.LogLimit)
	if err != nil {
		return fmt.Errorf("reading run %s's logs: %w", runID, err)
	}
	for _, container := range sortedKeys(logs) {
		if err := s.archive.Put(ctx, repoID, runID, container, logs[container]); err != nil {
			return fmt.Errorf("keeping run %s's %s log: %w", runID, container, err)
		}
	}
	if s.scanner != nil {
		if err := s.scanner.Scan(ctx, orgID, repoID, runID, logs); err != nil {
			// The logs are kept whether or not they could be searched, and the run ends as its pod did.
			slog.ErrorContext(ctx, "Searching a run's logs for secrets failed", "run", runID, "error", err)
		}
	}
	if len(pod.Steps) > 0 {
		if err := s.store.KeepSteps(ctx, runID, stopped(pod.Steps, end)); err != nil {
			return fmt.Errorf("keeping run %s's steps: %w", runID, err)
		}
	}
	return nil
}

// Sweep cleans up after what Follow doesn't see: it removes the pods of runs that ended otherwise (a member cancelled
// them, a newer run superseded them), keeping their logs, and of runs that are gone, deletes the namespaces of
// organizations that are gone, the tokens of runs that ended or expired, and the schedules' old slots. It answers what failed, having gone on
// with the rest.
func (s *Service) Sweep(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "runner.Service.Sweep")
	defer span.End()
	defer func() { record(span, err) }()
	droppedCount, err := s.store.DropTokens(ctx)
	if err != nil {
		return fmt.Errorf("deleting the tokens of ended runs: %w", err)
	}
	droppedSlotCount, err := s.store.DropSlots(ctx, s.now().Add(-slotsKept))
	if err != nil {
		return fmt.Errorf("deleting the schedules' old slots: %w", err)
	}
	span.SetAttributes(attribute.Int64("cobranch.run_tokens.dropped", droppedCount), attribute.Int64("cobranch.slots.dropped", droppedSlotCount))
	orgs, err := s.cluster.Namespaces(ctx)
	if err != nil {
		return fmt.Errorf("listing the job namespaces: %w", err)
	}
	liveOrgIDs, err := s.store.Organizations(ctx, orgs)
	if err != nil {
		return fmt.Errorf("finding the job namespaces' organizations: %w", err)
	}
	var errs []error
	for _, orgID := range orgs {
		if !slices.Contains(liveOrgIDs, orgID) {
			if err := s.cluster.Drop(ctx, orgID); err != nil {
				errs = append(errs, fmt.Errorf("deleting organization %s's job namespace: %w", orgID, err))
			}
			continue
		}
		if err := s.sweep(ctx, orgID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(append(errs, s.settleArtifacts(ctx))...)
}

// sweep removes the organization's pods of runs that ended or are gone, keeping the ended ones' steps and logs. A
// queued run's pod stays: a controller is starting it.
func (s *Service) sweep(ctx context.Context, orgID uuid.UUID) error {
	pods, err := s.cluster.Pods(ctx, orgID)
	if err != nil || len(pods) == 0 {
		return wrapIf(err, "listing organization "+orgID.String()+"'s pods")
	}
	ids := make([]uuid.UUID, 0, len(pods))
	for id := range pods {
		ids = append(ids, id)
	}
	runs, err := s.store.Runs(ctx, ids)
	if err != nil {
		return fmt.Errorf("finding organization %s's runs: %w", orgID, err)
	}
	var errs []error
	for _, id := range ids {
		run, ok := runs[id]
		switch {
		case ok && run.State.Active():
			continue
		case ok:
			if err := s.keep(ctx, orgID, run.RepoID, id, pods[id], s.endOf(run)); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := s.cluster.Remove(ctx, orgID, id); err != nil {
			errs = append(errs, fmt.Errorf("removing run %s's pod: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// stoppedReason is the reason of a step still running when its run ended, which removing its pod stops.
const stoppedReason = "Stopped when its run ended"

// stopped answers steps with those still running marked failed at end, as their run's end stops them: a run that
// timed out or was cancelled ends while its pod still runs, and its steps are kept before the pod is removed. A step
// that started after end ends as it started.
func stopped(steps []jobs.Step, end time.Time) []jobs.Step {
	out := slices.Clone(steps)
	for i, step := range out {
		if step.State != jobs.StepRunning {
			continue
		}
		at := end
		if step.StartedAt != nil && step.StartedAt.After(at) {
			at = *step.StartedAt
		}
		out[i].State, out[i].Reason, out[i].EndedAt = jobs.StepFailed, stoppedReason, &at
	}
	return out
}

// endOf is when run ended, or now for one the store keeps no end for.
func (s *Service) endOf(run Standing) time.Time {
	if run.EndedAt != nil {
		return *run.EndedAt
	}
	return s.now()
}

// wrapIf wraps err with what was being done, or answers nil without one.
func wrapIf(err error, what string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
