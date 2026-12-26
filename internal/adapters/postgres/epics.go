package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/issues"
)

// The epics that issues are in
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/epics.mdx, "The status follows the issues"). A
// write that may move an epic only notes it, with noteEpic. The outermost transaction moves the epics as it commits,
// after every other change, so it locks its issues before its epics, and its epics in one order.

// epicMove is what may have moved an epic in a transaction: what happened to one of its issues, and who did that.
type epicMove struct {
	actor uuid.UUID
	cause causeJSON
}

// issueCause is the cause of an epic's move: what happened to one of its issues.
func issueCause(issueID uuid.UUID, number int, event issues.CauseEvent) causeJSON {
	return causeJSON{IssueID: issueID, Number: number, Event: event}
}

// errEpicOutsideTransaction refuses a change of an epic's issue outside a transaction, which would never move the epic.
var errEpicOutsideTransaction = errors.New("a change of an epic's issue needs a transaction")

// noteEpic has the epic follow its issues when the outermost transaction of ctx commits, for actor, because of cause.
// Of several causes in one transaction the first counts. A nil epicID is no epic.
func noteEpic(ctx context.Context, epicID *uuid.UUID, actor uuid.UUID, cause causeJSON) error {
	if epicID == nil {
		return nil
	}
	r, ok := ctx.Value(txKey{}).(running)
	if !ok {
		return errEpicOutsideTransaction
	}
	if _, noted := r.epicMoves[*epicID]; !noted {
		r.epicMoves[*epicID] = epicMove{actor: actor, cause: cause}
	}
	return nil
}

// forgetEpic has the epic stay as it is when the outermost transaction of ctx commits, whatever noteEpic noted of it.
func forgetEpic(ctx context.Context, epicID *uuid.UUID) {
	if r, ok := ctx.Value(txKey{}).(running); ok && epicID != nil {
		delete(r.epicMoves, *epicID)
	}
}

// followIssues has each epic of moves follow its issues, in the order of the epics' IDs.
func followIssues(ctx context.Context, q *queries.Queries, moves map[uuid.UUID]epicMove) error {
	for _, id := range slices.SortedFunc(maps.Keys(moves), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }) {
		if err := followEpic(ctx, q, id, moves[id]); err != nil {
			return err
		}
	}
	return nil
}

// followEpic has the epic take the status its issues give it, as issues.EpicStatus says. When that moves the epic,
// event issue.changed names the issue behind the move. It locks the epic before it reads the issues, so of two
// transactions that each change one, the second sees both. An epic deleted meanwhile is skipped.
func followEpic(ctx context.Context, q *queries.Queries, epicID uuid.UUID, move epicMove) error {
	epic, err := q.LockEpic(ctx, epicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locking epic %s: %w", epicID, err)
	}
	rows, err := q.EpicStatuses(ctx, &epicID)
	if err != nil {
		return fmt.Errorf("reading the statuses of the issues of epic %s: %w", epicID, err)
	}
	issueStatuses := make([]issues.Status, 0, len(rows))
	for _, status := range rows {
		issueStatuses = append(issueStatuses, issues.Status(status))
	}
	from := issues.Status(epic.Status)
	to := issues.EpicStatus(from, issues.StatusOrigin(epic.StatusOrigin), issueStatuses)
	if to == from {
		return nil
	}
	return moveStatus(ctx, q, statusMove{orgID: epic.OrgID, issueID: epicID, actor: move.actor, from: from, to: to,
		origin: issues.StatusOriginIssues, cause: move.cause})
}

// EpicOrder locks the epic and lists the IDs of its issues in the order people gave them (issues.Store).
func (s *IssueStore) EpicOrder(ctx context.Context, epicID uuid.UUID) ([]uuid.UUID, error) {
	scope := s.db.Of(Issues, epicID)
	_, err := scope.LockEpic(ctx, epicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, issues.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("locking the epic: %w", err)
	}
	ids, err := scope.EpicOrder(ctx, epicID)
	if err != nil {
		return nil, fmt.Errorf("listing the epic's issues: %w", err)
	}
	return ids, nil
}

// SaveEpicOrder sets the order of the epic's issues, in a transaction that acts for actor (issues.Store).
func (s *IssueStore) SaveEpicOrder(ctx context.Context, actor, orgID, epicID uuid.UUID, issueIDs []uuid.UUID) error {
	return s.db.In(orgID).Transact(ctx, "ordering the epic's issues", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.SaveEpicOrder(ctx, epicID, orgID, issueIDs); err != nil {
			return fmt.Errorf("saving the epic's order: %w", err)
		}
		return nil
	})
}

// noteChangedEpics notes the epics that changes to the issue may move: the one it left and the one it joined, or the
// one it is in when its status changed.
func noteChangedEpics(ctx context.Context, actor uuid.UUID, issue issues.Issue, changes []issues.Change) error {
	var statusChanged bool
	for _, c := range changes {
		switch c.Field {
		case "status":
			statusChanged = true
		case "epic":
			return errors.Join(noteEpic(ctx, nullable(c.FromID), actor, issueCause(issue.ID, issue.Number, issues.IssueLeft)),
				noteEpic(ctx, nullable(c.ToID), actor, issueCause(issue.ID, issue.Number, issues.IssueJoined)))
		}
	}
	if !statusChanged {
		return nil
	}
	return noteEpic(ctx, epicID(issue), actor, issueCause(issue.ID, issue.Number, issues.IssueStatusChanged))
}

// emptyEpic locks the issues of an epic that is about to be deleted, in the order of their IDs, and records on each
// that it left the epic, for actor. The deletion takes them out of it.
func emptyEpic(ctx context.Context, q *queries.Queries, actor uuid.UUID, epic issues.Issue) error {
	ids, err := q.LockEpicIssues(ctx, &epic.ID)
	if err != nil {
		return fmt.Errorf("locking the issues of epic %s: %w", epic.ID, err)
	}
	for _, id := range ids {
		if err := issueEvent(ctx, q, epic.OrgID, actor, "issue.changed", id,
			map[string]any{"changes": []change{{Field: "epic", From: epic.Identifier(), FromID: epic.ID}}}); err != nil {
			return err
		}
	}
	return nil
}

// invalidEpic is err, or issues.ErrInvalidEpic when it says that an issue's epic isn't there, or is no epic: it was
// deleted since the issue's change was checked.
func invalidEpic(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation && pgErr.ConstraintName == "issues_epic_id_fkey" {
		return issues.ErrInvalidEpic
	}
	return err
}

// epicID is the ID of the epic the issue is in; nil for none.
func epicID(issue issues.Issue) *uuid.UUID {
	if issue.Epic == nil {
		return nil
	}
	return &issue.Epic.ID
}

// epicOf is the epic that an issue's row says it is in; nil for none.
func epicOf(r queries.IssueByNumberRow) *issues.RelatedIssue {
	if r.Issue.EpicID == nil || r.EpicNumber == nil {
		return nil
	}
	return &issues.RelatedIssue{ID: *r.Issue.EpicID, Key: r.IssueKey, Number: int(*r.EpicNumber), Title: orEmpty(r.EpicTitle),
		Status: issues.Status(orEmpty(r.EpicStatus)), RepositoryID: orNil(r.EpicRepoID)}
}

// talliesOf are an epic's tallies, from the JSON that IssueByNumber reads; nil for an issue.
func talliesOf(raw []byte) []issues.Tally {
	var rows []struct {
		Repo           *uuid.UUID `json:"repo"`
		IssueCount     int        `json:"issues"`
		DeliveredCount int        `json:"delivered"`
	}
	// The query builds this JSON itself: it never fails to read, and an epic shows no progress if it somehow did.
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil
	}
	var tallies []issues.Tally
	for _, t := range rows {
		tallies = append(tallies, issues.Tally{RepositoryID: orNil(t.Repo),
			Progress: issues.Progress{IssueCount: t.IssueCount, DeliveredCount: t.DeliveredCount}})
	}
	return tallies
}
