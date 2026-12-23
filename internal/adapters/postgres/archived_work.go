package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// endArchivedWork ends, in the push worker's transaction, the work on each branch the claimed push archived
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Jobs, environments
// and tasks"): its runs that haven't ended, and its agent tasks, but those of whoever archived it, each cancelled for
// them, saying the branch was archived. A push whose pusher is gone archived for nobody known: Cobranch cancels.
// followPush runs it once the repository's run queue is locked, before the push's runs, so that a job the branch ran at
// a commit the push brings to another branch runs again there, and before the push's reviews, so that the branch's
// review tasks too are cancelled for whoever archived it.
func endArchivedWork(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	var updates []refUpdateJSON
	if err := json.Unmarshal(push.RefUpdates, &updates); err != nil {
		return fmt.Errorf("reading the push's ref updates: %w", err)
	}
	actor := auth.CobranchID
	if push.PusherID != nil {
		actor = *push.PusherID
	}
	for _, u := range updates {
		name, isBranch := git.Branch(u.Name)
		if !isBranch || u.New != git.ZeroSHA || u.Old == git.ZeroSHA {
			continue
		}
		if err := cancelArchivedRuns(ctx, q, push, actor, u.Name, git.Hidden(name)); err != nil {
			return err
		}
		if err := cancelArchivedTasks(ctx, q, push, actor, name, u.Old); err != nil {
			return err
		}
	}
	return nil
}

// cancelArchivedRuns cancels the runs on ref that haven't ended and were queued by the time push was recorded, for
// actor, failing their jobs' annotations, and works out again the status of the branches at their commits. Those of a
// hidden branch, such as a merge queue's candidate, say that it ended.
func cancelArchivedRuns(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow, actor uuid.UUID, ref string, hidden bool) error {
	why := "The branch was archived."
	if hidden {
		why = "The merge queue's candidate ended."
	}
	rows, err := q.CancelArchivedRuns(ctx, push.RepoID, ref, push.CommittedAt)
	if err != nil {
		return fmt.Errorf("cancelling the runs on %s: %w", ref, err)
	}
	for _, r := range rows {
		if _, err := setJobAnnotation(ctx, q, r.OrgID, r.JobID, push.RepoID, r.Sha, r.JobName, annotationOfState(jobs.StateCancelled, why)); err != nil {
			return err
		}
		if err := orgEvent(ctx, q, &r.OrgID, actor, "run.cancelled", r.ID, map[string]any{"repo": push.RepoID, "number": r.Number}); err != nil {
			return err
		}
		if err := restatusAt(ctx, q, push.RepoID, r.Sha); err != nil {
			return err
		}
	}
	return nil
}

// cancelArchivedTasks cancels the agent tasks on the branch of name that push archived at head, assigned by the time
// push was recorded, for actor, but actor's own; a branch no row stood for has none.
func cancelArchivedTasks(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow, actor uuid.UUID, name, head string) error {
	branchID, err := q.ArchivedBranchAt(ctx, push.RepoID, name, head)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("finding the archived branch %s: %w", name, err)
	}
	rows, err := q.CancelArchivedTasks(ctx, &actor, &branchID, push.CommittedAt)
	if err != nil {
		return fmt.Errorf("cancelling the tasks on branch %s: %w", name, err)
	}
	for _, t := range rows {
		if err := orgEvent(ctx, q, &t.OrgID, actor, "task.cancelled", t.ID, map[string]any{"number": t.Number}); err != nil {
			return err
		}
		if err := restatusReviewed(ctx, q, t.Kind, t.RepoID, t.Sha); err != nil {
			return err
		}
	}
	return nil
}
