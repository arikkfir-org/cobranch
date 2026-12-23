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
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/taskrunner"
)

// TaskPodStore keeps the agents' tasks as the controller runs them: taskrunner.Store. Its changes are Cobranch's own,
// so its transactions name nobody, and the events of a task's states name its agent, which works it.
type TaskPodStore struct {
	db *DB
}

// NewTaskPodStore returns the tasks' store for the controller on pool's database.
func NewTaskPodStore(pool *pgxpool.Pool) *TaskPodStore {
	return &TaskPodStore{db: newDB(pool)}
}

var _ taskrunner.Store = (*TaskPodStore)(nil)

// startRow is a task to start a pod for, as ClaimTask and TaskToStart answer it.
type startRow struct {
	ID          uuid.UUID
	OrgID       uuid.UUID
	Number      int64
	AgentID     uuid.UUID
	OrgSlug     string
	Provider    *string
	Model       *string
	Image       string
	Secrets     []byte
	KeySecretID *uuid.UUID
	Cataloged   bool
	Attempt     int32
}

// taskToStart is the domain's view of a startRow.
func taskToStart(r startRow) (taskrunner.Task, error) {
	t := taskrunner.Task{ID: r.ID, OrgID: r.OrgID, AgentID: r.AgentID, Number: r.Number, OrgSlug: r.OrgSlug, KeyID: orNil(r.KeySecretID),
		Cataloged: r.Cataloged, Image: r.Image, PodCount: int(r.Attempt)}
	if r.Provider != nil && r.Model != nil {
		t.Provider, t.Model = *r.Provider, *r.Model
	}
	if err := json.Unmarshal(r.Secrets, &t.Secrets); err != nil {
		return taskrunner.Task{}, fmt.Errorf("reading task %s's agent's secrets: %w", r.ID, err)
	}
	return t, nil
}

// Claim claims the queued task that waited longest and that no controller holds, until leaseUntil (taskrunner.Store).
func (s *TaskPodStore) Claim(ctx context.Context, leaseUntil time.Time) (taskrunner.Task, bool, error) {
	r, err := s.db.Everywhere(controllerQueues).ClaimTask(ctx, leaseUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return taskrunner.Task{}, false, nil
	}
	if err != nil {
		return taskrunner.Task{}, false, fmt.Errorf("claiming a queued task: %w", err)
	}
	t, err := taskToStart(startRow(r))
	return t, err == nil, err
}

// Task finds a task that runs or waits, to start its pod again (taskrunner.Store).
func (s *TaskPodStore) Task(ctx context.Context, id uuid.UUID) (taskrunner.Task, error) {
	r, err := s.db.Everywhere(controllerQueues).TaskToStart(ctx, id)
	if err != nil {
		return taskrunner.Task{}, fmt.Errorf("finding task %s: %w", id, notFound(err))
	}
	return taskToStart(startRow(r))
}

// Token records a token of the task by its hash, until expiresAt (taskrunner.Store).
func (s *TaskPodStore) Token(ctx context.Context, taskID uuid.UUID, hash []byte, expiresAt time.Time) error {
	n, err := s.db.Everywhere(controllerQueues).InsertTaskToken(ctx, hash, expiresAt, taskID)
	switch {
	case err != nil:
		return fmt.Errorf("recording the task token: %w", err)
	case n == 0:
		return orgs.ErrNotFound
	}
	return nil
}

// Defer puts a queued task off until until (taskrunner.Store).
func (s *TaskPodStore) Defer(ctx context.Context, taskID uuid.UUID, until time.Time) error {
	if err := s.db.Everywhere(controllerQueues).DeferTask(ctx, until, taskID); err != nil {
		return fmt.Errorf("putting the task off: %w", err)
	}
	return nil
}

// MarkRunning marks a queued task running in its first pod, which started now, and works out again the status of the
// branches at a review task's head (taskrunner.Store).
func (s *TaskPodStore) MarkRunning(ctx context.Context, taskID uuid.UUID) (bool, error) {
	marked := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "marking the task running", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		r, err := q.MarkTaskRunning(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("marking the task running: %w", err)
		}
		if err := q.RecordTaskPod(ctx, 1, taskID); err != nil {
			return fmt.Errorf("recording the task's pod: %w", err)
		}
		marked = true
		if err := orgEvent(ctx, q, &r.OrgID, r.AgentID, "task.running", taskID, map[string]any{"number": r.Number}); err != nil {
			return err
		}
		return restatusReviewed(ctx, q, r.Kind, r.RepoID, r.Sha)
	})
	return marked, err
}

// LeaseRestart claims a task whose newest pod is pod, for this controller alone to start its next, until leaseUntil;
// false when another controller holds it, or started its next pod already (taskrunner.Store).
func (s *TaskPodStore) LeaseRestart(ctx context.Context, taskID uuid.UUID, pod int, leaseUntil time.Time) (bool, error) {
	_, err := s.db.Everywhere(controllerQueues).LeaseTaskRestart(ctx, leaseUntil, taskID, int32(pod)) //nolint:gosec // at most taskrunner.MaxPods
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("leasing the task's restart: %w", err)
	}
	return true, nil
}

// Started records that the task's pod numbered pod started now, which ends a stop (taskrunner.Store).
func (s *TaskPodStore) Started(ctx context.Context, taskID uuid.UUID, pod int) error {
	if err := s.db.Everywhere(controllerQueues).RecordTaskPod(ctx, int32(pod), taskID); err != nil { //nolint:gosec // a task has far fewer pods
		return fmt.Errorf("recording the task's pod: %w", err)
	}
	return nil
}

// Stop records that the task's pod numbered pod stops while the task waits, and answers whether it does: false when the
// task no longer waits, its pod stopped already, or a newer pod took its place (taskrunner.Store).
func (s *TaskPodStore) Stop(ctx context.Context, taskID uuid.UUID, pod int) (bool, error) {
	_, err := s.db.Everywhere(controllerQueues).StopTaskPod(ctx, taskID, int32(pod)) //nolint:gosec // a task has far fewer pods
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("stopping the task's pod: %w", err)
	}
	return true, nil
}

// Fail ends a task that hasn't ended Failed, for reason, and appends the change to its transcript, which no harness
// writes to any more; a review task's failure changes the status of the branches at its head (taskrunner.Store).
func (s *TaskPodStore) Fail(ctx context.Context, taskID uuid.UUID, reason string) (bool, error) {
	failed := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "failing the task", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		var err error
		failed, err = failTask(ctx, q, taskID, reason)
		return err
	})
	return failed, err
}

// Active lists the tasks that run or wait (taskrunner.Store).
func (s *TaskPodStore) Active(ctx context.Context) ([]taskrunner.ActiveTask, error) {
	rows, err := s.db.Everywhere(controllerQueues).ActiveTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the running tasks: %w", err)
	}
	out := make([]taskrunner.ActiveTask, 0, len(rows))
	for _, r := range rows {
		out = append(out, taskrunner.ActiveTask{ID: r.ID, OrgID: r.OrgID, Number: r.Number, State: agents.TaskState(r.State), StartedAt: r.StartedAt,
			Pod: int(r.Attempt), PodStartedAt: r.PodStartedAt, TokenAt: r.TokenAt, StateAt: r.StateAt, Stopped: r.Stopped, Stops: int(r.StopCount),
			Answered: r.Answered, PodWait: startProblem(r.WaitReason, r.WaitSince, 0, nil, r.WaitStalledAt)})
	}
	return out, nil
}

// KeepPodWait keeps what the task's pod numbered pod waits for, nil to forget it (taskrunner.Store).
func (s *TaskPodStore) KeepPodWait(ctx context.Context, taskID uuid.UUID, pod int, failed *jobs.FailedStart) error {
	params := queries.KeepTaskPodWaitParams{TaskID: taskID, Attempt: int32(pod)} //nolint:gosec // a task has far fewer pods
	if failed != nil {
		params.Since, params.Reason, params.Error, params.FailsAt, params.Stalled = &failed.Since, failed.Reason, failed.Error, &failed.RetryAt, failed.Stalled
	}
	return wrapIf(s.db.Everywhere(controllerQueues).KeepTaskPodWait(ctx, params), "keeping what task "+taskID.String()+"'s pod waits for")
}

// States answers the states of those of ids that are tasks (taskrunner.Store).
func (s *TaskPodStore) States(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]agents.TaskState, error) {
	rows, err := s.db.Everywhere(controllerQueues).TaskStates(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the tasks: %w", err)
	}
	out := make(map[uuid.UUID]agents.TaskState, len(rows))
	for _, r := range rows {
		out[r.ID] = agents.TaskState(r.State)
	}
	return out, nil
}
