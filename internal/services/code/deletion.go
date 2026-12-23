package code

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// TasksAtWorkError is the deletion for good of an archived branch that agent tasks still work on, which Cobranch
// makes once they end: the branch's name, the tasks, lowest number first, as archiving's refusal names them, and the
// words its requester sees.
type TasksAtWorkError struct {
	Branch  string
	Tasks   []TaskAtWork
	Message string
}

// Error is the refusal as a sentence, which the APIs answer as its detail and the Console shows as it is.
func (e *TasksAtWorkError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("%s at work on %s", taskCount(len(e.Tasks)), e.Branch)
	}
	return e.Message
}

// nameFor names the tasks as reader may see them, a task private to another by its number and agent only, and words
// the refusal with them.
func (e *TasksAtWorkError) nameFor(reader uuid.UUID) {
	var names string
	e.Tasks, names = nameTasks(e.Tasks, reader)
	ending := "they end"
	if len(e.Tasks) == 1 {
		ending = "the task ends"
	}
	e.Message = fmt.Sprintf("%s at work on %s: %s. Delete it once %s.", taskCount(len(e.Tasks)), e.Branch, names, ending)
}

// DeleteTasksAtWork is the code of a *TasksAtWorkError's refusal, the one archiving's refusal of a branch tasks are at
// work on has.
const DeleteTasksAtWork = "branch.tasks_at_work"

// DeleteArchivedBranch deletes one of the repository's archived branches for good for v, at head, the head they saw, or
// at whatever head it has for "" (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx,
// "Deleting for good"). Its record goes: its row, its conversation, its issue link and the Viewed marks on it; event
// branch.deleted keeps its name, its head, who deleted it and when. What hangs from its commits stays with them, its
// reviews, annotations and runs, and so do its deliveries and its agents' tasks, which name no branch any more; its
// commits are still served by their SHAs, since Cobranch prunes nothing yet.
//
// It takes repo.read to find the branch, and answers repos.ErrNotFound for an ID no archived branch of the repository
// has, a live branch's included; and repo.manage to delete it. A head the branch isn't at is ErrBranchMoved, and a
// branch an agent task still works on a *TasksAtWorkError. Nothing else deletes a branch for good: no policy, no push
// and no other route, one archived branch at a time.
func (s *Service) DeleteArchivedBranch(ctx context.Context, v Viewer, repoID, id uuid.UUID, head string) error {
	ctx, span := tracer.Start(ctx, "code.Service.DeleteArchivedBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()))
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return recordFailure(span, "deleting the archived branch", err)
	}
	if head != "" {
		if err := ValidateSHA("head", head); err != nil {
			return err
		}
	}
	if _, err := s.store.ArchivedBranch(ctx, repoID, id); err != nil {
		return recordFailure(span, "deleting the archived branch", fmt.Errorf("reading the archived branch: %w", err))
	}
	if !slices.Contains(permissions, repos.PermManage) {
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermManage)
	}
	err = s.store.DeleteArchivedBranch(ctx, v.ID, repoID, id, head)
	var atWork *TasksAtWorkError
	if errors.As(err, &atWork) {
		atWork.nameFor(auth.PrivateFor(ctx, v.ID))
	}
	if atWork != nil || errors.Is(err, ErrBranchMoved) {
		return fmt.Errorf("deleting archived branch %s: %w", id, err)
	}
	return recordFailure(span, "deleting the archived branch", err)
}
