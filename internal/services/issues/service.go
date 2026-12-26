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

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/limits"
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
	// Import records the issue under its number, with its dates, its creator and comments, and event issue.imported, and
	// answers it as kept; the organization's next issue takes a number after it. ErrNumberTaken when another issue has
	// its number.
	Import(ctx context.Context, actor uuid.UUID, issue Issue, comments []ImportedComment) (Issue, error)
	// Get finds one of the organization's issues by number, or ErrNotFound.
	Get(ctx context.Context, orgID uuid.UUID, number int) (Issue, error)
	// List lists a page of the organization's issues that q matches, in its groups and its order, and whether more
	// follow.
	List(ctx context.Context, orgID uuid.UUID, q Query) ([]Issue, bool, error)
	// Groups counts the organization's issues that q matches, in all and in each of its groups.
	Groups(ctx context.Context, orgID uuid.UUID, q Query) (Groups, error)
	// Update writes issue's fields over the one at version, records event issue.changed with its changes when it has
	// any, and answers it as kept, or ErrChanged when it is at another version now, or ErrNotFound when it is gone. A
	// change of an issue's status, and an issue that joins an epic or leaves it, here or by any other write, moves its
	// epic as EpicStatus says, once the outermost transaction made every other change.
	Update(ctx context.Context, actor uuid.UUID, issue Issue, version int64, changes []Change) (Issue, error)
	// Delete deletes the issue at version with its events and records event issue.deleted at the organization, or
	// ErrChanged when it is at another version now, or ErrNotFound when it is gone. An epic's issues stay, in no epic.
	Delete(ctx context.Context, actor uuid.UUID, issue Issue, version int64) error
	// LockRepositoryIssues locks the repository's issues and epics, and what their deletion changes elsewhere, until the
	// transaction of ctx ends. It answers the numbers of the repository's own, its epics last.
	LockRepositoryIssues(ctx context.Context, orgID, repoID uuid.UUID) ([]int, error)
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
	// Tallies counts the issues of issueIDs that are in an epic, by the epic and then by repository, as an epic's own
	// Tallies count every one of its issues.
	Tallies(ctx context.Context, orgID uuid.UUID, issueIDs []uuid.UUID) (map[uuid.UUID][]Tally, error)
	LabelStore
	ViewStore
	ArtifactStore
	AccessStore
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
	// EpicOrder locks the epic until the transaction of ctx ends, so another change of its order waits for it, and lists
	// the IDs of its issues in the order people gave them. Those nobody placed come last, by number. ErrNotFound when
	// the epic is gone.
	EpicOrder(ctx context.Context, epicID uuid.UUID) ([]uuid.UUID, error)
	// SaveEpicOrder sets the order of the epic's issues, for actor. It is no event of the epic.
	SaveEpicOrder(ctx context.Context, actor, orgID, epicID uuid.UUID, issueIDs []uuid.UUID) error
	// DeliverMerges records the merges that every environment of main holds but that no delivery recorded, in every
	// organization, one repository at a time, and moves their issues, for Cobranch. It answers how many branches it
	// delivered.
	DeliverMerges(ctx context.Context) (int, error)
}

// Renderer renders an issue's description, as the code browsing design renders a repository's Markdown.
type Renderer = code.Renderer

// The permissions issues take. Reading, writing and managing are held at the organization, for every issue, or on a
// repository, for its issues. Reading and writing are held on a single issue too (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-access.mdx).
const (
	// PermRead reads issues and their activity.
	PermRead = "issues.read"
	// PermWrite creates issues and changes any of their fields.
	PermWrite = "issues.write"
	// PermManage deletes issues. At the organization, it also manages the labels and other people's shared views.
	PermManage = "issues.manage"
	// PermImport brings in issues from elsewhere, whose creators and comments' authors it names. It is held at the
	// organization alone.
	PermImport = "issues.import"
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
	files    Files
	uploads  FileUploads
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

// reach is the organization's issues that one of a viewer's permissions covers: every one, when it is held at the
// organization, and otherwise those of the repositories where it is held, such as a public repository's, and the
// single ones it is held on. Which permission it is depends on who made it: reaches answers what a viewer reads.
type reach struct {
	everyIssue bool
	repoIDs    []uuid.UUID
	issueIDs   []uuid.UUID
	// tallies are what the issues of issueIDs add to their epics' progress, by epic: only a sight's readable has them.
	tallies map[uuid.UUID][]Tally
}

// covers reports whether r reaches issue, as the store keeps it.
func (r reach) covers(issue Issue) bool {
	return r.coversIssue(issue.ID, issue.Repository.ID)
}

// coversIssue reports whether r reaches the issue of issueID, which is in the repository of repoID.
func (r reach) coversIssue(issueID, repoID uuid.UUID) bool {
	return r.coversRepository(repoID) || slices.Contains(r.issueIDs, issueID)
}

// coversRepository reports whether r reaches every issue in the repository of repoID.
func (r reach) coversRepository(repoID uuid.UUID) bool {
	return r.everyIssue || slices.Contains(r.repoIDs, repoID)
}

// scopeIDs are the repositories and the single issues r is limited to; nil when it covers every issue.
func (r reach) scopeIDs() []uuid.UUID {
	if r.everyIssue {
		return nil
	}
	// A reach of none is an empty slice, never nil, which is every issue: slices.Concat would answer nil for it.
	return append(append(make([]uuid.UUID, 0, len(r.repoIDs)+len(r.issueIDs)), r.repoIDs...), r.issueIDs...)
}

// placed reports whether r reaches the issues of a place, the organization or a repository, rather than single ones
// alone: what creating an issue and sharing a view take.
func (r reach) placed() bool {
	return r.everyIssue || len(r.repoIDs) > 0
}

// empty reports whether r reaches no issue.
func (r reach) empty() bool {
	return !r.placed() && len(r.issueIDs) == 0
}

// sight is what a viewer holds on the organization's issues, which says how each looks to them: the issues they read,
// change and manage, and the repositories they read.
type sight struct {
	readable, writable, manageable reach
	repoIDs                        []uuid.UUID
}

// of is issue as g's viewer sees it, with what they may do with it.
func (g sight) of(issue Issue) Issue {
	repoID := issue.Repository.ID // before it is hidden
	issue = shown(marked(issue, g.readable), g.repoIDs)
	issue.ViewerPermissions = []string{}
	for _, held := range []struct {
		permission string
		r          reach
	}{{PermRead, g.readable}, {PermWrite, g.writable}, {PermManage, g.manageable}} {
		if held.r.coversIssue(issue.ID, repoID) {
			issue.ViewerPermissions = append(issue.ViewerPermissions, held.permission)
		}
	}
	return issue
}

// marked is issue with the open issues that block it, its epic and an epic's progress as a viewer who reaches r sees
// them: by the issues in r.
func marked(issue Issue, r reach) Issue {
	if issue.Epic != nil && !r.coversIssue(issue.Epic.ID, issue.Epic.RepositoryID) {
		issue.Epic = nil
	}
	issue.Progress = progressOf(issue, r)
	issue.BlockedBy = nil
	for _, b := range issue.Blockers {
		if r.coversIssue(b.ID, b.RepositoryID) {
			issue.BlockedBy = append(issue.BlockedBy, Issue{Key: issue.Key, Number: b.Number}.Identifier())
		}
	}
	return issue
}

// ViewerPermissions lists which of issues.read, issues.write and issues.manage v holds at the organization or on at least
// one of its repositories, so a client knows whether to offer the organization's issues, and a new one, before it asks
// for either. A single issue shared with v counts for issues.read alone: writing it creates none. It takes org.view.
func (s *Service) ViewerPermissions(ctx context.Context, v Viewer, orgID uuid.UUID) ([]string, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.ViewerPermissions")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	permissions := []string{}
	for _, permission := range []string{PermRead, PermWrite, PermManage} {
		switch r, err := s.reachOf(ctx, v, orgID, permission); {
		case err == nil && (permission == PermRead || r.placed()):
			permissions = append(permissions, permission)
		case err != nil && !errors.Is(err, auth.ErrForbidden):
			return nil, recordFailure(span, "reading what the viewer may do with the issues", err)
		}
	}
	return permissions, nil
}

// reaches is which of the organization's issues v reads, as reachOf answers it for issues.read.
func (s *Service) reaches(ctx context.Context, v Viewer, orgID uuid.UUID) (reach, error) {
	return s.reachOf(ctx, v, orgID, PermRead)
}

// reachOf is which of the organization's issues v's permission covers: orgs.ErrNotFound without org.view, as require
// answers, and auth.ErrForbidden when v holds it neither at the organization nor on any of its repositories or its issues.
func (s *Service) reachOf(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) (reach, error) {
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return reach{}, err
	}
	r, err := s.reachBy(ctx, v, orgID, permissions, permission)
	if err != nil {
		return reach{}, err
	}
	return r, lacking(r.empty(), permission)
}

// placedReach is reachOf for what single issues don't give, such as creating an issue: auth.ErrForbidden when v holds
// permission neither at the organization nor on any of its repositories.
func (s *Service) placedReach(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) error {
	r, err := s.reachOf(ctx, v, orgID, permission)
	if err != nil {
		return err
	}
	return lacking(!r.placed(), permission)
}

// lacking is the refusal of a viewer who lacks permission everywhere it would do; nil for one who doesn't.
func lacking(isLacking bool, permission string) error {
	if !isLacking {
		return nil
	}
	return fmt.Errorf("%w: %s at the organization or on one of its repositories", auth.ErrForbidden, permission)
}

// orgPermissions lists what v holds at the organization, or answers orgs.ErrNotFound without org.view, as require does.
func (s *Service) orgPermissions(ctx context.Context, v Viewer, orgID uuid.UUID) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, orgs.PermView) {
		return nil, orgs.ErrNotFound
	}
	return permissions, nil
}

// reachBy is which of the organization's issues v's permission covers, for v who holds orgPermissions at the
// organization; none for a permission v holds nowhere.
func (s *Service) reachBy(ctx context.Context, v Viewer, orgID uuid.UUID, orgPermissions []string, permission string) (reach, error) {
	if slices.Contains(orgPermissions, permission) {
		return reach{everyIssue: true}, nil
	}
	repoIDs, err := s.authz.Repositories(ctx, v.ID, orgID, permission)
	if err != nil {
		return reach{}, fmt.Errorf("listing the repositories where the viewer holds %s: %w", permission, err)
	}
	issueIDs, err := s.authz.Issues(ctx, v.ID, orgID, permission)
	if err != nil {
		return reach{}, fmt.Errorf("listing the single issues where the viewer holds %s: %w", permission, err)
	}
	return reach{repoIDs: repoIDs, issueIDs: issueIDs}, nil
}

// sees is v's sight of the organization's issues, of a v who may read none of them: orgs.ErrNotFound without org.view.
func (s *Service) sees(ctx context.Context, v Viewer, orgID uuid.UUID) (sight, error) {
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return sight{}, err
	}
	var g sight
	for _, held := range []struct {
		permission string
		r          *reach
	}{{PermRead, &g.readable}, {PermWrite, &g.writable}, {PermManage, &g.manageable}} {
		if *held.r, err = s.reachBy(ctx, v, orgID, permissions, held.permission); err != nil {
			return sight{}, err
		}
	}
	if len(g.readable.issueIDs) > 0 {
		if g.readable.tallies, err = s.store.Tallies(ctx, orgID, g.readable.issueIDs); err != nil {
			return sight{}, fmt.Errorf("counting the single issues of the epics: %w", err)
		}
	}
	g.repoIDs, err = s.readable(ctx, v, orgID)
	return g, err
}

// reads is sees for a v who must read some of the organization's issues: auth.ErrForbidden for one who reads none.
func (s *Service) reads(ctx context.Context, v Viewer, orgID uuid.UUID) (sight, error) {
	g, err := s.sees(ctx, v, orgID)
	if err != nil {
		return sight{}, err
	}
	return g, lacking(g.readable.empty(), PermRead)
}

// allowed finds the organization's issue of number for a change that takes permission on it, with v's sight. It
// answers ErrNotFound for an issue v neither may change so nor reads, as for one that isn't there, and
// auth.ErrForbidden for one v only reads, and for any at all when v holds permission nowhere in the organization.
func (s *Service) allowed(ctx context.Context, v Viewer, orgID uuid.UUID, number int, permission string) (Issue, sight, error) {
	g, err := s.sees(ctx, v, orgID)
	if err != nil {
		return Issue{}, sight{}, err
	}
	permitted := g.writable
	if permission == PermManage {
		permitted = g.manageable
	}
	if err := lacking(permitted.empty(), permission); err != nil {
		return Issue{}, sight{}, err
	}
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, sight{}, wrap("finding the issue", err)
	}
	return issue, g, refusal(issue, permission, permitted, g.readable)
}

// refusal is why a viewer whose permission covers permitted, and who reads r, may not use it on issue; nil when they
// may.
func refusal(issue Issue, permission string, permitted, r reach) error {
	switch {
	case permitted.covers(issue):
		return nil
	case r.covers(issue):
		return fmt.Errorf("%w: %s on the repository of %s", auth.ErrForbidden, permission, issue.Identifier())
	}
	return ErrNotFound
}

// readable lists the organization's repositories v reads.
func (s *Service) readable(ctx context.Context, v Viewer, orgID uuid.UUID) ([]uuid.UUID, error) {
	ids, err := s.authz.Repositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories the viewer reads: %w", err)
	}
	return ids, nil
}

// shown is issue as v sees it: without its repository unless v reads it, without its task unless v reads the
// repository the task works in, and with the branches of the repositories v reads alone.
func shown(issue Issue, readable []uuid.UUID) Issue {
	if issue.Repository != nil && !slices.Contains(readable, issue.Repository.ID) {
		issue.Repository = nil
	}
	if issue.Task != nil && issue.Task.RepoID != uuid.Nil && !slices.Contains(readable, issue.Task.RepoID) {
		issue.Task = nil
	}
	branches := make([]BranchSummary, 0, len(issue.Branches))
	for _, b := range issue.Branches {
		if slices.Contains(readable, b.Repository.ID) {
			branches = append(branches, b)
		}
	}
	issue.Branches = branches
	return issue
}

// Get finds one of the organization's issues by number, with its description rendered; it takes issues.read, at the
// organization, on the repository the issue belongs to or on the issue.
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

// get finds the issue for v, who reads it, as v sees it: ErrNotFound when v reads other issues alone, as for an issue
// that isn't there.
func (s *Service) get(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	g, err := s.reads(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, wrap("finding the issue", err)
	}
	if !g.readable.covers(issue) {
		return Issue{}, ErrNotFound
	}
	return g.of(issue), nil
}

// find finds one of the organization's issues by number, its repository hidden unless v reads it, whatever v holds of
// issues' permissions: the answer to a change v was allowed to make, as Create's and Update's are.
func (s *Service) find(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	issue, err := s.store.Get(ctx, orgID, number)
	if err != nil {
		return Issue{}, wrap("finding the issue", err)
	}
	g, err := s.sees(ctx, v, orgID)
	if err != nil {
		return Issue{}, err
	}
	return g.of(issue), nil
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

// Create creates an issue in the organization, or an epic, numbered after its last, created by v; it takes
// issues.write on the repository it belongs to, or at the organization, and reading the epic it is in. Whom it is
// assigned to reads the repository's issues.
func (s *Service) Create(ctx context.Context, v Viewer, orgID uuid.UUID, in Input) (Issue, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Create")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()))
	g, err := s.sees(ctx, v, orgID)
	if err == nil {
		err = lacking(!g.writable.placed(), PermWrite)
	}
	if err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	if in, err = Validate(in); err != nil {
		return Issue{}, err
	}
	issue, err := s.issueFrom(ctx, v, orgID, in, PermWrite, g.readable)
	if err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	storedIssue, err := s.save(ctx, v, Issue{}, issue, func(ctx context.Context) (Issue, error) { return s.store.Create(ctx, v.ID, issue) })
	if err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	span.SetAttributes(attribute.Int("cobranch.issue.number", storedIssue.Number))
	if storedIssue, err = s.current(ctx, storedIssue); err != nil {
		return Issue{}, recordFailure(span, "creating the issue", err)
	}
	// Creating it links branches named after it in any of the organization's repositories, readable or not.
	return s.rendered(ctx, g.of(storedIssue))
}

// issueFrom is the issue in makes in the organization, created now by v, who reaches r and holds repoPermission on its
// repository: with a new ID and no number, and with whom and what in names, each checked.
func (s *Service) issueFrom(ctx context.Context, v Viewer, orgID uuid.UUID, in Input, repoPermission string, r reach) (Issue, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Issue{}, fmt.Errorf("making an ID: %w", err)
	}
	now := s.now()
	issue := Issue{ID: id, OrgID: orgID, Kind: in.Kind, Title: in.Title, Description: in.Description, Status: in.Status, StatusOrigin: StatusOriginHand, Priority: in.Priority,
		Estimate: in.Estimate, CreatedBy: &Principal{ID: v.ID}, CreatedAt: now, UpdatedAt: now, Version: 1}
	if in.Status.Closed() {
		issue.ClosedAt = &now
	}
	if issue.Repository, err = s.repository(ctx, v, orgID, in.RepositoryID, repoPermission); err != nil {
		return Issue{}, err
	}
	if issue.Assignee, err = s.assignee(ctx, orgID, in.AssigneeID); err != nil {
		return Issue{}, err
	}
	if err := s.checkAssigneeReads(ctx, issue); err != nil {
		return Issue{}, err
	}
	if issue.Labels, err = s.issueLabels(ctx, orgID, in.LabelIDs); err != nil {
		return Issue{}, err
	}
	if issue.Epic, err = s.epicOf(ctx, orgID, in.Kind, in.EpicNumber, r); err != nil {
		return Issue{}, err
	}
	return issue, nil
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

// checkAssigneeReads refuses an issue whose assignee may not read it, neither as they read its repository's issues nor
// by a role on the issue itself, with a *orgs.ValidationError.
func (s *Service) checkAssigneeReads(ctx context.Context, issue Issue) error {
	if issue.Assignee == nil {
		return nil
	}
	reads, err := s.authz.Granted(ctx, issue.Assignee.ID, PermRead, auth.ScopeRepository, issue.Repository.ID)
	if err != nil {
		return fmt.Errorf("reading whether the assignee reads the issue: %w", err)
	}
	if !reads {
		// The roles on the issue alone, since the store still has a moved one in the repository it leaves.
		grants, err := s.store.Grants(ctx, issue.OrgID, issue.ID)
		if err != nil {
			return fmt.Errorf("listing who holds a role on the issue: %w", err)
		}
		reads = slices.ContainsFunc(grants, func(g Grant) bool { return g.Principal.ID == issue.Assignee.ID })
	}
	if !reads {
		return &orgs.ValidationError{Field: "assigneeID", Code: "assignee.unreadable",
			Message: fmt.Sprintf("%s may not read the issues of this repository: give them a role that does, or assign someone else", issue.Assignee.DisplayName)}
	}
	return nil
}

// errRepositoryRequired refuses an issue without a repository: whoever may read issues there may read it.
var errRepositoryRequired = &orgs.ValidationError{Field: "repositoryID", Code: "repository.required", Message: "an issue belongs to a repository: name one"}

// ErrRepositoryDeleted refuses an issue in a repository that was deleted since the issue's change was checked.
var ErrRepositoryDeleted = &orgs.ValidationError{Field: "repositoryID", Code: "repository.invalid", Message: "not a repository of this organization: it was deleted"}

// repository is the organization's repository id names, on which v holds permission; none, or any other, is a
// *orgs.ValidationError.
func (s *Service) repository(ctx context.Context, v Viewer, orgID, id uuid.UUID, permission string) (*Repository, error) {
	if id == uuid.Nil {
		return nil, errRepositoryRequired
	}
	invalid := &orgs.ValidationError{Field: "repositoryID", Code: "repository.invalid",
		Message: "not a repository of this organization on which you hold " + permission}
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
	if !slices.Contains(permissions, permission) {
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
		errors.Is(err, ErrLabelTaken), errors.As(err, new(*RelationError)), errors.Is(err, ErrViewNotFound), errors.Is(err, ErrViewChanged),
		errors.Is(err, ErrTooManyViews), errors.Is(err, ErrBuiltInView), errors.Is(err, ErrNumberTaken),
		errors.Is(err, ErrArtifactNotFound), errors.Is(err, ErrArtifactAttached), errors.Is(err, ErrArtifactChanged), errors.Is(err, ErrGranteeNotFound),
		errors.Is(err, artifacts.ErrFilesBusy), errors.Is(err, artifacts.ErrUploadInterrupted), errors.Is(err, auth.ErrUnauthenticated),
		errors.As(err, new(*limits.ExceededError)):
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
		errors.Is(err, ErrLabelChanged), errors.Is(err, ErrLabelTaken), errors.Is(err, ErrArtifactNotFound), errors.Is(err, ErrArtifactAttached),
		errors.Is(err, ErrArtifactChanged), errors.Is(err, ErrGranteeNotFound), errors.As(err, new(*RelationError)):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}
