package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// ArchiveRequest is the archiving of a branch that the Git server records as a push for By: Branch, from Head to
// nothing, past its merge requirements when Bypass.
type ArchiveRequest struct {
	Branch string
	Head   string
	By     uuid.UUID
	Bypass bool
}

// ArchivedBranch is a branch whose ref was removed: out of Git, its record kept
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Live, archived,
// gone"). It keeps the head it was at, that commit when a push recorded it, when it was created and archived, who
// archived it, nil when no one was recorded or they are gone, why, and its last merge, nil when none was recorded.
type ArchivedBranch struct {
	ID uuid.UUID
	// Number is its running number in its repository, which it had while it was live and keeps for good.
	Number     int
	Name       string
	Head       string
	Commit     *Commit
	CreatedAt  time.Time
	ArchivedAt time.Time
	ArchivedBy *Principal
	Cause      git.ArchiveCause
	// Base is the default branch's tip when it was archived, which one archived unmerged shows its changes against;
	// "" when the repository had no default branch then.
	Base string
	// Ahead is how many commits it had that the default branch lacked when it was archived; nil when no push worked
	// it out.
	Ahead *int
	Merge *Merge
	// Description is what it said of itself, rendered at its head, which only reading one archived branch answers.
	Description BranchDescription
	// AutoMergeEnded is why its auto-merge last went off, as it stood when it was archived: merged, for a branch its
	// auto-merge merged. nil when it never had one on, and for a visitor.
	AutoMergeEnded *AutoMergeEnded
}

// Merged reports whether b merged at the head it was archived at.
func (b ArchivedBranch) Merged() bool {
	return b.Merge != nil && b.Merge.Head == b.Head
}

// ArchivedFilter narrows a list of archived branches; its zero value keeps them all.
type ArchivedFilter struct {
	// NamePart keeps the branches whose name holds it, ignoring case.
	NamePart string
	// PersonID keeps the branches that principal archived, merged or wrote the head commit of; uuid.Nil for anyone's.
	PersonID uuid.UUID
	// IssueNumber keeps the branches that work on the organization's issue of that number; 0 for any.
	IssueNumber int64
	// Merged keeps the branches that merged at their head (true) or didn't (false); nil for both.
	Merged *bool
	// Since and Until keep the branches archived from Since on and before Until; the zero time for no bound.
	Since, Until time.Time
}

// ArchivedCursor is a point in a repository's archived branches, which a page starts before: a branch's archiving
// time and ID, which orders those of the same time. The zero cursor is after the latest.
type ArchivedCursor struct {
	At time.Time
	ID uuid.UUID
}

// ArchivedPage is a page of a repository's archived branches, latest archived first, and where its next page starts;
// the zero cursor after the last.
type ArchivedPage struct {
	Branches []ArchivedBranch
	Next     ArchivedCursor
	// ArchivedCount is how many archived branches the repository has, whatever the page's filter keeps.
	ArchivedCount int
}

// MaxArchivedPage is the most archived branches a page holds.
const MaxArchivedPage = 100

// maxNamePart is the longest part of a name an ArchivedFilter looks for.
const maxNamePart = 255

// ArchiveError is the archiving of a branch that Cobranch won't make, with the code and the words its requester sees.
type ArchiveError struct {
	Code    string
	Message string
	// Tasks are the agent tasks at work on the branch, for ArchiveTasksAtWork.
	Tasks []TaskAtWork
}

// TaskAtWork is an agent task that hasn't ended on a live branch: a person's archive names it, and cancels it once they
// confirm (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Jobs,
// environments and tasks"). Number is its number in its organization, Agent its agent's name. A private task shows its
// title to its assigner alone.
type TaskAtWork struct {
	Number     int64
	Title      string
	Agent      string
	State      string
	Private    bool
	AssignedBy *uuid.UUID
}

// hiddenFrom reports whether the task is private to someone other than reader, as agents.Task.HiddenFrom does.
func (t TaskAtWork) hiddenFrom(reader uuid.UUID) bool {
	return t.Private && (t.AssignedBy == nil || *t.AssignedBy != reader)
}

func (e *ArchiveError) Error() string {
	return e.Message
}

// The codes of the archivings Cobranch won't make.
const (
	// ArchiveDefault is the archiving of the default branch, which every other merges into.
	ArchiveDefault = "branch.default"
	// ArchiveRefused is an archiving that the push recording it breaks a rule of, such as a branch only Cobranch
	// writes.
	ArchiveRefused = "branch.refused"
	// ArchiveTasksAtWork is the archiving of a branch agent tasks are working on, which its requester hasn't confirmed
	// cancelling.
	ArchiveTasksAtWork = "branch.tasks_at_work"
)

// ArchiveBranch archives one of the repository's branches for v, at head, the head they saw, or wherever it is for "",
// and answers its ID once the Git server recorded a push that removes its ref
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Archiving a
// branch"). It takes repo.push, and repo.bypass for a branch the default branch's /cobranch.yaml names. The default
// branch is never archived. A head the branch has moved from, or a branch that moved while the Git server recorded
// it, is ErrBranchMoved; for "", a branch that moved meanwhile is read again and archived at its new head, up to
// archiveAttempts times, and is ErrBranchMoved only once it kept moving. An archiving Cobranch won't make is an
// *ArchiveError: one of a branch agent tasks other than v's own are working on names them (ArchiveTasksAtWork) until
// cancelTasks confirms it, and the push worker then cancels them.
func (s *Service) ArchiveBranch(ctx context.Context, v Viewer, repoID uuid.UUID, name, head string, cancelTasks bool) (uuid.UUID, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchiveBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return uuid.Nil, recordFailure(span, "archiving the branch", err)
	}
	if !slices.Contains(permissions, repos.PermPush) {
		return uuid.Nil, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermPush)
	}
	if head != "" {
		if err := ValidateSHA("head", head); err != nil {
			return uuid.Nil, err
		}
	}
	req := ArchiveRequest{Head: head, By: v.ID, Bypass: slices.Contains(permissions, repos.PermBypass)}
	id, err := s.archiveAt(ctx, repoID, name, req, cancelTasks)
	for attempt := 1; head == "" && attempt < archiveAttempts && errors.Is(err, ErrBranchMoved); attempt++ {
		id, err = s.archiveAt(ctx, repoID, name, req, cancelTasks)
	}
	var refused *ArchiveError
	if errors.As(err, &refused) || errors.Is(err, ErrBranchMoved) {
		return uuid.Nil, fmt.Errorf("archiving %s: %w", name, err)
	}
	return id, recordFailure(span, "archiving the branch", err)
}

// archiveAttempts is how many times ArchiveBranch asks the Git server to archive a branch wherever it is, each time at
// the head it reads then, before it answers that the branch kept moving.
const archiveAttempts = 3

// archiveAt asks the Git server to archive the branch of name for asked.By, as the store has it now, at asked.Head, or
// at the head the store has for "", past its requirements when asked.Bypass, and answers the branch's ID. The tasks at
// work on it refuse it unless cancelTasks.
func (s *Service) archiveAt(ctx context.Context, repoID uuid.UUID, name string, asked ArchiveRequest, cancelTasks bool) (uuid.UUID, error) {
	b, err := s.store.Branch(ctx, repoID, name)
	if err != nil {
		return uuid.Nil, fmt.Errorf("reading the branch: %w", err)
	}
	req, err := archiveRequest(b, asked.Head, asked.Bypass)
	if err != nil {
		return uuid.Nil, err
	}
	req.By = asked.By
	if !cancelTasks {
		if err := s.refuseTasksAtWork(ctx, b, asked.By); err != nil {
			return uuid.Nil, err
		}
	}
	if err := s.objects.ArchiveBranch(ctx, repoID, req); err != nil {
		return uuid.Nil, fmt.Errorf("at %s: %w", req.Head, err)
	}
	return b.ID, nil
}

// refuseTasksAtWork is an *ArchiveError naming the agent tasks at work on b, but by's own, or nil without any. A task
// private to another than by is named by its number and agent only.
func (s *Service) refuseTasksAtWork(ctx context.Context, b Branch, by uuid.UUID) error {
	tasks, err := s.store.TasksAtWork(ctx, b.ID, by)
	if err != nil {
		return fmt.Errorf("finding the tasks at work on the branch: %w", err)
	}
	if len(tasks) == 0 {
		return nil
	}
	tasks, names := nameTasks(tasks, auth.PrivateFor(ctx, by))
	return &ArchiveError{Code: ArchiveTasksAtWork, Tasks: tasks,
		Message: fmt.Sprintf("%s at work on %s: %s. Archiving it cancels %s: confirm to go ahead.", taskCount(len(tasks)), b.Name, names, taskPronoun(len(tasks)))}
}

// nameTasks is tasks as reader may see them, with their names as a refusal lists them: each by its number, title and
// agent, and one private to another than reader by its number and agent only.
func nameTasks(tasks []TaskAtWork, reader uuid.UUID) ([]TaskAtWork, string) {
	named := make([]string, len(tasks))
	for i, t := range tasks {
		if t.hiddenFrom(reader) {
			tasks[i] = TaskAtWork{Number: t.Number, Agent: t.Agent, State: t.State, Private: true}
			named[i] = fmt.Sprintf("#%d, a private task (%s)", t.Number, t.Agent)
			continue
		}
		named[i] = fmt.Sprintf("#%d %s (%s)", t.Number, t.Title, t.Agent)
	}
	return tasks, strings.Join(named, ", ")
}

// taskCount is n tasks, in words.
func taskCount(n int) string {
	if n == 1 {
		return "A task is"
	}
	return fmt.Sprintf("%d tasks are", n)
}

// taskPronoun is what n tasks are called once named: it, or them.
func taskPronoun(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// archiveRequest is the archiving the Git server records of b, as it stands, at head: refused when b is the default
// branch, has moved from head, or has merge requirements and the requester may not bypass them.
func archiveRequest(b Branch, head string, bypass bool) (ArchiveRequest, error) {
	switch {
	case b.Name == git.DefaultBranch:
		return ArchiveRequest{}, &ArchiveError{Code: ArchiveDefault, Message: b.Name + " is the branch every other merges into: it is never archived"}
	case head != "" && head != b.Head:
		return ArchiveRequest{}, ErrBranchMoved
	case b.Requirements != nil && !bypass:
		return ArchiveRequest{}, fmt.Errorf("%w: %s on the repository, to archive %s, which /cobranch.yaml names", auth.ErrForbidden, repos.PermBypass, b.Name)
	}
	return ArchiveRequest{Branch: b.Name, Head: b.Head, Bypass: b.Requirements != nil}, nil
}

// ArchivedBranchNamed reads the repository's branch of name archived last, which no live branch has; it takes
// repo.read, and answers repos.ErrNotFound for a name no archived branch had, or a live branch has. An archived
// branch's ID names it for good; its name only until a branch of that name is pushed again. A visitor reads it without
// its commit while no live branch or tag reaches its head (hideUnreached).
func (s *Service) ArchivedBranchNamed(ctx context.Context, v Viewer, repoID uuid.UUID, name string) (ArchivedBranch, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranchNamed")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return ArchivedBranch{}, recordFailure(span, "reading the archived branch", err)
	}
	b, err := s.store.ArchivedBranchNamed(ctx, repoID, name)
	if err == nil && visiting {
		err = s.hideUnreached(ctx, repoID, &b)
	}
	if err != nil {
		return ArchivedBranch{}, recordFailure(span, "reading the archived branch", err)
	}
	return b, nil
}

// ArchivedBranch reads one of the repository's archived branches by its ID; it takes repo.read, and answers
// repos.ErrNotFound for an ID no archived branch of the repository has, a live branch's included. A visitor reads it
// without its commit while no live branch or tag reaches its head (hideUnreached).
func (s *Service) ArchivedBranch(ctx context.Context, v Viewer, repoID, id uuid.UUID) (ArchivedBranch, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return ArchivedBranch{}, recordFailure(span, "reading the archived branch", err)
	}
	b, err := s.store.ArchivedBranch(ctx, repoID, id)
	if err == nil && visiting {
		err = s.hideUnreached(ctx, repoID, &b)
	}
	if err == nil {
		var head string
		b.Description, head, err = s.store.ArchivedBranchDescription(ctx, repoID, id)
		if err == nil {
			b.Description, err = s.renderDescription(ctx, repoID, b.Description, head, head)
		}
	}
	if err != nil {
		return ArchivedBranch{}, recordFailure(span, "reading the archived branch", err)
	}
	return b, nil
}

// NumberedBranch finds the repository's branch of a number, live or archived; it takes repo.read, and answers
// repos.ErrNotFound for a number no branch has, or whose branch was deleted for good.
func (s *Service) NumberedBranch(ctx context.Context, v Viewer, repoID uuid.UUID, number int) (NumberedBranch, error) {
	ctx, span := tracer.Start(ctx, "code.Service.NumberedBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int("cobranch.branch.number", number))
	if _, err := s.reads(ctx, v, repoID); err != nil {
		return NumberedBranch{}, recordFailure(span, "finding the numbered branch", err)
	}
	b, err := s.store.NumberedBranch(ctx, repoID, number)
	if err != nil {
		return NumberedBranch{}, recordFailure(span, "finding the numbered branch", err)
	}
	return b, nil
}

// hideUnreached leaves out b's commit, for a visitor, while no live branch or tag reaches its head: a visitor reads
// such a branch, with its head, but none of its code, its commit's message, people, annotations and reviews included
// (D14 of the public access design). A commit a live ref reaches keeps its annotations as visitorAnnotation has them.
func (s *Service) hideUnreached(ctx context.Context, repoID uuid.UUID, b *ArchivedBranch) error {
	if b.Commit == nil {
		return nil
	}
	err := s.reached(ctx, repoID, b.Head)
	switch {
	case errors.Is(err, ErrRefNotFound):
		b.Commit, err = nil, nil
	case err == nil:
		visitorAnnotations(b.Commit.Annotations)
	}
	return err
}

// ArchivedBranches lists a page of the repository's archived branches that filter keeps, latest archived first, from
// before (the zero cursor for the latest); it takes repo.read. limit 0 asks for DefaultPageSize. The Branches tab's
// archived list shows it. A visitor reads each without its commit while no live branch or tag reaches its head
// (hideUnreached).
func (s *Service) ArchivedBranches(ctx context.Context, v Viewer, repoID uuid.UUID, filter ArchivedFilter, before ArchivedCursor,
	limit int) (ArchivedPage, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranches")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return ArchivedPage{}, recordFailure(span, "listing the archived branches", err)
	}
	if err := validArchivedPage(filter, limit); err != nil {
		return ArchivedPage{}, err
	}
	if limit == 0 {
		limit = DefaultPageSize
	}
	list, err := s.store.ArchivedBranches(ctx, repoID, filter, before, limit+1)
	if err != nil {
		return ArchivedPage{}, recordFailure(span, "listing the archived branches", err)
	}
	archivedCount, err := s.store.ArchivedBranchCount(ctx, repoID)
	if err != nil {
		return ArchivedPage{}, recordFailure(span, "counting the archived branches", err)
	}
	page := ArchivedPage{Branches: list, ArchivedCount: archivedCount}
	if len(list) > limit {
		page.Branches = list[:limit]
		page.Next = ArchivedCursor{At: list[limit-1].ArchivedAt, ID: list[limit-1].ID}
	}
	for i := 0; visiting && i < len(page.Branches); i++ {
		if err := s.hideUnreached(ctx, repoID, &page.Branches[i]); err != nil {
			return ArchivedPage{}, recordFailure(span, "listing the archived branches", err)
		}
	}
	return page, nil
}

// validArchivedPage checks a page of archived branches asked for: its length, and a filter that can keep something.
func validArchivedPage(filter ArchivedFilter, limit int) error {
	switch {
	case limit < 0 || limit > MaxArchivedPage:
		return &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("at most %d branches a page", MaxArchivedPage)}
	case utf8.RuneCountInString(filter.NamePart) > maxNamePart:
		return &orgs.ValidationError{Field: "name", Code: "name.too_long", Message: fmt.Sprintf("at most %d characters of a name", maxNamePart)}
	case filter.IssueNumber < 0:
		return &orgs.ValidationError{Field: "issue", Code: "issue.invalid", Message: "an issue's number"}
	case !filter.Since.IsZero() && !filter.Until.IsZero() && !filter.Since.Before(filter.Until):
		return &orgs.ValidationError{Field: "until", Code: "until.invalid", Message: "until comes after since"}
	}
	return nil
}
