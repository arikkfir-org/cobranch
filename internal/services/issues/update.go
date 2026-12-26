package issues

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// Update changes the fields p names of one of the organization's issues, for v, and answers it as it now is; it takes
// issues.write on the issue, on its repository or at the organization, and reading both the issue and an epic it moves
// the issue into. Moving it to another repository takes issues.write on both repositories, not on the issue alone, since
// it changes who reads it. An issue leaves its repository only for another, and whom it is
// assigned to must read it, checked when either changes. Its labels are the organization's. A change that names a
// version the issue no
// longer is gets ErrChanged; one that changes nothing changes nothing. A change to status Duplicate is refused: the
// duplicates relation sets it. A change from Duplicate to another status removes that relation. A status set here is
// set by hand, even when it is the one the branches set.
func (s *Service) Update(ctx context.Context, v Viewer, orgID uuid.UUID, number int, p Patch) (Issue, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Update")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	cur, g, err := s.allowed(ctx, v, orgID, number, PermWrite)
	if err != nil {
		return Issue{}, recordFailure(span, "changing the issue", err)
	}
	if p.Version < 0 {
		return Issue{}, &orgs.ValidationError{Field: "version", Code: "version.invalid", Message: "a version of the issue, from 1"}
	}
	if Stale(p.Version, cur.Version) {
		return Issue{}, ErrChanged
	}
	next, changes, err := s.apply(ctx, v, cur, p, g)
	if err != nil {
		return Issue{}, recordFailure(span, "changing the issue", err)
	}
	if len(changes) == 0 && next.StatusOrigin == cur.StatusOrigin {
		return s.rendered(ctx, g.of(cur))
	}
	issue, err := s.save(ctx, v, cur, next, func(ctx context.Context) (Issue, error) {
		if cur.Status != StatusDuplicate || next.Status == StatusDuplicate {
			return s.store.Update(ctx, v.ID, next, cur.Version, changes)
		}
		var out Issue
		err := s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
			if err := s.unduplicate(ctx, v, cur); err != nil {
				return err
			}
			var err error
			out, err = s.store.Update(ctx, v.ID, next, cur.Version, changes)
			return wrap("saving the issue", err)
		})
		return out, wrap("moving the issue out of Duplicate", err)
	})
	if err != nil {
		return Issue{}, recordFailure(span, "changing the issue", err)
	}
	if issue, err = s.current(ctx, issue); err != nil {
		return Issue{}, recordFailure(span, "changing the issue", err)
	}
	return s.rendered(ctx, g.of(issue))
}

// apply is cur with p's fields, validated, and the changes they make: the time it closed when its status closes it,
// none when it opens again. g is v's sight.
func (s *Service) apply(ctx context.Context, v Viewer, cur Issue, p Patch, g sight) (Issue, []Change, error) {
	next, changes, err := applyFields(cur, p, s.now())
	if err != nil {
		return Issue{}, nil, err
	}
	if next, changes, err = s.reassign(ctx, cur, next, changes, p.AssigneeID); err != nil {
		return Issue{}, nil, err
	}
	if next, changes, err = s.relabel(ctx, cur, next, changes, p.LabelIDs); err != nil {
		return Issue{}, nil, err
	}
	if next, changes, err = s.join(ctx, cur, next, changes, p.EpicNumber, g.readable); err != nil {
		return Issue{}, nil, err
	}
	if next, changes, err = s.move(ctx, v, cur, next, changes, p.RepositoryID, g.writable); err != nil {
		return Issue{}, nil, err
	}
	if idOf(next.Assignee) != idOf(cur.Assignee) || next.Repository.ID != cur.Repository.ID {
		return next, changes, s.checkAssigneeReads(ctx, next)
	}
	return next, changes, nil
}

// applyFields is cur with p's fields that name nothing else of the organization, validated, and the changes they make,
// at now.
func applyFields(cur Issue, p Patch, now time.Time) (Issue, []Change, error) {
	next, changes := cur, []Change(nil)
	if p.Title != nil {
		title, err := ValidateTitle(*p.Title)
		if err != nil {
			return Issue{}, nil, err
		}
		next.Title, changes = title, changed(changes, "title", cur.Title, title)
	}
	if p.Description != nil {
		if err := ValidateDescription(*p.Description); err != nil {
			return Issue{}, nil, err
		}
		if *p.Description != cur.Description {
			// The activity says the description changed, not what it said: it may be long.
			next.Description, changes = *p.Description, append(changes, Change{Field: "description"})
		}
	}
	if p.Status != nil {
		if err := ValidateSetStatus(*p.Status); err != nil {
			return Issue{}, nil, err
		}
		next.Status, changes = *p.Status, changed(changes, "status", string(cur.Status), string(*p.Status))
		next.StatusOrigin, next.ClosedAt = StatusOriginHand, closedAt(cur, *p.Status, now)
	}
	if p.Priority != nil {
		if err := ValidatePriority(*p.Priority); err != nil {
			return Issue{}, nil, err
		}
		next.Priority, changes = *p.Priority, changed(changes, "priority", cur.Priority.String(), p.Priority.String())
	}
	if p.Estimate != nil {
		if err := ValidateEstimate(*p.Estimate); err != nil {
			return Issue{}, nil, err
		}
		next.Estimate, changes = *p.Estimate, changed(changes, "estimate", cur.Estimate.String(), p.Estimate.String())
	}
	return next, changes, nil
}

// reassign is next assigned to whom id names, without the task of the agent it was assigned to, and its change; next
// as it is for nil.
func (s *Service) reassign(ctx context.Context, cur, next Issue, changes []Change, id *uuid.UUID) (Issue, []Change, error) {
	if id == nil || *id == idOf(cur.Assignee) {
		return next, changes, nil
	}
	assignee, err := s.assignee(ctx, cur.OrgID, *id)
	if err != nil {
		return Issue{}, nil, err
	}
	next.Assignee, next.Task = assignee, nil
	c := Change{Field: "assignee", FromID: idOf(cur.Assignee), ToID: *id}
	if cur.Assignee != nil {
		c.From = cur.Assignee.DisplayName
	}
	if assignee != nil {
		c.To = assignee.DisplayName
	}
	return next, append(changes, c), nil
}

// move is next in the repository id names, where v holds issues.write, and its change; next as it is for nil. An issue
// leaves a repository only for a v whose issues.write, which covers writable, reaches all of the repository's issues.
func (s *Service) move(ctx context.Context, v Viewer, cur, next Issue, changes []Change, id *uuid.UUID, writable reach) (Issue, []Change, error) {
	from := cur.Repository.ID
	if id == nil || *id == from {
		return next, changes, nil
	}
	if !writable.coversRepository(from) {
		return Issue{}, nil, fmt.Errorf("%w: moving %s takes %s on the repository it leaves", auth.ErrForbidden, cur.Identifier(), PermWrite)
	}
	repo, err := s.repository(ctx, v, cur.OrgID, *id, PermWrite)
	if err != nil {
		return Issue{}, nil, err
	}
	next.Repository = repo
	return next, append(changes, Change{Field: "repository", FromID: from, From: cur.Repository.Slug, ToID: *id, To: repo.Slug}), nil
}

// changed appends field's change from from to to, unless they are the same.
func changed(changes []Change, field, from, to string) []Change {
	if from == to {
		return changes
	}
	return append(changes, Change{Field: field, From: from, To: to})
}

// closedAt is when an issue that was cur, now in status, closed: now when status closes it and cur was open, when cur
// closed while it stays closed, and nil while it is open.
func closedAt(cur Issue, status Status, now time.Time) *time.Time {
	switch {
	case !status.Closed():
		return nil
	case cur.Status.Closed():
		return cur.ClosedAt
	}
	return &now
}

func idOf(p *Principal) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	return p.ID
}

// Delete deletes one of the organization's issues, with its activity; it takes issues.manage on its
// repository, or at the organization. A deletion that names a version the issue no longer is gets ErrChanged. Its
// relations go with it, each with its event on the other issue,
// and the issues that duplicate it move to Backlog. The issues of an epic stay, in no epic.
func (s *Service) Delete(ctx context.Context, v Viewer, orgID uuid.UUID, number int, version int64) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Delete")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, _, err := s.allowed(ctx, v, orgID, number, PermManage)
	if err != nil {
		return recordFailure(span, "deleting the issue", err)
	}
	if version < 0 {
		return &orgs.ValidationError{Field: "version", Code: "version.invalid", Message: "a version of the issue, from 1"}
	}
	if Stale(version, issue.Version) {
		return ErrChanged
	}
	return recordFailure(span, "deleting the issue", s.remove(ctx, v, issue))
}

// remove deletes issue for v in one transaction, as Delete says.
func (s *Service) remove(ctx context.Context, v Viewer, issue Issue) error {
	_, err := s.save(ctx, v, issue, Issue{}, func(ctx context.Context) (Issue, error) {
		return Issue{}, s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
			if err := s.unrelateAll(ctx, v, issue); err != nil {
				return err
			}
			return s.store.Delete(ctx, v.ID, issue, issue.Version)
		})
	})
	return err
}

// DeleteOfRepository deletes every issue and epic of one of the organization's repositories for v, each as Delete does.
// It runs in the transaction of ctx, in which v, whom the caller checked, deletes the repository (repos.Issues).
func (s *Service) DeleteOfRepository(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) error {
	ctx, span := tracer.Start(ctx, "issues.Service.DeleteOfRepository")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.String("cobranch.repository.id", repoID.String()))
	numbers, err := s.store.LockRepositoryIssues(ctx, orgID, repoID)
	if err != nil {
		return recordFailure(span, "deleting the repository's issues", err)
	}
	for _, number := range numbers {
		issue, err := s.store.Get(ctx, orgID, number) // as the deletions before it left it
		if err != nil {
			return recordFailure(span, "deleting the repository's issues", fmt.Errorf("finding issue %d: %w", number, err))
		}
		if err := s.remove(ctx, v, issue); err != nil {
			return recordFailure(span, "deleting the repository's issues", fmt.Errorf("deleting issue %d: %w", number, err))
		}
	}
	return nil
}

// Activity lists what happened to one of the organization's issues, oldest first; it takes issues.read. A change of
// its repository names only the repositories v reads, and a relation shows only when v reads the other issue. A change
// of its epic names only the epics v reads. An artifact is named while it is on the issue, and an outsider reads the
// events of the artifacts they may read alone.
func (s *Service) Activity(ctx context.Context, v Viewer, orgID uuid.UUID, number int) ([]Event, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Activity")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "reading the issue's activity", err)
	}
	events, err := s.store.Activity(ctx, issue.ID)
	if err != nil {
		return nil, recordFailure(span, "reading the issue's activity", err)
	}
	g, err := s.reads(ctx, v, orgID)
	if err != nil {
		return nil, recordFailure(span, "reading the issue's activity", err)
	}
	if events, err = s.withArtifacts(ctx, v, issue, events); err != nil {
		return nil, recordFailure(span, "reading the issue's activity", err)
	}
	return hideIssues(hideRelations(hideRepositories(events, g.repoIDs), issue.Key, g.readable), issue.Key, g.readable), nil
}

// hideRelations leaves out the events of relations to issues that r doesn't reach, and to deleted issues unless r
// reaches every issue. It names the other issues of the rest by key, the key of the events' issue.
func hideRelations(events []Event, key string, r reach) []Event {
	events = slices.DeleteFunc(events, func(e Event) bool {
		rel := e.Relation
		return rel != nil && !r.everyIssue && (rel.IssueDeleted || !r.coversIssue(rel.Issue.ID, rel.Issue.RepositoryID))
	})
	for i, e := range events {
		if e.Relation != nil {
			rel := *e.Relation
			rel.Issue.Key = key
			events[i].Relation = &rel
		}
	}
	return events
}

// hiddenCause is the cause of a move by the branches, as a viewer who reads only the repositories readable sees it.
// The slug and the branch's name are blank when the branch's repository isn't one of them. A cause that is an issue
// stays as it is.
func hiddenCause(c *EventCause, readable []uuid.UUID) *EventCause {
	if c == nil || c.Issue != nil || slices.Contains(readable, c.RepositoryID) {
		return c
	}
	return &EventCause{RepositoryID: c.RepositoryID, Event: c.Event}
}

// hideRepositories blanks the slugs of the repositories outside readable in events' changes, and the branches of
// theirs that links and moves name, and leaves out the starts of their tasks, which only their readers see.
func hideRepositories(events []Event, readable []uuid.UUID) []Event {
	events = slices.DeleteFunc(events, func(e Event) bool {
		return e.Task != nil && e.Task.RepoID != uuid.Nil && !slices.Contains(readable, e.Task.RepoID)
	})
	for i, e := range events {
		if b := e.Branch; b != nil && !slices.Contains(readable, b.RepositoryID) {
			events[i].Branch = &EventBranch{RepositoryID: b.RepositoryID, Origin: b.Origin, Verb: b.Verb, PreviousVerb: b.PreviousVerb}
		}
		events[i].Cause = hiddenCause(e.Cause, readable)
		for j, c := range e.Changes {
			if c.Field != "repository" {
				continue
			}
			if c.FromID != uuid.Nil && !slices.Contains(readable, c.FromID) {
				events[i].Changes[j].From = ""
			}
			if c.ToID != uuid.Nil && !slices.Contains(readable, c.ToID) {
				events[i].Changes[j].To = ""
			}
		}
	}
	return events
}
