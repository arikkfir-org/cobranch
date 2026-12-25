package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// jobPrincipal finds the principal of the repository's job of name, making it on the job's first run. Two push
// workers may make the same job's at once: the second's insert, in a savepoint of the transaction it runs in, rolls
// back, and it finds the first's.
func jobPrincipal(ctx context.Context, q *queries.Queries, orgID, repoID uuid.UUID, name string) (uuid.UUID, error) {
	id, err := q.JobPrincipal(ctx, repoID, name)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, wrapIf(err, "finding job "+name)
	}
	if id, err = uuid.NewV7(); err != nil {
		return uuid.Nil, fmt.Errorf("making an ID: %w", err)
	}
	inserted := savepoint(ctx, "making job "+name+"'s principal", func(ctx context.Context, q *queries.Queries) error {
		return q.InsertJob(ctx, queries.InsertJobParams{ID: id, Name: name, OrgID: orgID, RepoID: repoID})
	})
	var conflict *ConflictError
	if errors.As(inserted, &conflict) {
		id, err = q.JobPrincipal(ctx, repoID, name)
		return id, wrapIf(err, "finding job "+name)
	}
	return id, inserted
}

// wrapIf wraps err with what was being done, or answers nil without one.
func wrapIf(err error, what string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}

// supersede cancels the job's runs that haven't ended on the new run's ref at other commits, but for those queued or
// running in a queue, and those in no queue when the new run is in one, as superseded by the run numbered number,
// failing their annotations there, whose branches' status it works out again.
func supersede(ctx context.Context, q *queries.Queries, r newRun, jobID uuid.UUID, number int64) error {
	reason := fmt.Sprintf("superseded by #%d", number)
	rows, err := q.SupersedeRuns(ctx, queries.SupersedeRunsParams{Reason: reason, JobID: jobID, Ref: r.event.Ref, Sha: r.event.SHA,
		SupersedingQueue: nullableString(r.job.Queue)})
	if err != nil {
		return fmt.Errorf("superseding job %s's runs: %w", r.job.Name, err)
	}
	for _, row := range rows {
		if _, err := setJobAnnotation(ctx, q, r.orgID, jobID, r.event.RepoID, row.Sha, r.job.Name, annotationOfState(jobs.StateCancelled, reason)); err != nil {
			return err
		}
		if err := restatusAt(ctx, q, r.event.RepoID, row.Sha); err != nil {
			return err
		}
	}
	return nil
}

// setJobAnnotation sets the job's annotation of name on the commit to in, as the job, unless another principal holds
// it there: then it changes nothing and names them.
func setJobAnnotation(ctx context.Context, q *queries.Queries, orgID, jobID, repoID uuid.UUID, sha, name string, in code.AnnotationInput) (string, error) {
	in.Name, in.Version = name, 0
	row, created, err := lockAnnotation(ctx, q, jobID, orgID, repoID, sha, in)
	switch {
	case err != nil || created:
		return "", err
	case row.Principal == nil:
		return "a principal who is gone", nil
	case row.Principal.ID != jobID:
		return row.Principal.DisplayName, nil
	case row.Status == in.Status && row.Summary == in.Summary && row.Link == in.Link:
		return "", nil
	}
	updatedAnnotation, err := q.UpdateAnnotation(ctx, queries.UpdateAnnotationParams{Status: string(in.Status), Summary: in.Summary, Link: in.Link, ID: row.ID})
	if err != nil {
		return "", fmt.Errorf("changing annotation %s: %w", name, err)
	}
	return "", annotationEvent(ctx, q, orgID, jobID, "set", repoID, annotationOf(updatedAnnotation, &row.Principal.DisplayName, &row.Principal.Username))
}

// insertRun records a run of the job its principal names, numbered number, in state for reason.
func insertRun(ctx context.Context, q *queries.Queries, r newRun, jobID uuid.UUID, number int64, state jobs.State, reason string) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("making an ID: %w", err)
	}
	trigger, err := json.Marshal(r.event)
	if err != nil {
		return fmt.Errorf("encoding the run's trigger: %w", err)
	}
	definition, err := json.Marshal(r.job)
	if err != nil {
		return fmt.Errorf("encoding the run's definition: %w", err)
	}
	var cause *uuid.UUID
	if r.event.CauseRunID != uuid.Nil {
		cause = &r.event.CauseRunID
	}
	if err := q.InsertRun(ctx, queries.InsertRunParams{ID: id, OrgID: r.orgID, RepoID: r.event.RepoID, Number: number, JobID: jobID,
		Sha: r.event.SHA, Ref: r.event.Ref, Trigger: trigger, CauseRunID: cause, Definition: definition, State: string(state),
		Reason: reason, Attempt: max(r.attempt, 1), RerunOf: r.rerunOf, StartedBy: r.by, Queue: nullableString(r.job.Queue)}); err != nil {
		return fmt.Errorf("queueing run #%d of job %s: %w", number, r.job.Name, err)
	}
	return nil
}

// Runs lists a page of the repository's runs that q's filters keep, newest first: at most q.Limit, numbered before
// q.Before unless it is 0 (code.Store).
func (s *CodeStore) Runs(ctx context.Context, repoID uuid.UUID, q code.RunsQuery) ([]code.Run, error) {
	rows, err := s.db.Of(Repositories, repoID).RunsOf(ctx, queries.RunsOfParams{RepoID: repoID, Before: q.Before, Sha: q.SHA, JobName: q.Job, Ref: refOf(q.Branch), BranchID: q.BranchID,
		States: statesOf(q.States), Query: q.Query, Lim: int32(q.Limit)})
	if err != nil {
		return nil, fmt.Errorf("listing the runs: %w", err)
	}
	out := make([]code.Run, 0, len(rows))
	for _, r := range rows {
		run, err := runOf(ctx, s.db.Of(Repositories, repoID).Queries, r.JobRun, r.JobName, r.StartedByName, r.StartedByUsername)
		if err != nil {
			return nil, err
		}
		run.CausedBy = actorOf(r.CausedByID, r.CausedByName, r.CausedByUsername, r.CausedByKind)
		out = append(out, run)
	}
	if err := withTasks(ctx, s.db.Of(Repositories, repoID), out); err != nil {
		return nil, err
	}
	return out, nil
}

// withTasks sets the number of its agent's task on each of runs that has one, for a member: a visitor reads no agent's
// work, which their role may not read at all, so their runs show none.
func withTasks(ctx context.Context, scope Scope, runs []code.Run) error {
	if auth.Visiting(ctx) || len(runs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(runs))
	for i, r := range runs {
		ids[i] = r.ID
	}
	rows, err := scope.RunTasks(ctx, ids)
	if err != nil {
		return fmt.Errorf("reading the runs' tasks: %w", err)
	}
	numbers := make(map[uuid.UUID]int64, len(rows))
	for _, r := range rows {
		numbers[r.RunID] = r.Number
	}
	for i := range runs {
		runs[i].TaskNumber = numbers[runs[i].ID]
	}
	return nil
}

// CountRuns counts the repository's runs that q's filters keep, whatever its page (code.Store).
func (s *CodeStore) CountRuns(ctx context.Context, repoID uuid.UUID, q code.RunsQuery) (int, error) {
	n, err := s.db.Of(Repositories, repoID).CountRuns(ctx, queries.CountRunsParams{RepoID: repoID, Sha: q.SHA, JobName: q.Job, Ref: refOf(q.Branch), BranchID: q.BranchID, States: statesOf(q.States),
		Query: q.Query})
	if err != nil {
		return 0, fmt.Errorf("counting the runs: %w", err)
	}
	return int(n), nil
}

// refOf is a branch's ref in full, or "" for none.
func refOf(branch string) string {
	if branch == "" {
		return ""
	}
	return "refs/heads/" + branch
}

// statesOf is states as the queries take them.
func statesOf(states []jobs.State) []string {
	out := make([]string, 0, len(states))
	for _, s := range states {
		out = append(out, string(s))
	}
	return out
}

// Run finds one of the repository's runs by number, or repos.ErrNotFound (code.Store).
func (s *CodeStore) Run(ctx context.Context, repoID uuid.UUID, number int64) (code.Run, error) {
	row, err := s.db.Of(Repositories, repoID).RunByNumber(ctx, repoID, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.Run{}, repos.ErrNotFound
	}
	if err != nil {
		return code.Run{}, fmt.Errorf("finding run #%d: %w", number, err)
	}
	run, err := runOf(ctx, s.db.Of(Repositories, repoID).Queries, row.JobRun, row.JobName, row.StartedByName, row.StartedByUsername)
	if err != nil {
		return code.Run{}, err
	}
	run.CausedBy = actorOf(row.CausedByID, row.CausedByName, row.CausedByUsername, row.CausedByKind)
	runs := []code.Run{run}
	if err := withTasks(ctx, s.db.Of(Repositories, repoID), runs); err != nil {
		return code.Run{}, err
	}
	return runs[0], nil
}

// RunSteps lists the steps the controller kept of an ended run, in the order they ran; none when it kept none
// (code.Store).
func (s *CodeStore) RunSteps(ctx context.Context, runID uuid.UUID) ([]jobs.Step, error) {
	rows, err := s.db.Of(JobRuns, runID).RunSteps(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("listing run %s's steps: %w", runID, err)
	}
	steps := make([]jobs.Step, len(rows))
	for i, r := range rows {
		steps[i] = jobs.Step{Name: r.Name, State: jobs.StepState(r.State), ExitCode: r.ExitCode, Reason: r.Reason, StartedAt: r.StartedAt, EndedAt: r.EndedAt}
	}
	return steps, nil
}

// CancelRun cancels a run that hasn't ended, for actor, in one transaction that acts for actor: its job's annotation
// fails naming them, event run.cancelled names the run, and the branches at its commit get their status worked out
// again (code.Store).
func (s *CodeStore) CancelRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	err := s.db.Of(Repositories, repoID).Transact(ctx, "cancelling the run", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueue(ctx, repoID); err != nil { // first, before the run, as every transaction that locks one
			return fmt.Errorf("locking the repository's runs: %w", err)
		}
		row, err := runForUpdate(ctx, q, repoID, number)
		if err != nil {
			return err
		}
		if !jobs.State(row.JobRun.State).Active() {
			return code.ErrRunEnded
		}
		name, err := q.PrincipalName(ctx, actor)
		if err != nil {
			return fmt.Errorf("naming who cancels: %w", err)
		}
		reason := "cancelled by " + name
		if err := q.EndRun(ctx, string(jobs.StateCancelled), reason, row.JobRun.ID); err != nil {
			return fmt.Errorf("cancelling run #%d: %w", number, err)
		}
		r := row.JobRun
		if _, err := setJobAnnotation(ctx, q, r.OrgID, r.JobID, repoID, r.Sha, row.JobName, annotationOfState(jobs.StateCancelled, reason)); err != nil {
			return err
		}
		if err := orgEvent(ctx, q, &r.OrgID, actor, "run.cancelled", r.ID, map[string]any{"repo": repoID, "number": number}); err != nil {
			return err
		}
		return restatusAt(ctx, q, repoID, r.Sha)
	})
	if err != nil {
		return code.Run{}, err
	}
	return s.Run(ctx, repoID, number)
}

// StartRun queues a waiting run for actor, at the back of its queue if it is in one, in one transaction that acts for
// actor and appends event run.started; its job's annotation stays Pending, now Queued or waiting its turn (code.Store).
func (s *CodeStore) StartRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	err := s.db.Of(Repositories, repoID).Transact(ctx, "starting the run", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueue(ctx, repoID); err != nil { // first, before the run, as every transaction that locks one
			return fmt.Errorf("locking the repository's runs: %w", err)
		}
		row, err := runForUpdate(ctx, q, repoID, number)
		if err != nil {
			return err
		}
		r := row.JobRun
		if jobs.State(r.State) != jobs.StateWaiting {
			return code.ErrRunNotWaiting
		}
		annotation, err := runAnnotation(ctx, q, repoID, derefString(r.Queue), jobs.StateQueued, "")
		if err != nil {
			return err
		}
		if err := q.StartWaitingRun(ctx, &actor, r.ID); err != nil {
			return fmt.Errorf("starting run #%d: %w", number, err)
		}
		if _, err := setJobAnnotation(ctx, q, r.OrgID, r.JobID, repoID, r.Sha, row.JobName, annotation); err != nil {
			return err
		}
		return orgEvent(ctx, q, &r.OrgID, actor, "run.started", r.ID, map[string]any{"repo": repoID, "number": number})
	})
	if err != nil {
		return code.Run{}, err
	}
	return s.Run(ctx, repoID, number)
}

// RerunRun queues an ended run's definition again at its commit and ref, as the next attempt of the run its attempts
// started from, for actor, in one transaction that acts for actor: it sets its job's annotation as it queues, appends
// event run.rerun and works out the status of the branches at its commit again. It supersedes nothing: a member
// chose this commit. A repository or organization being deleted gets no re-run: repos.ErrNotFound (code.Store).
func (s *CodeStore) RerunRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	var rerun int64
	err := s.db.Of(Repositories, repoID).Transact(ctx, "re-running the run", actor, func(ctx context.Context, q *queries.Queries) error {
		live, err := liveRepository(ctx, q, repoID)
		if err != nil {
			return err
		}
		if !live {
			return repos.ErrNotFound
		}
		if err := q.LockRunQueue(ctx, repoID); err != nil {
			return fmt.Errorf("locking the repository's runs: %w", err)
		}
		row, err := runForUpdate(ctx, q, repoID, number)
		if err != nil {
			return err
		}
		r, err := rerunOf(ctx, q, row, actor)
		if err != nil {
			return err
		}
		if rerun, err = q.NextRunNumber(ctx, repoID); err != nil {
			return fmt.Errorf("numbering the run: %w", err)
		}
		if err := recordRun(ctx, q, r, row.JobRun.JobID, rerun); err != nil {
			return err
		}
		details := map[string]any{"repo": repoID, "number": rerun, "of": number}
		if err := orgEvent(ctx, q, &r.orgID, actor, "run.rerun", row.JobRun.ID, details); err != nil {
			return err
		}
		return restatusAt(ctx, q, repoID, row.JobRun.Sha)
	})
	if err != nil {
		return code.Run{}, err
	}
	return s.Run(ctx, repoID, rerun)
}

// rerunOf is the run that re-runs an ended run, for actor: its trigger and definition, the next attempt of the run its
// attempts started from, within the default branch's ceiling now; code.ErrRunActive while it, or another run of its
// job at its commit, hasn't ended.
func rerunOf(ctx context.Context, q *queries.Queries, row queries.RunForUpdateRow, actor uuid.UUID) (newRun, error) {
	old := row.JobRun
	if jobs.State(old.State).Active() {
		return newRun{}, code.ErrRunActive
	}
	switch _, err := q.ActiveRunAt(ctx, old.JobID, old.Sha); {
	case err == nil:
		return newRun{}, code.ErrRunActive
	case !errors.Is(err, pgx.ErrNoRows):
		return newRun{}, fmt.Errorf("finding job %s's runs at %s: %w", row.JobName, old.Sha, err)
	}
	r := newRun{orgID: old.OrgID, ceiling: jobs.DefaultCeiling, rerunOf: &old.ID, by: &actor}
	if old.RerunOf != nil {
		r.rerunOf = old.RerunOf
	}
	if err := json.Unmarshal(old.Trigger, &r.event); err != nil {
		return newRun{}, fmt.Errorf("decoding run #%d's trigger: %w", old.Number, err)
	}
	if err := json.Unmarshal(old.Definition, &r.job); err != nil {
		return newRun{}, fmt.Errorf("decoding run #%d's definition: %w", old.Number, err)
	}
	r.event.RepoID, r.event.SHA, r.event.Ref, r.event.CauseRunID = old.RepoID, old.Sha, old.Ref, uuid.Nil
	if old.CauseRunID != nil {
		r.event.CauseRunID = *old.CauseRunID
	}
	attempt, err := q.NextAttempt(ctx, *r.rerunOf)
	if err != nil {
		return newRun{}, fmt.Errorf("counting run #%d's attempts: %w", old.Number, err)
	}
	r.attempt = attempt
	main, err := mainSettings(ctx, q, old.RepoID)
	r.ceiling = main.Repository.Ceiling
	return r, err
}

// RunJob queues a run of the job of name that the branch's head declares, with a manual trigger, at that head, for
// actor, in one transaction that acts for actor and appends event job.run (code.Store).
func (s *CodeStore) RunJob(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, branch, job string) (code.Run, error) {
	var number int64
	err := s.db.Of(Repositories, repoID).Transact(ctx, "running the job", actor, func(ctx context.Context, q *queries.Queries) error {
		head, settings, err := settingsOf(ctx, q, repoID, branch)
		if err != nil {
			return err
		}
		i := -1
		if settings != nil {
			i = slices.IndexFunc(settings.Jobs, func(j jobs.Job) bool { return j.Name == job })
		}
		switch {
		case i < 0:
			return repos.ErrNotFound
		case settings.Jobs[i].On.Manual == nil:
			return code.ErrNotManual
		}
		queuedRunNumbers, err := queueRuns(ctx, q, jobs.Event{Kind: jobs.EventManual, RepoID: repoID, SHA: head, Ref: "refs/heads/" + branch,
			Name: job, ActorID: actor})
		if err != nil {
			return err
		}
		if len(queuedRunNumbers) == 0 {
			return code.ErrRunActive
		}
		number = queuedRunNumbers[0]
		return repoEvent(ctx, q, repoID, actor, "job.run", map[string]any{"repo": repoID, "number": number, "job": job, "branch": branch})
	})
	if err != nil {
		return code.Run{}, err
	}
	return s.Run(ctx, repoID, number)
}

// PostEvent queues the runs of the default branch's jobs that follow the event, at the head of the branch it names,
// for actor, in one transaction that acts for actor and appends event event.posted, and answers them (code.Store).
func (s *CodeStore) PostEvent(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, in code.EventInput) ([]code.Run, error) {
	var queuedRunNumbers []int64
	err := s.db.Of(Repositories, repoID).Transact(ctx, "posting the event", actor, func(ctx context.Context, q *queries.Queries) error {
		head, err := q.BranchSettings(ctx, repoID, in.Branch)
		if errors.Is(err, pgx.ErrNoRows) {
			return &orgs.ValidationError{Field: "branch", Code: "branch.unknown", Message: "the repository has no live branch of this name"}
		}
		if err != nil {
			return fmt.Errorf("reading branch %s: %w", in.Branch, err)
		}
		queuedRunNumbers, err = queueRuns(ctx, q, jobs.Event{Kind: jobs.EventPosted, RepoID: repoID, SHA: head.Head, Ref: "refs/heads/" + in.Branch,
			Name: in.Name, ActorID: actor, Data: in.Data})
		if err != nil {
			return err
		}
		return repoEvent(ctx, q, repoID, actor, "event.posted", map[string]any{"repo": repoID, "name": in.Name, "branch": in.Branch, "runs": queuedRunNumbers})
	})
	if err != nil {
		return nil, err
	}
	out := make([]code.Run, 0, len(queuedRunNumbers))
	for _, n := range queuedRunNumbers {
		r, err := s.Run(ctx, repoID, n)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// repoEvent appends an event of the repository's organization, about the repository.
func repoEvent(ctx context.Context, q *queries.Queries, repoID, actor uuid.UUID, kind string, details map[string]any) error {
	repo, err := q.RepositoryByID(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading the repository: %w", err)
	}
	return orgEvent(ctx, q, &repo.OrgID, actor, kind, repoID, details)
}

// runForUpdate finds a run by number and locks it, or answers repos.ErrNotFound.
func runForUpdate(ctx context.Context, q *queries.Queries, repoID uuid.UUID, number int64) (queries.RunForUpdateRow, error) {
	row, err := q.RunForUpdate(ctx, repoID, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, repos.ErrNotFound
	}
	if err != nil {
		return row, fmt.Errorf("finding run #%d: %w", number, err)
	}
	return row, nil
}

// startProblem is the failed start a row keeps, which failed first at since and is tried again at retryAt: nil for
// none.
func startProblem(reason string, since *time.Time, attemptCount int32, retryAt, stalledAt *time.Time) *jobs.StartProblem {
	if since == nil {
		return nil
	}
	return &jobs.StartProblem{Reason: reason, Since: *since, AttemptCount: int(attemptCount), RetryAt: orZero(retryAt), Stalled: stalledAt != nil}
}

// runOf is the domain's view of a job_runs row, with its job's name and the display name and username of who started
// it, if anyone; the number of the run that caused it is read when there is one.
func runOf(ctx context.Context, q *queries.Queries, r queries.JobRun, job string, startedBy, startedByUsername *string) (code.Run, error) {
	out := code.Run{ID: r.ID, RepoID: r.RepoID, OrgID: r.OrgID, Number: r.Number, Job: code.Principal{ID: r.JobID, DisplayName: job}, SHA: r.Sha, Ref: r.Ref,
		State: jobs.State(r.State), Reason: r.Reason, StartedBy: principalOf(r.StartedBy, startedBy, startedByUsername), QueuedAt: r.QueuedAt,
		StartedAt: r.StartedAt, StepsStartedAt: r.StepsStartedAt, EndedAt: r.EndedAt, IDTokensIssued: r.IDTokensIssued, Version: r.Version,
		StartProblem: startProblem(r.Reason, r.StartFailedAt, r.StartAttemptCount, r.LeaseUntil, r.StartStalledAt)}
	if err := json.Unmarshal(r.Trigger, &out.Trigger); err != nil {
		return code.Run{}, fmt.Errorf("decoding run #%d's trigger: %w", r.Number, err)
	}
	out.Trigger.RepoID = r.RepoID
	if err := json.Unmarshal(r.Definition, &out.Definition); err != nil {
		return code.Run{}, fmt.Errorf("decoding run #%d's definition: %w", r.Number, err)
	}
	if r.CauseRunID != nil {
		cause, err := q.RunNumber(ctx, *r.CauseRunID)
		if err != nil {
			return code.Run{}, fmt.Errorf("finding run #%d's cause: %w", r.Number, err)
		}
		out.CauseRun = cause
	}
	out.Attempt = r.Attempt
	if r.RerunOf != nil {
		first, err := q.RunNumber(ctx, *r.RerunOf)
		if err != nil {
			return code.Run{}, fmt.Errorf("finding the run run #%d re-runs: %w", r.Number, err)
		}
		out.RerunOf = first
	}
	return out, waitingTurn(ctx, q, r, &out)
}

// waitingTurn has a queued run of a queue that waits for another say for which: its reason names the run ahead of it
// and the queue, worked out as it is read, so it holds however the runs ahead end. A run with none ahead keeps its own
// reason, such as waiting for room in the organization's quota.
func waitingTurn(ctx context.Context, q *queries.Queries, r queries.JobRun, run *code.Run) error {
	if r.Queue == nil || jobs.State(r.State) != jobs.StateQueued {
		return nil
	}
	ahead, err := q.RunAhead(ctx, queries.RunAheadParams{RepoID: r.RepoID, Queue: *r.Queue, ID: r.ID, QueuedAt: r.QueuedAt, Number: r.Number})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("finding the run ahead of run #%d in queue %s: %w", r.Number, *r.Queue, err)
	}
	run.Reason = fmt.Sprintf("waits for #%d in queue %s", ahead, *r.Queue)
	return nil
}
