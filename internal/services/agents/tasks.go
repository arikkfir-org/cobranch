package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// visible answers orgs.ErrNotFound for a task that names a repository v doesn't read, of a kind whose guard held
// lacks, or private to another than v, as for a task that isn't there.
func (s *Service) visible(ctx context.Context, v Viewer, permissions []string, t Task) error {
	if permission, ok := s.kindPermissions[t.Kind]; ok && !slices.Contains(permissions, permission) {
		return orgs.ErrNotFound
	}
	if t.HiddenFrom(auth.PrivateFor(ctx, v.ID)) {
		return orgs.ErrNotFound
	}
	if t.RepoID == uuid.Nil {
		return nil
	}
	ok, err := s.reads(ctx, v, t.RepoID)
	switch {
	case err != nil:
		return err
	case !ok:
		return orgs.ErrNotFound
	}
	return nil
}

// Tasks lists a page of at most limit, 1 to MaxPage, of the organization's tasks that match the filter, newest first,
// leaving out those on repositories v doesn't read and those of kinds whose guard v lacks; it takes org.read. A task
// private to another than v comes Redacted, holding its place in its agent's queue, unless the filter names a
// repository, which would tell where it works.
func (s *Service) Tasks(ctx context.Context, v Viewer, orgID uuid.UUID, f TaskFilter, limit int) (TaskPage, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Tasks", onOrg(orgID))
	defer span.End()
	if limit < 1 || limit > MaxPage {
		return TaskPage{}, recordFailure(span, "listing the tasks", invalid("limit", "limit.invalid", fmt.Sprintf("a page holds 1 to %d tasks", MaxPage)))
	}
	for _, state := range f.States {
		if !slices.Contains(TaskStates, state) {
			return TaskPage{}, recordFailure(span, "listing the tasks", invalid("state", "task.state_invalid", "not a task state"))
		}
	}
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return TaskPage{}, recordFailure(span, "listing the tasks", err)
	}
	readable, err := s.authz.Repositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return TaskPage{}, recordFailure(span, "listing the repositories the viewer reads", err)
	}
	tasks, err := s.store.Tasks(ctx, orgID, f, readable, s.hidden(permissions), limit+1)
	if err != nil {
		return TaskPage{}, recordFailure(span, "listing the tasks", err)
	}
	page := TaskPage{Tasks: tasks}
	if len(tasks) > limit {
		page.Tasks = tasks[:limit]
		page.Next = page.Tasks[limit-1].Number
	}
	page.Tasks = redact(page.Tasks, auth.PrivateFor(ctx, v.ID), f.RepoID != uuid.Nil || f.BranchID != uuid.Nil)
	for i := range page.Tasks {
		if err := s.renderSummary(ctx, &page.Tasks[i]); err != nil {
			return TaskPage{}, recordFailure(span, "listing the tasks", err)
		}
	}
	return page, nil
}

// redact redacts the tasks private to another than viewer, or leaves them out with drop.
func redact(tasks []Task, viewer uuid.UUID, drop bool) []Task {
	out := tasks[:0]
	for _, t := range tasks {
		switch {
		case !t.HiddenFrom(viewer):
			out = append(out, t)
		case !drop:
			out = append(out, t.Redacted())
		}
	}
	return out
}

// Task finds one of the organization's tasks by its number; it takes org.read, repo.read on the repository it names,
// and its kind's guard.
func (s *Service) Task(ctx context.Context, v Viewer, orgID uuid.UUID, number int64) (Task, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Task", onOrg(orgID, attribute.Int64("cobranch.task.number", number)))
	defer span.End()
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return Task{}, recordFailure(span, "finding the task", err)
	}
	t, err := s.store.Task(ctx, orgID, number)
	if err != nil {
		return Task{}, recordFailure(span, "finding the task", err)
	}
	if err := s.visible(ctx, v, permissions, t); err != nil {
		return Task{}, recordFailure(span, "finding the task", err)
	}
	return t, recordFailure(span, "finding the task", s.renderSummary(ctx, &t))
}

// Prepare checks that v may assign the task to the agent and answers the task to record, Queued, without its number:
// v holds agents.assign at the agent's organization and repo.read on the repository the task names, the branch is
// one of that repository's live branches, or the archived one the input names, and the thread is on that branch. A repository's agent works in its
// repository alone, and a retired one takes no task: ErrRetired. Assign records what it answers; a slice
// that assigns tasks in a transaction of its own records it there. An agent assigns no tasks.
func (s *Service) Prepare(ctx context.Context, v Viewer, orgID, agentID uuid.UUID, in TaskInput) (Task, error) {
	if err := person(v, "assigns no tasks"); err != nil {
		return Task{}, err
	}
	if _, err := s.require(ctx, v, orgID, PermAssign); err != nil {
		return Task{}, err
	}
	in, err := ValidateTask(in)
	if err != nil {
		return Task{}, err
	}
	agent, err := s.store.Agent(ctx, orgID, agentID)
	if errors.Is(err, orgs.ErrNotFound) {
		return Task{}, invalid("agentID", "agent.invalid", "not an agent of this organization")
	}
	if err != nil {
		return Task{}, fmt.Errorf("finding the agent: %w", err)
	}
	switch {
	case agent.RetiredAt != nil:
		return Task{}, ErrRetired
	case agent.Declared() && in.RepoID != agent.RepoID:
		return Task{}, invalid("repositoryID", "agent.elsewhere", "a repository's agent works in its repository alone")
	}
	t := Task{OrgID: orgID, Agent: Principal{ID: agent.ID, DisplayName: agent.Name}, Kind: KindAssigned,
		AssignedBy: &Principal{ID: v.ID, DisplayName: v.DisplayName}, Title: in.Title, Instructions: in.Instructions, State: TaskQueued, Version: 1}
	if err := s.placeTask(ctx, v, orgID, in, &t); err != nil {
		return Task{}, err
	}
	if t.ID, err = uuid.NewV7(); err != nil {
		return Task{}, fmt.Errorf("making the task's ID: %w", err)
	}
	return t, nil
}

// placeTask fills in where the task works: the repository v reads, its branch and the branch's thread that in names.
func (s *Service) placeTask(ctx context.Context, v Viewer, orgID uuid.UUID, in TaskInput, t *Task) error {
	if in.RepoID == uuid.Nil {
		return nil
	}
	slug, err := s.store.Repository(ctx, orgID, in.RepoID)
	if err != nil && !errors.Is(err, orgs.ErrNotFound) {
		return fmt.Errorf("finding the repository: %w", err)
	}
	ok := err == nil
	if ok {
		if ok, err = s.reads(ctx, v, in.RepoID); err != nil {
			return err
		}
	}
	if !ok {
		return invalid("repositoryID", "repository.invalid", "not a repository of this organization")
	}
	t.RepoID, t.RepoSlug = in.RepoID, slug
	if in.BranchID == uuid.Nil && in.Branch == "" {
		return nil
	}
	if err := s.placeOnBranch(ctx, in, t); err != nil {
		return err
	}
	if in.ThreadID == uuid.Nil {
		return nil
	}
	branchID, err := s.store.ThreadBranch(ctx, in.ThreadID)
	if errors.Is(err, orgs.ErrNotFound) || (err == nil && branchID != t.BranchID) {
		return invalid("threadID", "thread.invalid", "not a thread of this branch's chat")
	}
	if err != nil {
		return fmt.Errorf("finding the thread: %w", err)
	}
	t.ThreadID = in.ThreadID
	return nil
}

// placeOnBranch fills in the branch the task works on: one of the repository's live branches, or the archived one in
// names, which the task reads at the head it was archived at.
func (s *Service) placeOnBranch(ctx context.Context, in TaskInput, t *Task) error {
	var err error
	if in.Archived {
		t.BranchID = in.BranchID
		t.Branch, t.SHA, err = s.store.ArchivedBranch(ctx, in.RepoID, in.BranchID)
	} else {
		t.BranchID, t.Branch, err = s.store.Branch(ctx, in.RepoID, in.BranchID, in.Branch)
	}
	switch {
	case errors.Is(err, orgs.ErrNotFound) && in.Archived:
		return invalid("branch", "branch.invalid", "not an archived branch of this repository")
	case errors.Is(err, orgs.ErrNotFound):
		return invalid("branch", "branch.invalid", "not a live branch of this repository")
	case err != nil:
		return fmt.Errorf("finding the branch: %w", err)
	}
	return nil
}

// Assign assigns a task to one of the organization's agents, Queued until the controller runs it, capped by v's
// permissions as they are whenever it acts; it takes agents.assign, and repo.read on the repository it names. An agent
// assigns no tasks.
func (s *Service) Assign(ctx context.Context, v Viewer, orgID, agentID uuid.UUID, in TaskInput) (Task, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Assign", onOrg(orgID, attribute.String("cobranch.agent.id", agentID.String())))
	defer span.End()
	t, err := s.Prepare(ctx, v, orgID, agentID, in)
	if err != nil {
		return Task{}, recordFailure(span, "assigning the task", err)
	}
	t, err = s.store.Assign(ctx, v.ID, t)
	if err != nil {
		return Task{}, recordFailure(span, "recording the task", err)
	}
	span.SetAttributes(attribute.Int64("cobranch.task.number", t.Number))
	return t, nil
}

// CancelTask cancels one of the organization's tasks that has yet to end, from version, or from any version for
// AnyVersion; it takes being its assigner, or org.principals.manage. A task that has ended is ErrEnded.
func (s *Service) CancelTask(ctx context.Context, v Viewer, orgID uuid.UUID, number, version int64) (Task, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.CancelTask", onOrg(orgID, attribute.Int64("cobranch.task.number", number)))
	defer span.End()
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return Task{}, recordFailure(span, "cancelling the task", err)
	}
	t, err := s.store.Task(ctx, orgID, number)
	if err != nil {
		return Task{}, recordFailure(span, "finding the task", err)
	}
	if err := s.visible(ctx, v, permissions, t); err != nil {
		return Task{}, recordFailure(span, "finding the task", err)
	}
	mine := t.AssignedBy != nil && t.AssignedBy.ID == v.ID
	if !mine && !slices.Contains(permissions, orgs.PermPrincipalsManage) {
		return Task{}, recordFailure(span, "cancelling the task", fmt.Errorf("%w: cancelling another's task takes %s", auth.ErrForbidden, orgs.PermPrincipalsManage))
	}
	if !t.State.Active() {
		return Task{}, recordFailure(span, "cancelling the task", ErrEnded)
	}
	t, err = s.store.Cancel(ctx, v.ID, orgID, number, version)
	return t, recordFailure(span, "cancelling the task", err)
}
