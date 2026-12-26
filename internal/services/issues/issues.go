// Package issues is the domain of an organization's issues: the work its members create, assign, relate to each other
// and move through nine statuses, each named by the organization's issue key and a number, such as ACME-42. It knows nothing of HTTP or
// PostgreSQL: adapters bring those through its port, Store, and every permission check goes through sign-in's
// authorizer (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issues.mdx).
package issues

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// Status is where an issue stands. Nine are fixed, in the order work goes through them. Blocked means the
// work waits for something: a person or an agent sets it, and the branches never do. Merged means the work is in main
// and waits for its delivery, so the issue is still open. Delivered, Canceled and Duplicate close an issue. An issue is
// a Duplicate while it duplicates another issue, and only then.
type Status string

// The nine statuses.
const (
	StatusBacklog    Status = "backlog"
	StatusTodo       Status = "todo"
	StatusInProgress Status = "in_progress"
	StatusBlocked    Status = "blocked"
	StatusInReview   Status = "in_review"
	StatusMerged     Status = "merged"
	StatusDelivered  Status = "delivered"
	StatusCanceled   Status = "canceled"
	StatusDuplicate  Status = "duplicate"
)

// Statuses lists the statuses in their order.
var Statuses = []Status{StatusBacklog, StatusTodo, StatusInProgress, StatusBlocked, StatusInReview, StatusMerged, StatusDelivered, StatusCanceled, StatusDuplicate}

// Closed reports whether the status closes an issue: Delivered, Canceled or Duplicate.
func (s Status) Closed() bool {
	return s == StatusDelivered || s == StatusCanceled || s == StatusDuplicate
}

// Priority is how urgent an issue is: none, or urgent (1) to low (4), as Linear numbers them.
type Priority int

// The five priorities.
const (
	PriorityNone Priority = iota
	PriorityUrgent
	PriorityHigh
	PriorityMedium
	PriorityLow
)

// priorityNames are the priorities' names, by number.
var priorityNames = []string{"none", "urgent", "high", "medium", "low"}

// String is the priority's name.
func (p Priority) String() string {
	if p < PriorityNone || p > PriorityLow {
		return strconv.Itoa(int(p))
	}
	return priorityNames[p]
}

// ParsePriority is the priority name names, or a *orgs.ValidationError.
func ParsePriority(name string) (Priority, error) {
	i := slices.Index(priorityNames, name)
	if i < 0 {
		return PriorityNone, &orgs.ValidationError{Field: "priority", Code: "priority.invalid", Message: "none, urgent, high, medium or low"}
	}
	return Priority(i), nil
}

// Estimate is how big an issue is: a size from XS to XL, or none. It is a size, not a number: nothing adds them up.
type Estimate string

// The sizes. EstimateNone is an issue nobody sized.
const (
	EstimateNone Estimate = ""
	EstimateXS   Estimate = "xs"
	EstimateS    Estimate = "s"
	EstimateM    Estimate = "m"
	EstimateL    Estimate = "l"
	EstimateXL   Estimate = "xl"
)

// Estimates lists the sizes, smallest first, after none.
var Estimates = []Estimate{EstimateNone, EstimateXS, EstimateS, EstimateM, EstimateL, EstimateXL}

// String is the size's name: none for EstimateNone.
func (e Estimate) String() string {
	if e == EstimateNone {
		return "none"
	}
	return string(e)
}

// ParseEstimate is the size name names, or a *orgs.ValidationError: none, xs, s, m, l or xl.
func ParseEstimate(name string) (Estimate, error) {
	e := Estimate(name)
	if name == "none" {
		e = EstimateNone
	}
	if name == "" || !slices.Contains(Estimates, e) {
		return EstimateNone, &orgs.ValidationError{Field: "estimate", Code: "estimate.invalid", Message: "none, xs, s, m, l or xl"}
	}
	return e, nil
}

// Principal is who an issue is assigned to, who created it, or who changed it.
type Principal struct {
	ID          uuid.UUID
	DisplayName string
	// Username is its username; empty for a principal that holds none.
	Username string
	// IsAgent is whether it is one of the organization's agents, whom assigning the issue hands it as a task.
	IsAgent bool
}

// Task is the task an issue's agent assignee works on it in: the newest its assignment gave the agent.
type Task struct {
	Number int64
	State  agents.TaskState
	// RepoID is the repository it works in, whose readers alone see the task; uuid.Nil for none.
	RepoID uuid.UUID
}

// Repository is the repository an issue is about.
type Repository struct {
	ID   uuid.UUID
	Slug string
	Name string
}

// BranchSummary is a branch linked to an issue, as the issue itself and the lists of issues show it: its repository, by
// ID and slug, its name, whether it was deleted since, and how far it got.
type BranchSummary struct {
	Repository Repository
	Name       string
	Deleted    bool
	Stage      Stage
}

// Issue is a piece of an organization's work, or an epic, which holds the issues of a large one.
type Issue struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	Kind  Kind
	// OrgSlug and Key are its organization's slug and issue key as they are now: Key and Number make its identifier.
	OrgSlug string
	Key     string
	Number  int
	// Title is its subject line: one line of Markdown.
	Title string
	// Description is Markdown, or MDX when it uses one of Components (DescriptionFormat). DescriptionHTML is a
	// Markdown one rendered, which only reading one issue answers. The Console renders an MDX one in the browser.
	Description     string
	DescriptionHTML string
	Status          Status
	// StatusOrigin says who set its status last: a person, its branches, or an epic's issues. Only Cobranch sets it.
	StatusOrigin StatusOrigin
	Priority     Priority
	Estimate     Estimate
	// Assignee is who works on it; nil for nobody, or once they are gone.
	Assignee *Principal
	// Task is the task its assignee works on it in, when its assignee is an agent; nil otherwise, and for a viewer who
	// doesn't read the repository the task works in.
	Task *Task
	// Repository is the repository it belongs to, whose permissions say who reads and changes it; nil for a viewer who
	// doesn't read it, even one who reads this issue, and for an issue from before each had one, which only who holds issues.read at the organization
	// reads.
	Repository *Repository
	// Branches are the branches linked to it, in the repositories the viewer reads: the live ones first, and of each kind
	// the one linked last first.
	Branches []BranchSummary
	// Epic is the epic it is in; nil for none, for an epic itself, and for a viewer who doesn't read the epic.
	Epic *RelatedIssue
	// Progress is how far an epic is, over the issues its viewer reads. It is nil when there is none to count, and for
	// an issue. The service adds it up from Tallies.
	Progress *Progress
	// Tallies are an epic's progress by the repository its issues are about, as the store reads them.
	Tallies []Tally
	// Labels are the organization's labels it carries, by name.
	Labels []IssueLabel
	// BlockedBy are the identifiers of the open issues the viewer reads that block it. The service picks them from
	// Blockers. They change no status: an issue is Blocked only once someone says so.
	BlockedBy []string
	// Blockers are the open issues that block it, by number, as the store reads them.
	Blockers []Blocker
	// CreatedBy is who created it; nil once they are gone.
	CreatedBy *Principal
	CreatedAt time.Time
	UpdatedAt time.Time
	// ClosedAt is when it was last closed; nil while it is open.
	ClosedAt *time.Time
	// Version counts its changes from 1: it is its ETag, which a change names to refuse one made meanwhile.
	Version int64
	// ViewerPermissions are which of issues.read, issues.write and issues.manage its viewer holds on it, through a role on
	// it, on its repository or at the organization. The service sets them.
	ViewerPermissions []string
	// Group is the value of each group a grouped list lists it under, one for each level of the grouping. It is empty
	// anywhere else.
	Group []string
}

// Blocker is an open issue that blocks another.
type Blocker struct {
	ID     uuid.UUID
	Number int
	// RepositoryID is the repository it is about; uuid.Nil for none.
	RepositoryID uuid.UUID
}

// Identifier is how people name the issue: its organization's key and its number, such as ACME-42.
func (i Issue) Identifier() string {
	return fmt.Sprintf("%s-%d", i.Key, i.Number)
}

// LiveBranch is the live branch linked to the issue last, of those it shows; nil for none.
func (i Issue) LiveBranch() *BranchSummary {
	if len(i.Branches) == 0 || i.Branches[0].Deleted {
		return nil
	}
	return &i.Branches[0]
}

// Input is what creates an issue. A zero Kind is an issue, and a zero Status is Backlog; a nil AssigneeID or
// an EpicNumber of 0 is none. RepositoryID is the repository it belongs to, which every new issue names.
type Input struct {
	Kind         Kind
	Title        string
	Description  string
	Status       Status
	Priority     Priority
	Estimate     Estimate
	AssigneeID   uuid.UUID
	RepositoryID uuid.UUID
	// EpicNumber is the number of the epic it is in.
	EpicNumber int
	// LabelIDs are the organization's labels it carries.
	LabelIDs []uuid.UUID
}

// Patch is what changes an issue: each field that isn't nil. A uuid.Nil AssigneeID unassigns it; a uuid.Nil
// RepositoryID is refused, since an issue belongs to a repository.
type Patch struct {
	Title        *string
	Description  *string
	Status       *Status
	Priority     *Priority
	Estimate     *Estimate
	AssigneeID   *uuid.UUID
	RepositoryID *uuid.UUID
	// EpicNumber is the number of the epic it is in from now on; 0 for none.
	EpicNumber *int
	// LabelIDs are the labels it carries from now on, in place of those it did; empty for none.
	LabelIDs *[]uuid.UUID
	// Version is the version of the issue the change was made from, which refuses one made meanwhile with
	// ErrChanged; 0 changes whichever is there.
	Version int64
}

// Change is a field an issue's change changed, with its value before and after as people read it: a status's, a
// priority's and an estimate's names, an assignee's display name, a repository's slug, the labels' names by name,
// comma-separated, an epic's identifier; "" for none. FromID and ToID are the assignee, the
// repository or the epic they name.
type Change struct {
	Field  string
	From   string
	To     string
	FromID uuid.UUID
	ToID   uuid.UUID
}

// Event is something that happened to an issue, by whom and when: issue.created, issue.imported, issue.changed with its changes,
// issue.branch_linked and issue.branch_unlinked with the branch, issue.relation_added and issue.relation_removed with
// the relation, issue.artifact_added, issue.artifact_opened, issue.artifact_closed and issue.artifact_removed with the
// artifact, or issue.task_started, by an agent, with its task.
type Event struct {
	ID   uuid.UUID
	Kind string
	// Actor is who did it; nil once they are gone.
	Actor *Principal
	// App is the app Actor acted through, if any: an app a person let act as them; zero for none.
	App     auth.OAuthClient
	At      time.Time
	Changes []Change
	// StatusOrigin is who set the status, on an issue.changed that changed it: a person, the branches, or an epic's
	// issues. It is empty on the events recorded before Cobranch kept it.
	StatusOrigin StatusOrigin
	// Cause is the branch behind an issue.changed that the branches made, or the issue behind one that an epic's issues
	// made, and what happened to it; nil otherwise.
	Cause *EventCause
	// IssueRepositoryIDs are the repositories that the epics and the issue which Changes and Cause name are about now, by
	// their IDs: uuid.Nil for none. An issue deleted since isn't there.
	IssueRepositoryIDs map[uuid.UUID]uuid.UUID
	// Branch is the branch a link or an unlink names; nil for the other kinds.
	Branch *EventBranch
	// Task is the task an issue.task_started names; nil for the other kinds.
	Task *EventTask
	// Relation is the relation an issue.relation_added or issue.relation_removed names; nil for the other kinds.
	Relation *EventRelation
	// Artifact is the artifact an issue.artifact_* names; nil for the other kinds.
	Artifact *EventArtifact
}

// EventTask is the task an agent assignee started on an issue: its number, the repository it works in (uuid.Nil for
// none), whose readers alone see it, and the name of the branch it works on, once it has one.
type EventTask struct {
	Number int64
	RepoID uuid.UUID
	Branch string
}

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is an issue that isn't there, an organization the viewer may not see, or an assignee or repository
	// that isn't the organization's.
	ErrNotFound = errors.New("not found")
	// ErrChanged is a change or deletion that names a version of an issue it no longer is.
	ErrChanged = errors.New("the issue changed since it was read")
)

// The longest title and description, in characters.
const (
	MaxTitle       = 200
	MaxDescription = 65536
)

// Stale reports whether a change that names version want is refused by an issue at version got.
func Stale(want, got int64) bool {
	return want > 0 && want != got
}

// ValidateTitle normalizes a title, or refuses it: 1 to 200 characters on one line, trimmed.
func ValidateTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || !utf8.ValidString(title) || utf8.RuneCountInString(title) > MaxTitle || strings.ContainsAny(title, "\r\n") {
		return title, &orgs.ValidationError{Field: "title", Code: "title.invalid", Message: "a title is 1 to 200 characters on one line"}
	}
	return title, nil
}

// ValidateDescription refuses a description of more than 65,536 characters, or that isn't UTF-8.
func ValidateDescription(description string) error {
	if !utf8.ValidString(description) || utf8.RuneCountInString(description) > MaxDescription {
		return &orgs.ValidationError{Field: "description", Code: "description.invalid", Message: "a description is at most 65536 characters"}
	}
	return nil
}

// ValidateStatus refuses a status that isn't one of the nine.
func ValidateStatus(field string, s Status) error {
	if !slices.Contains(Statuses, s) {
		return &orgs.ValidationError{Field: field, Code: "status.invalid", Message: "backlog, todo, in_progress, blocked, in_review, merged, delivered, canceled or duplicate"}
	}
	return nil
}

// ErrSetDuplicate refuses status Duplicate where it is set by hand: an issue becomes a duplicate only by duplicating
// another, which the relation does.
var ErrSetDuplicate = &orgs.ValidationError{Field: "status", Code: "status.duplicate",
	Message: "an issue becomes a duplicate by duplicating another: add the relation, PUT /v1/orgs/{org}/issues/{number}/relations/duplicates/{other}"}

// ErrSetStatusOrigin refuses a change that names who set the status. Only Cobranch sets it: a change that sets the
// status sets it to hand.
var ErrSetStatusOrigin = &orgs.ValidationError{Field: "statusOrigin", Code: "statusOrigin.read_only",
	Message: "only Cobranch sets it: a change of the status sets it to hand"}

// ValidateSetStatus refuses a status that a new issue or a change may not set: one that isn't a status, or Duplicate,
// which only a relation sets (ErrSetDuplicate).
func ValidateSetStatus(s Status) error {
	if s == StatusDuplicate {
		return ErrSetDuplicate
	}
	return ValidateStatus("status", s)
}

// ValidateEstimate refuses an estimate that isn't none or one of the five sizes.
func ValidateEstimate(e Estimate) error {
	if !slices.Contains(Estimates, e) {
		return &orgs.ValidationError{Field: "estimate", Code: "estimate.invalid", Message: "none, xs, s, m, l or xl"}
	}
	return nil
}

// ValidatePriority refuses a priority that isn't one of the five.
func ValidatePriority(p Priority) error {
	if p < PriorityNone || p > PriorityLow {
		return &orgs.ValidationError{Field: "priority", Code: "priority.invalid", Message: "none, urgent, high, medium or low"}
	}
	return nil
}

// Validate normalizes in, or refuses it: its kind (an issue when empty), title, description, status (Backlog when
// empty, never Duplicate), priority and estimate.
func Validate(in Input) (Input, error) {
	if in.Kind == "" {
		in.Kind = KindIssue
	}
	if in.Status == "" {
		in.Status = StatusBacklog
	}
	title, err := ValidateTitle(in.Title)
	in.Title = title
	if err := errors.Join(ValidateKind(in.Kind), err, ValidateDescription(in.Description), ValidateSetStatus(in.Status), ValidatePriority(in.Priority),
		ValidateEstimate(in.Estimate)); err != nil {
		return in, err
	}
	return in, nil
}

// ParseIdentifier is the number an identifier such as ACME-42 names, whatever its key and case, or of a bare number
// such as 42; false for anything else.
func ParseIdentifier(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '-'); i >= 0 {
		key := s[:i]
		if key == "" || strings.IndexFunc(key, func(r rune) bool { return !isAlnum(r) }) >= 0 {
			return 0, false
		}
		s = s[i+1:]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || strings.HasPrefix(s, "+") {
		return 0, false
	}
	return n, true
}

func isAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}
