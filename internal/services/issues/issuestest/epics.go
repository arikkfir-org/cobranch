package issuestest

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/issues"
)

// epicOf is the epic the issue is in, as it is now; nil for none.
func (s *Store) epicOf(issue issues.Issue) *issues.RelatedIssue {
	if issue.Epic == nil {
		return nil
	}
	epic, ok := s.byID(issue.Epic.ID)
	if !ok {
		return nil
	}
	return &issues.RelatedIssue{ID: epic.ID, Key: s.Orgs.Orgs[epic.OrgID].IssueKey, Number: epic.Number, Title: epic.Title, Status: epic.Status,
		RepositoryID: repoOf(epic.Repository)}
}

// issuesOf lists the issues in the epic of id.
func (s *Store) issuesOf(id uuid.UUID) []issues.Issue {
	var out []issues.Issue
	for _, i := range s.Issues {
		if i.Epic != nil && i.Epic.ID == id {
			out = append(out, i)
		}
	}
	return out
}

// talliesOf are the tallies of the epic of id, as the database counts them; nil for an issue.
func (s *Store) talliesOf(id uuid.UUID) []issues.Tally {
	var out []issues.Tally
	for _, i := range s.issuesOf(id) {
		out = tallied(out, i)
	}
	return out
}

// tallied is tallies with issue i counted in its repository's, unless it is Canceled or Duplicate.
func tallied(tallies []issues.Tally, i issues.Issue) []issues.Tally {
	if i.Status == issues.StatusCanceled || i.Status == issues.StatusDuplicate {
		return tallies
	}
	n := slices.IndexFunc(tallies, func(t issues.Tally) bool { return t.RepositoryID == repoOf(i.Repository) })
	if n < 0 {
		n, tallies = len(tallies), append(tallies, issues.Tally{RepositoryID: repoOf(i.Repository)})
	}
	tallies[n].IssueCount++
	if i.Status == issues.StatusDelivered {
		tallies[n].DeliveredCount++
	}
	return tallies
}

// epicNumbers lists the numbers of the organization's epics.
func (s *Store) epicNumbers(orgID uuid.UUID) []int {
	var out []int
	for _, i := range s.Issues {
		if i.OrgID == orgID && i.Kind == issues.KindEpic {
			out = append(out, i.Number)
		}
	}
	return out
}

// move gives the issue at i the status to, which origin set.
func (s *Store) move(i int, to issues.Status, origin issues.StatusOrigin) {
	issue := &s.Issues[i]
	switch {
	case !to.Closed():
		issue.ClosedAt = nil
	case !issue.Status.Closed():
		now := time.Now()
		issue.ClosedAt = &now
	}
	issue.Status, issue.StatusOrigin = to, origin
	issue.Version++
}

// followIssue has epic follow its issues, as the database does after what happened to issue, and records issue.changed
// naming the issue when that moves it. A nil epic is none.
func (s *Store) followIssue(actor uuid.UUID, issue issues.Issue, epic *issues.RelatedIssue, event issues.CauseEvent) {
	if epic == nil {
		return
	}
	i := slices.IndexFunc(s.Issues, func(i issues.Issue) bool { return i.ID == epic.ID })
	if i < 0 {
		return
	}
	var issueStatuses []issues.Status
	for _, in := range s.issuesOf(epic.ID) {
		issueStatuses = append(issueStatuses, in.Status)
	}
	from := s.Issues[i].Status
	to := issues.EpicStatus(from, s.Issues[i].StatusOrigin, issueStatuses)
	if to == from {
		return
	}
	s.move(i, to, issues.StatusOriginIssues)
	s.Events[epic.ID] = append(s.Events[epic.ID], issues.Event{ID: uuid.New(), Kind: "issue.changed",
		Actor:   &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]},
		Changes: []issues.Change{{Field: "status", From: string(from), To: string(to)}}, StatusOrigin: issues.StatusOriginIssues,
		Cause: &issues.EventCause{Issue: &issues.RelatedIssue{ID: issue.ID, Number: issue.Number}, Event: event}})
}

// followChanges has the epics that changes to the issue may move follow it.
func (s *Store) followChanges(actor uuid.UUID, issue issues.Issue, changes []issues.Change) {
	for _, c := range changes {
		switch c.Field {
		case "status":
			s.followIssue(actor, issue, issue.Epic, issues.IssueStatusChanged)
		case "epic":
			s.followIssue(actor, issue, &issues.RelatedIssue{ID: c.FromID}, issues.IssueLeft)
			s.followIssue(actor, issue, &issues.RelatedIssue{ID: c.ToID}, issues.IssueJoined)
		}
	}
}

// empty takes the issues of a deleted epic out of it, each with its event.
func (s *Store) empty(actor uuid.UUID, epic issues.Issue) {
	for i := range s.Issues {
		if s.Issues[i].Epic == nil || s.Issues[i].Epic.ID != epic.ID {
			continue
		}
		s.Issues[i].Epic = nil
		s.Issues[i].Version++
		s.event(actor, s.Issues[i].ID, "issue.changed", []issues.Change{{Field: "epic", From: epic.Identifier(), FromID: epic.ID}})
	}
}

// namedRepositories are the repositories of the epics and the issue that the event names, as the database finds them.
func (s *Store) namedRepositories(e issues.Event) map[uuid.UUID]uuid.UUID {
	out := map[uuid.UUID]uuid.UUID{}
	add := func(id uuid.UUID) {
		if issue, ok := s.byID(id); ok {
			out[id] = repoOf(issue.Repository)
		}
	}
	for _, c := range e.Changes {
		if c.Field == "epic" {
			add(c.FromID)
			add(c.ToID)
		}
	}
	if e.Cause != nil && e.Cause.Issue != nil {
		add(e.Cause.Issue.ID)
	}
	return out
}

// compareByHand orders two issues of one epic by its order, those that aren't in it last, by number.
func (s *Store) compareByHand(a, b issues.Issue) int {
	rank := func(i issues.Issue) int {
		if n := slices.Index(s.Orders[i.Epic.ID], i.ID); n >= 0 {
			return n
		}
		return len(s.Issues)
	}
	return cmp.Or(rank(a)-rank(b), a.Number-b.Number)
}

// EpicOrder lists the IDs of the epic's issues in its order.
func (s *Store) EpicOrder(_ context.Context, epicID uuid.UUID) ([]uuid.UUID, error) {
	if _, ok := s.byID(epicID); !ok {
		return nil, issues.ErrNotFound
	}
	list := s.issuesOf(epicID)
	slices.SortFunc(list, s.compareByHand)
	out := make([]uuid.UUID, 0, len(list))
	for _, i := range list {
		out = append(out, i.ID)
	}
	return out, nil
}

// SaveEpicOrder keeps the order of the epic's issues.
func (s *Store) SaveEpicOrder(_ context.Context, _, _, epicID uuid.UUID, issueIDs []uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	s.Orders[epicID] = issueIDs
	return nil
}
