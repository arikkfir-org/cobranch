package issues

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs"
)

// Kind is what an issue is: an issue, or an epic, which holds the issues of one large piece of work
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/epics.mdx). It is set when the issue is
// created, and never changes.
type Kind string

// The two kinds.
const (
	KindIssue Kind = "issue"
	KindEpic  Kind = "epic"
)

// Kinds lists the kinds.
var Kinds = []Kind{KindIssue, KindEpic}

// ValidateKind refuses a kind that isn't issue or epic.
func ValidateKind(k Kind) error {
	if !slices.Contains(Kinds, k) {
		return &orgs.ValidationError{Field: "kind", Code: "kind.invalid", Message: "issue or epic"}
	}
	return nil
}

// The refusals of an issue's epic.
var (
	// ErrInvalidEpic refuses a number that names no epic of the organization, or one that the viewer doesn't read.
	ErrInvalidEpic = &orgs.ValidationError{Field: "epicNumber", Code: "epic.invalid", Message: "not an epic of this organization that you read"}
	// errNestedEpic refuses an epic for an epic.
	errNestedEpic = &orgs.ValidationError{Field: "epicNumber", Code: "epic.nested", Message: "an epic is in no other epic"}
)

// Progress is how far an epic is: how many issues it holds, but the Canceled and the Duplicate, and how many of those
// are Delivered.
type Progress struct {
	IssueCount     int
	DeliveredCount int
}

// Tally is an epic's progress over its issues about one repository.
type Tally struct {
	// RepositoryID is the repository; uuid.Nil for the issues about none.
	RepositoryID uuid.UUID
	Progress
}

// progressOf adds up the tallies of the epic's issues that r reaches: of the repositories it covers, and of the single
// issues in the others; nil when there is none to count.
func progressOf(epic Issue, r reach) *Progress {
	var p Progress
	add := func(t Tally) {
		p.IssueCount += t.IssueCount
		p.DeliveredCount += t.DeliveredCount
	}
	for _, t := range epic.Tallies {
		if r.coversRepository(t.RepositoryID) {
			add(t)
		}
	}
	for _, t := range r.tallies[epic.ID] {
		if !r.coversRepository(t.RepositoryID) {
			add(t)
		}
	}
	if p.IssueCount == 0 {
		return nil
	}
	return &p
}

// EpicStatus is the status that an epic takes from its issues, whose statuses are issueStatuses, each any number of
// times. status is the epic's status now, and origin says who set it. Some statuses stay: Duplicate, Canceled set by a
// person, and any status of an epic without issues. When every issue is Canceled or Duplicate, the epic is Canceled.
// Otherwise the other issues decide. An epic isn't as far as its least advanced issue, as an issue is as far as its
// least advanced branch: once any of its issues started, it has started too. Cobranch calls EpicStatus only when an
// issue changes status, joins the epic or leaves it, so a status set by hand holds until then. An issue imported into the
// epic moves nothing.
func EpicStatus(status Status, origin StatusOrigin, issueStatuses []Status) Status {
	if status == StatusDuplicate || (status == StatusCanceled && origin == StatusOriginHand) || len(issueStatuses) == 0 {
		return status
	}
	left := slices.DeleteFunc(slices.Clone(issueStatuses), func(s Status) bool { return s == StatusCanceled || s == StatusDuplicate })
	if len(left) == 0 {
		return StatusCanceled
	}
	each := func(among ...Status) bool {
		return !slices.ContainsFunc(left, func(s Status) bool { return !slices.Contains(among, s) })
	}
	switch {
	case each(StatusDelivered):
		return StatusDelivered
	case each(StatusMerged, StatusDelivered):
		return StatusMerged
	case each(StatusBacklog):
		return StatusBacklog
	case each(StatusBacklog, StatusTodo):
		return StatusTodo
	}
	return StatusInProgress
}

// epicOf is the epic of number that an issue of kind joins, for a viewer who reaches r; nil for 0, which is none.
// Any number that isn't an epic's that r reaches is ErrInvalidEpic.
func (s *Service) epicOf(ctx context.Context, orgID uuid.UUID, kind Kind, number int, r reach) (*RelatedIssue, error) {
	switch {
	case number == 0:
		return nil, nil
	case kind == KindEpic:
		return nil, errNestedEpic
	}
	epic, err := s.store.Get(ctx, orgID, number)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidEpic
	}
	if err != nil {
		return nil, fmt.Errorf("finding the epic: %w", err)
	}
	if epic.Kind != KindEpic || !r.covers(epic) {
		return nil, ErrInvalidEpic
	}
	out := relatedOf(epic)
	return &out, nil
}

// join is next in the epic that number names, and its change; next as it is for nil. Moving an issue into an epic
// takes reading both: an issue that r doesn't reach is ErrNotFound.
func (s *Service) join(ctx context.Context, cur, next Issue, changes []Change, number *int, r reach) (Issue, []Change, error) {
	if number == nil {
		return next, changes, nil
	}
	if *number != 0 && !r.covers(cur) {
		return Issue{}, nil, ErrNotFound
	}
	epic, err := s.epicOf(ctx, cur.OrgID, cur.Kind, *number, r)
	if err != nil {
		return Issue{}, nil, err
	}
	c := Change{Field: "epic"}
	if cur.Epic != nil {
		c.From, c.FromID = cur.Epic.Identifier(), cur.Epic.ID
	}
	if epic != nil {
		c.To, c.ToID = epic.Identifier(), epic.ID
	}
	if c.FromID == c.ToID {
		return next, changes, nil
	}
	next.Epic = epic
	return next, append(changes, c), nil
}

// current is issue as the store has it once the epic it is in followed the change that left it so, which happens as
// the change commits.
func (s *Service) current(ctx context.Context, issue Issue) (Issue, error) {
	if issue.Epic == nil {
		return issue, nil
	}
	out, err := s.store.Get(ctx, issue.OrgID, issue.Number)
	return out, wrap("reading the issue back", err)
}

// hideIssues leaves out of events the epics that r doesn't reach, and the issues behind an epic's moves. An issue
// joined or left such an epic unseen, so a change of nothing else goes whole. A deleted issue shows only to those who
// reach every issue. The rest take key, the key of the events' issue.
func hideIssues(events []Event, key string, r reach) []Event {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		reached := func(id uuid.UUID) bool {
			repoID, exists := e.IssueRepositoryIDs[id]
			return r.everyIssue || (exists && r.coversIssue(id, repoID))
		}
		changes := shownChanges(e.Changes, key, reached)
		if len(changes) == 0 && len(e.Changes) > 0 {
			continue
		}
		e.Changes = changes
		if e.Cause != nil && e.Cause.Issue != nil {
			cause := *e.Cause
			if reached(cause.Issue.ID) {
				issue := *cause.Issue
				issue.Key = key
				cause.Issue = &issue
			} else {
				cause.Issue = nil
			}
			e.Cause = &cause
		}
		out = append(out, e)
	}
	return out
}

// shownChanges are changes as an event shows them: without a change between epics that aren't reached.
func shownChanges(changes []Change, key string, reached func(uuid.UUID) bool) []Change {
	var out []Change
	for _, c := range changes {
		if c.Field == "epic" {
			c.From, c.FromID = shownEpic(c.From, c.FromID, key, reached)
			c.To, c.ToID = shownEpic(c.To, c.ToID, key, reached)
			if c.FromID == uuid.Nil && c.ToID == uuid.Nil {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// shownEpic is one side of a change of an issue's epic, id, as an event shows it: its identifier under key, or nothing
// for an epic that isn't reached. identifier is the one the change recorded, under the key of its time.
func shownEpic(identifier string, id uuid.UUID, key string, reached func(uuid.UUID) bool) (string, uuid.UUID) {
	number, ok := ParseIdentifier(identifier)
	if id == uuid.Nil || !ok || !reached(id) {
		return "", uuid.Nil
	}
	return Issue{Key: key, Number: number}.Identifier(), id
}
