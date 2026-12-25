package issues

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/issues")

// Store is what the database keeps of issues. Each write is one transaction that acts for actor, so the audit log
// records who changed each row, and appends the issue's event.
type Store interface {
	// Create numbers the issue in its organization, records it and its event issue.created, and answers it as kept.
	Create(ctx context.Context, actor uuid.UUID, issue Issue) (Issue, error)
	// Get finds one of the organization's issues by number, or ErrNotFound.
	Get(ctx context.Context, orgID uuid.UUID, number int) (Issue, error)
	// List lists a page of the organization's issues that q matches, newest first, and whether more follow.
	List(ctx context.Context, orgID uuid.UUID, q Query) ([]Issue, bool, error)
	// Counts counts the organization's issues that q matches in any status and on any page: those in OpenStatuses, then
	// the rest.
	Counts(ctx context.Context, orgID uuid.UUID, q Query) (openCount, closedCount int, err error)
	// Update writes issue's fields over the one at version, records event issue.changed with its changes when it has
	// any, and answers it as kept, or ErrChanged when it is at another version now, or ErrNotFound when it is gone.
	Update(ctx context.Context, actor uuid.UUID, issue Issue, version int64, changes []Change) (Issue, error)
	// Delete deletes the issue at version with its events and records event issue.deleted at the organization, or
	// ErrChanged when it is at another version now, or ErrNotFound when it is gone.
	Delete(ctx context.Context, actor uuid.UUID, issue Issue, version int64) error
	// Activity lists the issue's events, its tasks' starts among them, oldest first.
	Activity(ctx context.Context, issueID uuid.UUID) ([]Event, error)
	// Assignee finds whom an issue of the organization may be assigned to, one of its members or of its agents, or
	// ErrNotFound.
	Assignee(ctx context.Context, orgID, principalID uuid.UUID) (Principal, error)
	// Transact runs fn in one transaction that acts for actor: the writes of this store and of the agents' tasks that
	// fn makes with the context it gets all happen, or none do.
	Transact(ctx context.Context, actor uuid.UUID, fn func(ctx context.Context) error) error
	// Repository finds one of the organization's repositories, or ErrNotFound.
	Repository(ctx context.Context, orgID, repoID uuid.UUID) (Repository, error)
	// ByID finds an issue by its ID, or ErrNotFound.
	ByID(ctx context.Context, issueID uuid.UUID) (Issue, error)
	// Branches lists the branches linked to the issue, the live ones first, by repository and name.
	Branches(ctx context.Context, issueID uuid.UUID) ([]LinkedBranch, error)
	// Branch finds a live branch of the organization's repository by name, with its links, or ErrBranchNotFound.
	Branch(ctx context.Context, orgID, repoID uuid.UUID, name string) (Branch, error)
	// ArchivedBranch finds an archived branch of the organization's repository by its ID, with its links, or
	// ErrBranchNotFound.
	ArchivedBranch(ctx context.Context, orgID, repoID, branchID uuid.UUID) (Branch, error)
	LabelStore
	// Link links a live branch to an issue by hand, beside the issues it works on, or sets the verb of its link to the
	// issue by hand for a verb that isn't empty, and answers the link as it left it. A new link without a verb takes
	// the one the branch's text gives the issue, or fixes. It records event issue.branch_linked, and the issue follows
	// its branches (Follow), recording issue.changed when that moves it, all for actor. ErrBranchNotFound when the
	// branch was deleted.
	Link(ctx context.Context, actor uuid.UUID, branch Branch, issueID uuid.UUID, verb Verb) (BranchLink, error)
	// Unlink unlinks a live branch from an issue by hand, so its text never links it again, and records event
	// issue.branch_unlinked when it was linked, for actor. The issue then follows the branches it has left (Follow).
	// ErrBranchNotFound when the branch was deleted.
	Unlink(ctx context.Context, actor uuid.UUID, branch Branch, issueID uuid.UUID) error
	// Relations lists the relations of the issue, each named as the issue shows it.
	Relations(ctx context.Context, issueID uuid.UUID) ([]Relation, error)
	// Relate records p for actor, with event issue.relation_added on each of its issues.
	Relate(ctx context.Context, actor uuid.UUID, p Pair) error
	// Unrelate removes p for actor, with event issue.relation_removed on each of its issues. It reports whether the
	// issues related as p says.
	Unrelate(ctx context.Context, actor uuid.UUID, p Pair) (bool, error)
	// Lock locks the issues until the transaction of ctx ends, so another change of their relations waits for it.
	Lock(ctx context.Context, issueIDs ...uuid.UUID) error
	// DeliverMerges records the merges that every environment of main holds but that no delivery recorded, in every
	// organization, one repository at a time, and moves their issues, for Cobranch. It answers how many branches it
	// delivered.
	DeliverMerges(ctx context.Context) (int, error)
}

// Renderer renders an issue's description, as the code browsing design renders a repository's Markdown.
type Renderer = code.Renderer

// The permissions issues take, at the organization.
const (
	// PermRead reads the organization's issues and their activity.
	PermRead = "issues.read"
	// PermWrite creates issues and changes any of their fields.
	PermWrite = "issues.write"
	// PermManage deletes issues, and manages the organization's labels.
	PermManage = "issues.manage"
)

// Service runs an organization's issues: every operation checks its viewer's permissions through the authorizer
// first.
type Service struct {
	store    Store
	labels   LabelStore
	markdown Renderer
	authz    *auth.Authorizer
	agents   Agents
	tasks    Tasks
	notifier live.Notifier
	now      func() time.Time
}

// NewService returns a Service over store, rendering descriptions with markdown and checking permissions with authz.
// Without markdown, a description answers as text alone.
func NewService(store Store, markdown Renderer, authz *auth.Authorizer) *Service {
	return &Service{store: store, labels: store, markdown: markdown, authz: authz, now: time.Now}
}

// SetClock makes the service read the time from now: for tests.
func (s *Service) SetClock(now func() time.Time) {
	s.now = now
}

// Viewer is who an operation runs for: a signed-in user, or an API key.
type Viewer = auth.User

// require checks that v holds permission at the organization: orgs.ErrNotFound without org.view, so nobody learns
// that an organization they can't see exists, and auth.ErrForbidden without the permission.
func (s *Service) require(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) error {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	switch {
	case !slices.Contains(permissions, orgs.PermView):
		return orgs.ErrNotFound
	case !slices.Contains(permissions, permission):
		return fmt.Errorf("%w: %s at the organization", auth.ErrForbidden, permission)
	}
	return nil
}

// reach is which of an organization's issues a viewer reads: every one, attached to a repository or not, when it
// holds issues.read at the organization, and otherwise those attached to the repositories where it holds it, such as
// a public repository's.
type reach struct {
	everyIssue bool
	repoIDs    []uuid.UUID
}

// covers reports whether r reaches issue, as the store keeps it.
func (r reach) covers(issue Issue) bool {
	if issue.Repository == nil {
		return r.everyIssue
	}
	return r.coversRepository(issue.Repository.ID)
}

// coversRepository reports whether r reaches the issues about the repository of repoID; uuid.Nil is the issues about
// none.
func (r reach) coversRepository(repoID uuid.UUID) bool {
	return r.everyIssue || (repoID != uuid.Nil && slices.Contains(r.repoIDs, repoID))
}

// marked is issue with its Blocked mark as a viewer who reaches r sees it: set while an open issue in r blocks it.
func marked(issue Issue, r reach) Issue {
	issue.Blocked = slices.ContainsFunc(issue.BlockerRepositoryIDs, r.coversRepository)
	return issue
}

// reachOrNone is reaches for a viewer who changed an issue: it answers no issues, instead of auth.ErrForbidden, for one
// who reads none.
func (s *Service) reachOrNone(ctx context.Context, v Viewer, orgID uuid.UUID) (reach, error) {
	r, err := s.reaches(ctx, v, orgID)
	if errors.Is(err, auth.ErrForbidden) {
		return reach{}, nil
	}
	return r, err
}

// reaches is which of the organization's issues v reads: orgs.ErrNotFound without org.view, as require answers, and
// auth.ErrForbidden when v holds issues.read neither at the organization nor on any of its repositories.
func (s *Service) reaches(ctx context.Context, v Viewer, orgID uuid.UUID) (reach, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return reach{}, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	switch {
	case !slices.Contains(permissions, orgs.PermView):
		return reach{}, orgs.ErrNotFound
	case slices.Contains(permissions, PermRead):
		return reach{everyIssue: true}, nil
	}
	ids, err := s.authz.Repositories(ctx, v.ID, orgID, PermRead)
	if err != nil {
		return reach{}, fmt.Errorf("listing the repositories whose issues the viewer reads: %w", err)
	}
	if len(ids) == 0 {
		return reach{}, fmt.Errorf("%w: %s at the organization or on one of its repositories", auth.ErrForbidden, PermRead)
	}
	return reach{repoIDs: ids}, nil
}

// readable lists the organization's repositories v reads.
func (s *Service) readable(ctx context.Context, v Viewer, orgID uuid.UUID) ([]uuid.UUID, error) {
	ids, err := s.authz.Repositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories the viewer reads: %w", err)
	}
	return ids, nil
}

// shown is issue as v sees it: without its repository unless v reads it, and without its task unless v reads the
// repository the task works in.
func shown(issue Issue, readable []uuid.UUID) Issue {
	if issue.Repository != nil && !slices.Contains(readable, issue.Repository.ID) {
		issue.Repository = nil
	}
	if issue.Task != nil && issue.Task.RepoID != uuid.Nil && !slices.Contains(readable, issue.Task.RepoID) {
		issue.Task = nil
	}
	if issue.Branch != nil && !slices.Contains(readable, issue.Branch.Repository.ID) {
		issue.Branch = nil
	}
	return issue
}

// List lists a page of the organization's issues that f matches, newest first, with how many it matches open and
// closed; it takes issues.read, and with it held on some of the organization's repositories alone, lists only the
// issues attached to those. Filtering by a repository v doesn't read finds none.
func (s *Service) List(ctx context.Context, v Viewer, orgID uuid.UUID, f Filter) (Page, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.List")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	r, err := s.reaches(ctx, v, orgID)
	if err != nil {
		return Page{}, recordFailure(span, "listing the issues", err)
	}
	q, err := query(f)
	if err != nil {
		return Page{}, err
	}
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return Page{}, recordFailure(span, "listing the issues", err)
	}
	if q.RepositoryID != nil && *q.RepositoryID != uuid.Nil && !slices.Contains(readable, *q.RepositoryID) {
		return Page{}, nil
	}
	if !r.everyIssue {
		if q.RepositoryID != nil && !slices.Contains(r.repoIDs, *q.RepositoryID) {
			return Page{}, nil
		}
		q.RepositoryIDs = r.repoIDs
	}
	list, more, err := s.store.List(ctx, orgID, q)
	if err != nil {
		return Page{}, recordFailure(span, "listing the issues", err)
	}
	page := Page{Issues: make([]Issue, 0, len(list))}
	if page.OpenCount, page.ClosedCount, err = s.store.Counts(ctx, orgID, q); err != nil {
		return Page{}, recordFailure(span, "counting the issues", err)
	}
	for _, i := range list {
		page.Issues = append(page.Issues, shown(marked(i, r), readable))
	}
	if more && len(list) > 0 {
		page.Next = cursor(list[len(list)-1].Number)
	}
	return page, nil
}

// query is f as the store runs it, or a *orgs.ValidationError.
func query(f Filter) (Query, error) {
	q := Query{Statuses: f.Statuses, AssigneeID: f.AssigneeID, RepositoryID: f.RepositoryID, LabelIDs: distinct(f.LabelIDs), Limit: f.Limit}
	if len(q.LabelIDs) > MaxIssueLabels {
		return Query{}, &orgs.ValidationError{Field: "label", Code: "label.invalid", Message: "at most 20 labels"}
	}
	if len(q.Statuses) == 0 {
		q.Statuses = OpenStatuses
	}
	for _, st := range q.Statuses {
		if err := ValidateStatus("status", st); err != nil {
			return Query{}, err
		}
	}
	switch {
	case q.Limit == 0:
		q.Limit = DefaultPageSize
	case q.Limit < 0 || q.Limit > MaxPageSize:
		return Query{}, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: "a page holds 1 to 100 issues"}
	}
	below, err := decodeCursor(f.Cursor)
	if err != nil {
		return Query{}, err
	}
	q.Below = below
	if len(f.Text) > MaxTitle {
		return Query{}, &orgs.ValidationError{Field: "text", Code: "text.invalid", Message: "at most 200 characters"}
	}
	q.Text = f.Text
	if n, ok := ParseIdentifier(f.Text); ok {
		q.Number = n
	}
	return q, nil
}

// Get finds one of the organization's issues by number, with its description rendered; it takes issues.read, at the
// organization or on the repository the issue is attached to.
func (s *Service) Get(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Get")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return Issue{}, recordFailure(span, "reading the issue", err)
	}
	return s.rendered(ctx, issue)
}

// get finds the issue for v, who reads it, as v sees it: ErrNotFound when v reads the issues of other repositories
// alone, as for an issue that isn't there.
func (s *Service) get(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	r, err := s.reaches(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, wrap("finding the issue", err)
	}
	if !r.covers(issue) {
		return Issue{}, ErrNotFound
	}
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	return shown(marked(issue, r), readable), nil
}

// find finds one of the organization's issues by number, its repository hidden unless v reads it, whatever v holds of
// issues' permissions: the answer to a change v was allowed to make, as Create's and Update's are.
func (s *Service) find(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, wrap("finding the issue", err)
	}
	r, err := s.reachOrNone(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	return shown(marked(issue, r), readable), nil
}

// rendered is issue with its description rendered as descriptionHTML renders it.
func (s *Service) rendered(ctx context.Context, issue Issue) (Issue, error) {
	html, err := s.descriptionHTML(ctx, issue.OrgID, issue.OrgSlug, "issues/"+issue.Identifier(), issue.Description)
	if err != nil {
		return Issue{}, fmt.Errorf("rendering the description of %s: %w", issue.Identifier(), err)
	}
	issue.DescriptionHTML = html
	return issue, nil
}

// descriptionHTML is description, the description of an issue of the organization of orgID, rendered for the issue's
// Console page at pagePath under the organization's, whose slug is orgSlug: its relative links point at the
// organization's pages beside that one, its @usernames mention the organization's people and agents, and its
// citations link the organization's branches. It is empty without a renderer, for an empty description, and
// for an MDX one, which the Console renders.
func (s *Service) descriptionHTML(ctx context.Context, orgID uuid.UUID, orgSlug, pagePath, description string) (string, error) {
	if s.markdown == nil || description == "" || FormatOf(description) == FormatMDX {
		return "", nil
	}
	html, err := s.markdown.Render(ctx, []byte(description), code.Document{Org: orgSlug, Path: pagePath, MentionOrgID: orgID})
	if err != nil {
		return "", fmt.Errorf("rendering Markdown for page %s: %w", pagePath, err)
	}
	return html, nil
}

// Create creates an issue in the organization, numbered after its last, created by v; it takes issues.write, and
// repo.read on the repository it is about.
func (s *Service) Create(ctx context.Context, v Viewer, orgID uuid.UUID, in Input) (Issue, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Create")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	if err := s.require(ctx, v, orgID, PermWrite); err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	in, err := Validate(in)
	if err != nil {
		return Issue{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return Issue{}, fmt.Errorf("making an ID: %w", err)
	}
	now := s.now()
	issue := Issue{ID: id, OrgID: orgID, Title: in.Title, Description: in.Description, Status: in.Status, StatusOrigin: StatusOriginHand, Priority: in.Priority,
		Estimate: in.Estimate, CreatedBy: &Principal{ID: v.ID}, CreatedAt: now, UpdatedAt: now, Version: 1}
	if in.Status.Closed() {
		issue.ClosedAt = &now
	}
	if issue.Assignee, err = s.assignee(ctx, orgID, in.AssigneeID); err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	if issue.Repository, err = s.repository(ctx, v, orgID, in.RepositoryID); err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	if issue.Labels, err = s.issueLabels(ctx, orgID, in.LabelIDs); err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	storedIssue, err := s.save(ctx, v, Issue{}, issue, func(ctx context.Context) (Issue, error) { return s.store.Create(ctx, v.ID, issue) })
	if err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	span.SetAttributes(attribute.Int("cobranch.issue.number", storedIssue.Number))
	// Creating it links branches named after it in any of the organization's repositories, readable or not.
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	return s.rendered(ctx, shown(storedIssue, readable))
}

// assignee is the member or the agent of the organization id names, or nil for uuid.Nil; anyone else is a
// *orgs.ValidationError.
func (s *Service) assignee(ctx context.Context, orgID, id uuid.UUID) (*Principal, error) {
	if id == uuid.Nil {
		return nil, nil
	}
	p, err := s.store.Assignee(ctx, orgID, id)
	if errors.Is(err, ErrNotFound) {
		return nil, &orgs.ValidationError{Field: "assigneeID", Code: "assignee.invalid", Message: "not a member or an agent of this organization"}
	}
	if err != nil {
		return nil, fmt.Errorf("finding the assignee: %w", err)
	}
	return &p, nil
}

// repository is the organization's repository id names, which v reads, or nil for uuid.Nil; any other is a
// *orgs.ValidationError.
func (s *Service) repository(ctx context.Context, v Viewer, orgID, id uuid.UUID) (*Repository, error) {
	if id == uuid.Nil {
		return nil, nil
	}
	invalid := &orgs.ValidationError{Field: "repositoryID", Code: "repository.invalid", Message: "not a repository of this organization that you read"}
	r, err := s.store.Repository(ctx, orgID, id)
	if errors.Is(err, ErrNotFound) {
		return nil, invalid
	}
	if err != nil {
		return nil, fmt.Errorf("finding the repository: %w", err)
	}
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, id)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions on the repository: %w", err)
	}
	if !slices.Contains(permissions, repos.PermRead) {
		return nil, invalid
	}
	return &r, nil
}

// recordFailure records err on span unless it is an answer the domain gives, and wraps it with what failed.
func recordFailure(span trace.Span, what string, err error) error {
	var verr *orgs.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, orgs.ErrNotFound), errors.Is(err, ErrChanged), errors.As(err, &verr),
		errors.Is(err, auth.ErrForbidden), errors.Is(err, ErrBranchNotFound), errors.Is(err, ErrLabelNotFound), errors.Is(err, ErrLabelChanged),
		errors.Is(err, ErrLabelTaken), errors.As(err, new(*RelationError)):
		return err
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, what)
	return fmt.Errorf("%s: %w", what, err)
}

// wrap adds what failed to err, unless it is one of the domain's answers.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrChanged), errors.Is(err, ErrBranchNotFound), errors.Is(err, ErrLabelNotFound),
		errors.Is(err, ErrLabelChanged), errors.Is(err, ErrLabelTaken), errors.As(err, new(*RelationError)):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}
