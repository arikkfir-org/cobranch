package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// RunStore keeps the runs the job controller runs (db/migrations/00021_jobs.sql) and their tokens
// (db/migrations/00027_run_tokens.sql): runner.Store on PostgreSQL. What it changes is Cobranch's own doing, which
// names nobody; each change of a run's state sets its job's annotation to match, as the job, in the same transaction.
type RunStore struct {
	db *DB
}

// NewRunStore returns the runs' store on pool's database.
func NewRunStore(pool *pgxpool.Pool) *RunStore {
	return &RunStore{db: newDB(pool)}
}

var _ runner.Store = (*RunStore)(nil)

// runRef is a run whose state just changed: what its job's annotation needs.
type runRef struct {
	ID, OrgID, RepoID, JobID uuid.UUID
	Sha, JobName             string
}

// Claim claims the queued run that waited longest and that no controller holds, until leaseUntil
// (runner.Store). A run whose definition doesn't decode fails, so that it isn't claimed again and again.
func (s *RunStore) Claim(ctx context.Context, leaseUntil time.Time) (runner.Run, bool, error) {
	row, err := s.db.Everywhere(controllerQueues).ClaimRun(ctx, leaseUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return runner.Run{}, false, nil
	}
	if err != nil {
		return runner.Run{}, false, fmt.Errorf("claiming a queued run: %w", err)
	}
	var job jobs.Job
	if err := json.Unmarshal(row.Definition, &job); err != nil {
		reason := "Cobranch can't read the job's definition: " + err.Error()
		if _, ferr := s.Finish(ctx, row.ID, jobs.StateFailed, reason); ferr != nil {
			return runner.Run{}, false, fmt.Errorf("failing run %s, whose definition doesn't decode: %w", row.ID, ferr)
		}
		return runner.Run{}, false, fmt.Errorf("decoding run %s's definition: %w", row.ID, err)
	}
	return runner.Run{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, JobID: row.JobID, Number: row.Number, JobName: row.JobName,
		OrgSlug: row.OrgSlug, RepoSlug: row.RepoSlug, SHA: row.Sha, Ref: row.Ref, Event: row.Trigger, Definition: job, QueuedAt: row.QueuedAt,
		StartFailedAt: row.StartFailedAt, StartAttemptCount: int(row.StartAttemptCount)}, true, nil
}

// Token records the run's token by its hash and hint, until expiresAt, replacing one made before (runner.Store).
func (s *RunStore) Token(ctx context.Context, runID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error {
	err := s.db.Everywhere(controllerQueues).InsertRunToken(ctx, queries.InsertRunTokenParams{RunID: runID, TokenHash: hash, Hint: hint, ExpiresAt: expiresAt})
	return wrapIf(err, "recording run "+runID.String()+"'s token")
}

// Defer puts a queued run off until until, its job's annotation saying why (runner.Store).
func (s *RunStore) Defer(ctx context.Context, runID uuid.UUID, until time.Time, reason string) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "putting the run off", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueueOfRun(ctx, runID); err != nil {
			return fmt.Errorf("locking run %s's repository's runs: %w", runID, err)
		}
		row, err := q.DeferRun(ctx, until, reason, runID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("putting run %s off: %w", runID, err)
		}
		in := code.AnnotationInput{Status: code.AnnotationPending, Summary: capitalize(reason)}
		return annotateRun(ctx, q, runRef(row), in, false)
	})
}

// FailStart keeps a queued run's failed start and puts the run off until it is tried again; once stalled, its job's
// annotation says it can't start yet (runner.Store).
func (s *RunStore) FailStart(ctx context.Context, runID uuid.UUID, failed jobs.FailedStart) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "keeping the run's failed start", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueueOfRun(ctx, runID); err != nil {
			return fmt.Errorf("locking run %s's repository's runs: %w", runID, err)
		}
		row, err := q.FailRunStart(ctx, queries.FailRunStartParams{ID: runID, RetryAt: failed.RetryAt, Reason: failed.Reason, Since: failed.Since,
			AttemptCount: int32(failed.AttemptCount), Error: failed.Error, Stalled: failed.Stalled})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !failed.Stalled) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("keeping run %s's failed start: %w", runID, err)
		}
		in := code.AnnotationInput{Status: code.AnnotationPending, Summary: "Can't start yet: " + failed.Reason}
		return annotateRun(ctx, q, runRef(row), in, false)
	})
}

// KeepPodWait keeps what a running run's pod waits for, nil to forget it; once stalled, its job's annotation says it
// can't start yet, and In progress again once forgotten (runner.Store).
func (s *RunStore) KeepPodWait(ctx context.Context, runID uuid.UUID, failed *jobs.FailedStart) error {
	params, in := queries.KeepRunPodWaitParams{ID: runID}, annotationOfState(jobs.StateRunning, "")
	if failed != nil {
		params = queries.KeepRunPodWaitParams{ID: runID, RetryAt: &failed.RetryAt, Reason: failed.Reason, Since: &failed.Since, Error: failed.Error,
			Stalled: failed.Stalled}
		in = code.AnnotationInput{Status: code.AnnotationPending, Summary: "Can't start yet: " + failed.Reason}
	}
	return s.db.Everywhere(controllerQueues).Transact(ctx, "keeping what the run's pod waits for", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueueOfRun(ctx, runID); err != nil {
			return fmt.Errorf("locking run %s's repository's runs: %w", runID, err)
		}
		row, err := q.KeepRunPodWait(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && failed != nil && !failed.Stalled) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("keeping what run %s's pod waits for: %w", runID, err)
		}
		return annotateRun(ctx, q, runRef(row), in, false)
	})
}

// MarkRunning marks a queued run running and its job's annotation In progress (runner.Store).
func (s *RunStore) MarkRunning(ctx context.Context, runID uuid.UUID) (bool, error) {
	marked := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "marking the run running", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueueOfRun(ctx, runID); err != nil {
			return fmt.Errorf("locking run %s's repository's runs: %w", runID, err)
		}
		row, err := q.MarkRunRunning(ctx, runID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("marking run %s running: %w", runID, err)
		}
		marked = true
		return annotateRun(ctx, q, runRef(row), annotationOfState(jobs.StateRunning, ""), true)
	})
	return marked, err
}

// Finish ends a run that hasn't ended, in state with reason, sets its job's annotation to match, works out the status
// of the branches at its commit again, and deletes its token (runner.Store).
func (s *RunStore) Finish(ctx context.Context, runID uuid.UUID, state jobs.State, reason string) (bool, error) {
	finished := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "ending the run", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueueOfRun(ctx, runID); err != nil {
			return fmt.Errorf("locking run %s's repository's runs: %w", runID, err)
		}
		if err := q.DeleteRunToken(ctx, runID); err != nil {
			return fmt.Errorf("deleting run %s's token: %w", runID, err)
		}
		row, err := q.FinishRun(ctx, string(state), reason, runID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("ending run %s: %w", runID, err)
		}
		finished = true
		return annotateRun(ctx, q, runRef(row), annotationOfState(state, reason), true)
	})
	return finished, err
}

// annotateRun sets the run's job's annotation on its commit to in, as the job, and when moved says the run started or
// ended, works out the status of the branches there again and queues the runs the annotation triggers, the run their
// cause. Another principal holding the annotation changes nothing: the run failed as it was queued then.
func annotateRun(ctx context.Context, q *queries.Queries, r runRef, in code.AnnotationInput, moved bool) error {
	takenBy, err := setJobAnnotation(ctx, q, r.OrgID, r.JobID, r.RepoID, r.Sha, r.JobName, in)
	if err != nil || !moved {
		return err
	}
	if err := restatusAt(ctx, q, r.RepoID, r.Sha); err != nil || takenBy != "" {
		return err
	}
	e := jobs.Event{Kind: jobs.EventAnnotation, RepoID: r.RepoID, SHA: r.Sha, Name: r.JobName, State: string(in.Status), ActorID: r.JobID,
		CauseRunID: r.ID}
	return queueBranchRuns(ctx, q, e)
}

// Running lists the runs of pods and scripts that run, each with the timeout its job declared (runner.Store).
func (s *RunStore) Running(ctx context.Context) ([]runner.Running, error) {
	rows, err := s.db.Everywhere(controllerQueues).RunningRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the running runs: %w", err)
	}
	return runningOf(rows)
}

// RunningWebhooks lists the webhook runs that run, waiting for their receivers to report (runner.Store).
func (s *RunStore) RunningWebhooks(ctx context.Context) ([]runner.Running, error) {
	rows, err := s.db.Everywhere(controllerQueues).RunningWebhookRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the running webhook runs: %w", err)
	}
	running := make([]queries.RunningRunsRow, 0, len(rows))
	for _, r := range rows {
		running = append(running, queries.RunningRunsRow(r))
	}
	return runningOf(running)
}

// runningOf is the running runs rows hold, each with its job's timeout.
func runningOf(rows []queries.RunningRunsRow) ([]runner.Running, error) {
	out := make([]runner.Running, 0, len(rows))
	for _, r := range rows {
		var job jobs.Job
		if err := json.Unmarshal(r.Definition, &job); err != nil {
			return nil, fmt.Errorf("decoding run %s's definition: %w", r.ID, err)
		}
		out = append(out, runner.Running{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, Number: r.Number, StartedAt: orZero(r.StartedAt),
			Timeout: time.Duration(job.Timeout), PodWait: startProblem(r.Reason, r.StartFailedAt, 0, nil, r.StartStalledAt), StepsStartedAt: r.StepsStartedAt})
	}
	return out, nil
}

// Runs finds those of ids that are runs: where each stands, and its repository (runner.Store).
func (s *RunStore) Runs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]runner.Standing, error) {
	rows, err := s.db.Everywhere(controllerQueues).RunsStanding(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the runs: %w", err)
	}
	out := make(map[uuid.UUID]runner.Standing, len(rows))
	for _, r := range rows {
		out[r.ID] = runner.Standing{RepoID: r.RepoID, State: jobs.State(r.State), EndedAt: r.EndedAt}
	}
	return out, nil
}

// Organizations answers which of ids are organizations still (runner.Store).
func (s *RunStore) Organizations(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	out, err := s.db.Everywhere(controllerQueues).OrganizationsAmong(ctx, ids)
	return out, wrapIf(err, "finding the organizations")
}

// Repositories answers which of ids are repositories still: maintenance deletes the logs of the others.
func (s *RunStore) Repositories(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	out, err := s.db.Everywhere(maintenance).RepositoriesLeft(ctx, ids)
	return out, wrapIf(err, "finding the repositories")
}

// DropTokens deletes the tokens of runs that ended without the controller, and those that expired (runner.Store).
func (s *RunStore) DropTokens(ctx context.Context) (int64, error) {
	n, err := s.db.Everywhere(controllerQueues).DeleteDeadRunTokens(ctx)
	return n, wrapIf(err, "deleting the tokens of ended runs")
}

// Scheduled lists the repositories whose default branch's /cobranch.yaml declares jobs with schedules, with those jobs
// (runner.Store).
func (s *RunStore) Scheduled(ctx context.Context) ([]runner.Scheduled, error) {
	rows, err := s.db.Everywhere(controllerQueues).ScheduledSettings(ctx, git.DefaultBranch)
	if err != nil {
		return nil, fmt.Errorf("listing the scheduled jobs: %w", err)
	}
	out := make([]runner.Scheduled, 0, len(rows))
	for _, r := range rows {
		var settings code.Settings
		if err := json.Unmarshal(r.Settings, &settings); err != nil {
			return nil, fmt.Errorf("decoding repository %s's settings: %w", r.RepoID, err)
		}
		scheduled := runner.Scheduled{RepoID: r.RepoID}
		for _, j := range settings.Jobs {
			if len(j.On.Schedule) > 0 {
				scheduled.Jobs = append(scheduled.Jobs, j)
			}
		}
		out = append(out, scheduled)
	}
	return out, nil
}

// QueueSlot records a slot of the schedule of the repository's job and queues the run it fires at the default
// branch's head, in one transaction that names nobody, unless a controller recorded the slot already (runner.Store).
func (s *RunStore) QueueSlot(ctx context.Context, repoID uuid.UUID, job string, slot time.Time) (bool, error) {
	queued := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "queueing a schedule's run", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		main, err := q.BranchSettings(ctx, repoID, git.DefaultBranch)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the default branch: %w", err)
		}
		repo, err := q.RepositoryByID(ctx, repoID)
		if err != nil {
			return fmt.Errorf("reading the repository: %w", err)
		}
		_, err = q.InsertScheduleSlot(ctx, queries.InsertScheduleSlotParams{RepoID: repoID, JobName: job, Slot: slot, OrgID: repo.OrgID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("recording the slot: %w", err)
		}
		queued = true
		_, err = queueRuns(ctx, q, jobs.Event{Kind: jobs.EventSchedule, RepoID: repoID, SHA: main.Head, Ref: "refs/heads/" + git.DefaultBranch,
			Name: job, Slot: slot.UTC()})
		return err
	})
	return queued, err
}

// DropSlots deletes the schedules' slots before a time (runner.Store).
func (s *RunStore) DropSlots(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.db.Everywhere(controllerQueues).DeleteScheduleSlots(ctx, before)
	return n, wrapIf(err, "deleting the schedules' old slots")
}

// KeepSteps keeps the run's steps as they stood when it ended, in place of any kept before, and when its first step
// started, unless it kept that already, in one transaction that names nobody (runner.Store).
func (s *RunStore) KeepSteps(ctx context.Context, runID uuid.UUID, steps []jobs.Step) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "keeping the run's steps", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.DeleteRunSteps(ctx, runID); err != nil {
			return fmt.Errorf("forgetting run %s's steps: %w", runID, err)
		}
		rows := make([]queries.InsertRunStepParams, len(steps))
		for i, step := range steps {
			rows[i] = queries.InsertRunStepParams{RunID: runID, Position: int32(i), Name: step.Name, State: string(step.State), //nolint:gosec // a pod holds far fewer than 2^31 containers
				ExitCode: step.ExitCode, Reason: step.Reason, StartedAt: step.StartedAt, EndedAt: step.EndedAt}
		}
		var firstErr error
		q.InsertRunStep(ctx, rows).Exec(func(i int, err error) {
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("keeping run %s's step %s: %w", runID, steps[i].Name, err)
			}
		})
		if firstErr != nil {
			return firstErr
		}
		if at := jobs.StepsStarted(steps); at != nil {
			return wrapIf(q.KeepRunStepsStart(ctx, runID, at), "keeping when run "+runID.String()+"'s first step started")
		}
		return nil
	})
}

// KeepStepsStart keeps when the run's first step started, unless it kept that already (runner.Store).
func (s *RunStore) KeepStepsStart(ctx context.Context, runID uuid.UUID, at time.Time) error {
	err := s.db.Everywhere(controllerQueues).KeepRunStepsStart(ctx, runID, &at)
	return wrapIf(err, "keeping when run "+runID.String()+"'s first step started")
}
