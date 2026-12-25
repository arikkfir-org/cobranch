package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/issues"
)

// The relations between issues
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Relations"): a relation is
// one row of issue_relations, and each of its issues names it its own way.

// Relations lists the relations of the issue, oldest first, each named as the issue shows it (issues.Store).
func (s *IssueStore) Relations(ctx context.Context, issueID uuid.UUID) ([]issues.Relation, error) {
	rows, err := s.db.Of(Issues, issueID).IssueRelations(ctx, issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's relations: %w", err)
	}
	out := make([]issues.Relation, 0, len(rows))
	for _, r := range rows {
		kind := issues.RelationKind(r.Kind)
		if !r.Outgoing {
			kind = kind.Inverse()
		}
		rel := issues.Relation{Kind: kind, CreatedAt: r.CreatedAt, Issue: issues.RelatedIssue{ID: r.OtherID, Key: r.IssueKey,
			Number: int(r.OtherNumber), Title: r.OtherTitle, Status: issues.Status(r.OtherStatus), RepositoryID: orNil(r.OtherRepoID)}}
		if r.CreatedBy != nil && r.CreatorName != nil {
			rel.CreatedBy = &issues.Principal{ID: *r.CreatedBy, DisplayName: *r.CreatorName, Username: orEmpty(r.CreatorUsername)}
		}
		out = append(out, rel)
	}
	return out, nil
}

// Relate records the relation, and appends event issue.relation_added on each of its issues, in one transaction that
// acts for actor (issues.Store).
func (s *IssueStore) Relate(ctx context.Context, actor uuid.UUID, p issues.Pair) error {
	return s.db.In(p.OrgID).Transact(ctx, "relating the issues", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.InsertIssueRelation(ctx, queries.InsertIssueRelationParams{FromIssueID: p.From.ID, ToIssueID: p.To.ID, OrgID: p.OrgID,
			Kind: string(p.Kind), CreatedBy: &actor}); err != nil {
			return fmt.Errorf("inserting the relation: %w", err)
		}
		return relationEvents(ctx, q, actor, "issue.relation_added", p)
	})
}

// Unrelate removes the relation, and appends event issue.relation_removed on each of its issues, in one transaction
// that acts for actor. It reports whether the issues related as p says (issues.Store).
func (s *IssueStore) Unrelate(ctx context.Context, actor uuid.UUID, p issues.Pair) (bool, error) {
	var removed bool
	err := s.db.In(p.OrgID).Transact(ctx, "removing the relation", actor, func(ctx context.Context, q *queries.Queries) error {
		deletedCount, err := q.DeleteIssueRelation(ctx, p.From.ID, p.To.ID, string(p.Kind))
		if err != nil {
			return fmt.Errorf("deleting the relation: %w", err)
		}
		if removed = deletedCount > 0; !removed {
			return nil
		}
		return relationEvents(ctx, q, actor, "issue.relation_removed", p)
	})
	return removed, err
}

// relationEvents appends event kind about p on each of its issues. Each names the relation in its issue's words, and
// the other issue by ID and number.
func relationEvents(ctx context.Context, q *queries.Queries, actor uuid.UUID, kind string, p issues.Pair) error {
	if err := issueEvent(ctx, q, p.OrgID, actor, kind, p.From.ID,
		map[string]any{"relation": p.Kind, "otherIssueID": p.To.ID, "otherNumber": p.To.Number}); err != nil {
		return err
	}
	return issueEvent(ctx, q, p.OrgID, actor, kind, p.To.ID,
		map[string]any{"relation": p.Kind.Inverse(), "otherIssueID": p.From.ID, "otherNumber": p.From.Number})
}

// Lock locks the issues until the transaction of ctx ends (issues.Store).
func (s *IssueStore) Lock(ctx context.Context, issueIDs ...uuid.UUID) error {
	if err := s.db.OfAny(Issues, issueIDs).LockIssues(ctx, issueIDs); err != nil {
		return fmt.Errorf("locking the issues: %w", err)
	}
	return nil
}

// eventRelation is the relation an event issue.relation_added or issue.relation_removed records.
type eventRelation struct {
	Relation     issues.RelationKind `json:"relation"`
	OtherIssueID uuid.UUID           `json:"otherIssueID"`
	OtherNumber  int                 `json:"otherNumber"`
}

// namedIssues lists the IDs of the epics that the event's changes name, and of the issue behind an epic's move.
func namedIssues(e issues.Event) []uuid.UUID {
	var ids []uuid.UUID
	for _, c := range e.Changes {
		if c.Field != "epic" {
			continue
		}
		for _, id := range []uuid.UUID{c.FromID, c.ToID} {
			if id != uuid.Nil {
				ids = append(ids, id)
			}
		}
	}
	if e.Cause != nil && e.Cause.Issue != nil {
		ids = append(ids, e.Cause.Issue.ID)
	}
	return ids
}

// withNamedIssues sets the repository, as it is now, of each issue that the events name: a relation's other issue, or
// marks it deleted, and those that namedIssues lists.
func (s *IssueStore) withNamedIssues(ctx context.Context, issueID uuid.UUID, events []issues.Event) error {
	var ids []uuid.UUID
	for _, e := range events {
		ids = append(ids, namedIssues(e)...)
		if e.Relation != nil {
			ids = append(ids, e.Relation.Issue.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.db.Of(Issues, issueID).IssueRepositories(ctx, ids)
	if err != nil {
		return fmt.Errorf("finding the issues the events name: %w", err)
	}
	repos := make(map[uuid.UUID]uuid.UUID, len(rows))
	for _, r := range rows {
		repos[r.ID] = orNil(r.RepoID)
	}
	for i, e := range events {
		for _, id := range namedIssues(e) {
			if repoID, ok := repos[id]; ok {
				if events[i].IssueRepositoryIDs == nil {
					events[i].IssueRepositoryIDs = map[uuid.UUID]uuid.UUID{}
				}
				events[i].IssueRepositoryIDs[id] = repoID
			}
		}
		if e.Relation == nil {
			continue
		}
		repoID, ok := repos[e.Relation.Issue.ID]
		e.Relation.Issue.RepositoryID, e.Relation.IssueDeleted = repoID, !ok
	}
	return nil
}
