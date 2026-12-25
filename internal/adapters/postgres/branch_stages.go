package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// stageChange is a branch whose stage may have changed, what happened to it, and who did that.
type stageChange struct {
	branchID uuid.UUID
	event    issues.CauseEvent
	actor    uuid.UUID
}

// causeJSON is how an issue.changed that the branches made names the branch behind it, or how one that an epic's
// issues made names the issue, and what happened to it.
type causeJSON struct {
	Branch  string            `json:"branch,omitempty"`
	RepoID  uuid.UUID         `json:"repoId,omitzero"`
	Repo    string            `json:"repo,omitempty"`
	IssueID uuid.UUID         `json:"issueID,omitzero"`
	Number  int               `json:"number,omitempty"`
	Event   issues.CauseEvent `json:"event"`
}

// statusMove is a move of an issue by its branches, or of an epic by its issues: who changed what moved it, from which
// status to which, whether branches or issues did, and the cause.
type statusMove struct {
	orgID, issueID, actor uuid.UUID
	from, to              issues.Status
	origin                issues.StatusOrigin
	cause                 causeJSON
}

// moveStatus makes the move m, and appends event issue.changed, which names its cause.
func moveStatus(ctx context.Context, q *queries.Queries, m statusMove) error {
	if err := q.FollowStatus(ctx, string(m.to), string(m.origin), m.issueID); err != nil {
		return fmt.Errorf("moving issue %s to %s: %w", m.issueID, m.to, err)
	}
	return issueEvent(ctx, q, m.orgID, m.actor, "issue.changed", m.issueID, map[string]any{
		"changes": []change{{Field: "status", From: string(m.from), To: string(m.to)}}, "statusOrigin": m.origin, "cause": m.cause,
	})
}

// restage works out again the stage of each branch in changes, and records each stage that changed. It locks the
// branches in the order of their IDs. Then each issue linked to a branch whose stage changed follows its branches. An
// issue follows once, for whoever changed the first of its branches. A branch deleted for good is skipped.
func restage(ctx context.Context, q *queries.Queries, changes []stageChange) error {
	slices.SortFunc(changes, func(a, b stageChange) int { return slices.Compare(a.branchID[:], b.branchID[:]) })
	type moved struct {
		change stageChange
		cause  causeJSON
	}
	var changed []moved
	for _, c := range changes {
		b, err := q.LockBranchStage(ctx, c.branchID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("locking branch %s: %w", c.branchID, err)
		}
		stage := issues.StageOf(issues.BranchFacts{Archived: b.ArchivedAt != nil, Head: b.Head, MergedHead: orEmpty(b.MergedHead),
			Reviewed: b.ReviewedAt != nil, Delivered: b.DeliveredAt != nil})
		if stage == issues.Stage(b.Stage) {
			continue
		}
		if err := q.SetBranchStage(ctx, string(stage), b.ID); err != nil {
			return fmt.Errorf("recording the stage of branch %s: %w", b.Name, err)
		}
		changed = append(changed, moved{change: c, cause: causeJSON{Branch: b.Name, RepoID: b.RepoID, Repo: b.RepoSlug, Event: c.event}})
	}
	behind := map[uuid.UUID]moved{}
	for _, m := range changed {
		ids, err := q.LinkedIssueIDs(ctx, m.change.branchID)
		if err != nil {
			return fmt.Errorf("listing the issues of branch %s: %w", m.cause.Branch, err)
		}
		for _, id := range ids {
			if _, ok := behind[id]; !ok {
				behind[id] = m
			}
		}
	}
	// The issues follow in the order of their IDs, so two transactions lock them in the same order.
	for _, id := range slices.SortedFunc(maps.Keys(behind), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }) {
		if err := followBranches(ctx, q, behind[id].change.actor, id, behind[id].cause); err != nil {
			return err
		}
	}
	return nil
}

// followBranches has the issue follow the branches linked to it, as issues.Follow says, for actor. When that moves
// the issue, the branches set its status, and event issue.changed names the branch behind the move and what happened
// to it. The epic it is in then follows it. An issue deleted meanwhile is skipped.
func followBranches(ctx context.Context, q *queries.Queries, actor, issueID uuid.UUID, cause causeJSON) error {
	issue, err := q.LockIssueStatus(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locking issue %s: %w", issueID, err)
	}
	rows, err := q.FollowedBranches(ctx, issueID)
	if err != nil {
		return fmt.Errorf("reading the branches of issue %s: %w", issueID, err)
	}
	branches := make([]issues.FollowedBranch, 0, len(rows))
	for _, r := range rows {
		branches = append(branches, issues.FollowedBranch{Verb: issues.Verb(r.Verb), Stage: issues.Stage(r.Stage)})
	}
	from := issues.Status(issue.Status)
	to := issues.Follow(from, issues.StatusOrigin(issue.StatusOrigin), branches)
	if to == from {
		return nil
	}
	if err := moveStatus(ctx, q, statusMove{orgID: issue.OrgID, issueID: issueID, actor: actor, from: from, to: to,
		origin: issues.StatusOriginBranches, cause: cause}); err != nil {
		return err
	}
	return noteEpic(ctx, issue.EpicID, actor, issueCause(issueID, int(issue.Number), issues.IssueStatusChanged))
}

// followLink has the issue follow its branches after event changed b's link to it, for actor.
func followLink(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, issueID uuid.UUID,
	event issues.CauseEvent) error {
	return followBranches(ctx, q, actor, issueID, causeJSON{Branch: b.Name, RepoID: b.RepoID, Repo: b.RepoSlug, Event: event})
}

// restagePushed works out again the stage of each branch that the claimed push merged, archived, restored or moved.
// It runs in the push worker's transaction, after recordMerges. The pusher made those changes, or Cobranch when the
// pusher is gone. A merge into a repository where no environment follows main is delivered at once. Cobranch delivers
// any other merge that the environments now hold.
func restagePushed(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	rows, err := q.StagedBranches(ctx, push.ID, push.RepoID)
	if err != nil {
		return fmt.Errorf("finding the branches the push changed: %w", err)
	}
	delivered, err := q.DeliverMerges(ctx, push.RepoID)
	if err != nil {
		return fmt.Errorf("delivering the repository's merges: %w", err)
	}
	actor := auth.CobranchID
	if push.PusherID != nil {
		actor = *push.PusherID
	}
	changes := make([]stageChange, 0, len(rows)+len(delivered))
	for _, r := range rows {
		changes = append(changes, stageChange{branchID: r.ID, event: issues.CauseEvent(r.Event), actor: actor})
	}
	for _, id := range delivered {
		if !slices.ContainsFunc(changes, func(c stageChange) bool { return c.branchID == id }) {
			changes = append(changes, stageChange{branchID: id, event: issues.BranchDelivered, actor: auth.CobranchID})
		}
	}
	return restage(ctx, q, changes)
}

// deliverMerges records the merges of the repository's branches that every environment of main now holds, and moves
// their issues, for Cobranch. It answers how many merges it recorded. A delivery that succeeded calls it, and so do an
// environment that turned Healthy and the hourly maintenance run.
func deliverMerges(ctx context.Context, q *queries.Queries, repoID uuid.UUID) (int, error) {
	ids, err := q.DeliverMerges(ctx, repoID)
	if err != nil {
		return 0, fmt.Errorf("delivering the merges of repository %s: %w", repoID, err)
	}
	changes := make([]stageChange, 0, len(ids))
	for _, id := range ids {
		changes = append(changes, stageChange{branchID: id, event: issues.BranchDelivered, actor: auth.CobranchID})
	}
	return len(ids), restage(ctx, q, changes)
}

// DeliverMerges records the merges that every environment of main holds, where no delivery recorded them, and moves
// their issues, for Cobranch (issues.Store). It looks in every organization, and runs one transaction for each
// repository with merges that wait. A repository that fails doesn't stop the others, but the call fails.
func (s *IssueStore) DeliverMerges(ctx context.Context) (int, error) {
	repoIDs, err := s.db.Everywhere(maintenance).UndeliveredRepositories(ctx)
	if err != nil {
		return 0, fmt.Errorf("finding the repositories whose merges wait: %w", err)
	}
	deliveredCount, errs := 0, []error(nil)
	for _, repoID := range repoIDs {
		n, err := deliverMergesAlone(ctx, s.db, repoID)
		deliveredCount += n
		errs = append(errs, err)
	}
	return deliveredCount, errors.Join(errs...)
}

// deliverMergesAlone runs deliverMerges in a transaction of its own, and answers how many merges it recorded, none
// when it fails. It takes the repository's delivery queue first. A push takes it too before it locks a branch, so the
// two never wait on each other's branches.
func deliverMergesAlone(ctx context.Context, db *DB, repoID uuid.UUID) (int, error) {
	var deliveredCount int
	err := db.Of(Repositories, repoID).Transact(ctx, "delivering the repository's merges", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockDeliveryQueue(ctx, repoID); err != nil {
			return fmt.Errorf("locking the repository's deliveries: %w", err)
		}
		var err error
		deliveredCount, err = deliverMerges(ctx, q, repoID)
		return err
	})
	if err != nil {
		return 0, err
	}
	return deliveredCount, nil
}

// markReviewed records that reviewer's review of the repository's commit reached the branches at it, and moves their
// issues, for the reviewer.
func markReviewed(ctx context.Context, q *queries.Queries, reviewer, repoID uuid.UUID, sha string) error {
	ids, err := q.MarkReviewed(ctx, repoID, sha, reviewer)
	if err != nil {
		return fmt.Errorf("marking the branches at commit %s reviewed: %w", sha, err)
	}
	changes := make([]stageChange, 0, len(ids))
	for _, id := range ids {
		changes = append(changes, stageChange{branchID: id, event: issues.BranchReviewed, actor: reviewer})
	}
	return restage(ctx, q, changes)
}
