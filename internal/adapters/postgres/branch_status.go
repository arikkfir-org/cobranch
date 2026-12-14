package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// statusBranch is a branch whose status a transaction works out, locked until it ends, with the head of the last merge
// recorded of it, if any.
type statusBranch struct {
	ID         uuid.UUID
	Name       string
	Head       string
	Base       string
	Facts      git.Facts
	WaitsFor   *uuid.UUID
	MergedHead *string
}

// checkJSON is how a branch's row keeps a check behind its status.
type checkJSON struct {
	Kind     code.CheckKind        `json:"kind"`
	Name     string                `json:"name,omitempty"`
	Status   code.AnnotationStatus `json:"status,omitempty"`
	Count    int                   `json:"count,omitempty"`
	Required int                   `json:"required,omitempty"`
	AI       code.AIState          `json:"ai,omitempty"`
	Reason   string                `json:"reason,omitempty"`
	Met      bool                  `json:"met"`
}

// recordFacts stores what the push's objects say of the repository's branches once it applies, in the push's
// transaction: when it moves the default branch, the merge requirements of its /cobranch.yaml and the AI review
// settings of its /cobranch-review.yaml replace the repository's, and every branch with a base waits for the push;
// otherwise those it moved, and those whose facts changed, do.
func recordFacts(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	movesDefault := push.MovesDefault()
	if movesDefault {
		if err := replaceRequirements(ctx, q, orgID, push); err != nil {
			return err
		}
		if err := setReviewSettings(ctx, q, orgID, push); err != nil {
			return err
		}
	}
	if len(push.Facts) == 0 {
		return nil
	}
	moved := map[string]bool{}
	for _, u := range push.Updates {
		if name, ok := git.Branch(u.Name); ok {
			moved[name] = true
		}
	}
	rows := make([]queries.SetBranchFactsParams, 0, len(push.Facts))
	for _, f := range push.Facts {
		rows = append(rows, queries.SetBranchFactsParams{Base: git.DefaultBranch, Ahead: int32(f.Ahead), Behind: int32(f.Behind),
			Merges: int32Of(f.Merges), PushID: push.ID, RepoID: push.RepoID, Name: f.Branch, Force: movesDefault || moved[f.Branch]})
	}
	var firstErr error
	q.SetBranchFacts(ctx, rows).Exec(func(i int, err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("storing the facts of branch %s: %w", rows[i].Name, err)
		}
	})
	return firstErr
}

// replaceRequirements replaces the repository's merge requirements with the push's.
func replaceRequirements(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	if err := q.DeleteMergeRequirements(ctx, push.RepoID); err != nil {
		return fmt.Errorf("dropping the merge requirements: %w", err)
	}
	if len(push.Requirements) == 0 {
		return nil
	}
	rows := make([]queries.InsertMergeRequirementsParams, 0, len(push.Requirements))
	for _, r := range push.Requirements {
		row := queries.InsertMergeRequirementsParams{RepoID: push.RepoID, Branch: r.Branch, OrgID: orgID,
			Annotations: nonNil(r.Annotations), LinearHistory: r.LinearHistory}
		if r.Reviews != nil {
			row.Approvals, row.RequiresAiReview = int32Of(&r.Reviews.Approvals), r.Reviews.AI
		}
		rows = append(rows, row)
	}
	var firstErr error
	q.InsertMergeRequirements(ctx, rows).Exec(func(i int, err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("storing the merge requirements of branch %s: %w", rows[i].Branch, err)
		}
	})
	return firstErr
}

// setReviewSettings replaces the repository's AI review settings with the push's, which it carries when it moves the
// default branch.
func setReviewSettings(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	r := push.ReviewSettings
	if r == nil {
		return nil
	}
	if err := q.SetReviewSettings(ctx, queries.SetReviewSettingsParams{RepoID: push.RepoID, OrgID: orgID, Enabled: r.Enabled,
		Branches: nonNil(r.Branches), IgnoredPaths: nonNil(r.Ignore), Instructions: r.Instructions, InstructionPaths: nonNil(r.Include),
		MaxDiffLines: int32(r.MaxDiffLines)}); err != nil { //nolint:gosec // code.ParseReviewSettings holds it to code.MaxDiffLines
		return fmt.Errorf("storing the AI review settings: %w", err)
	}
	return nil
}

// restatusWaiting works out the status of every live branch that waits for the push, in the push worker's
// transaction.
func restatusWaiting(ctx context.Context, q *queries.Queries, repoID, pushID uuid.UUID) error {
	rows, err := q.BranchesWaitingFor(ctx, &pushID)
	if err != nil {
		return fmt.Errorf("finding the branches that wait for the push: %w", err)
	}
	branches := make([]statusBranch, 0, len(rows))
	for _, r := range rows {
		branches = append(branches, branchOf(r))
	}
	return restatus(ctx, q, repoID, branches)
}

// restatusAt works out again the status of the repository's live branches whose head is the commit, in the
// transaction of a change to its annotations, unless they wait for the push worker, which then works it out.
func restatusAt(ctx context.Context, q *queries.Queries, repoID uuid.UUID, sha string) error {
	rows, err := q.BranchesAt(ctx, repoID, sha)
	if err != nil {
		return fmt.Errorf("finding the branches at commit %s: %w", sha, err)
	}
	branches := make([]statusBranch, 0, len(rows))
	for _, r := range rows {
		if r.PendingPushID == nil {
			branches = append(branches, branchOf(queries.BranchesWaitingForRow(r)))
		}
	}
	return restatus(ctx, q, repoID, branches)
}

// branchOf is a branch's row as restatus takes it.
func branchOf(r queries.BranchesWaitingForRow) statusBranch {
	b := statusBranch{ID: r.ID, Name: r.Name, Head: r.Head, WaitsFor: r.PendingPushID, MergedHead: r.MergedHead}
	if r.Base != nil {
		b.Base = *r.Base
	}
	if r.Ahead != nil {
		b.Facts.Ahead = int(*r.Ahead)
	}
	if r.Behind != nil {
		b.Facts.Behind = int(*r.Behind)
	}
	if r.Merges != nil {
		n := int(*r.Merges)
		b.Facts.Merges = &n
	}
	return b
}

// restatus works out each branch's status from its facts, its base's merge requirements, the annotations and reviews
// on its head and the AI reviewer's review task of it, and stores it with the checks behind it, ending its wait for
// the push worker; it queues the merges of those that stand Ready with auto-merge on, and drops those of the others.
func restatus(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branches []statusBranch) error {
	if len(branches) == 0 {
		return nil
	}
	heads := make([]string, 0, len(branches))
	requirements := map[string]git.Requirements{}
	for _, b := range branches {
		if !slices.Contains(heads, b.Head) {
			heads = append(heads, b.Head)
		}
		if _, ok := requirements[b.Base]; !ok {
			req, err := requirementsOf(ctx, q, repoID, b.Base)
			if err != nil {
				return err
			}
			requirements[b.Base] = req
		}
	}
	annotations, err := annotationsAt(ctx, q, repoID, heads)
	if err != nil {
		return err
	}
	reviews, authors, err := reviewsFor(ctx, q, repoID, heads, requirements)
	if err != nil {
		return err
	}
	reviewers, err := reviewersFor(ctx, q, repoID, branches, requirements)
	if err != nil {
		return err
	}
	var readyIDs, otherIDs []uuid.UUID
	var readyHeads []string
	for _, b := range branches {
		merged := b.MergedHead != nil && *b.MergedHead == b.Head
		status, err := setStatus(ctx, q, b.ID, code.Standing{Requirements: requirements[b.Base], Facts: b.Facts, Annotations: annotations[b.Head],
			Reviews: reviews[b.Head], Authors: authors[b.Head], Reviewer: reviewers[b.ID], Merged: merged})
		if err != nil {
			return err
		}
		if status == code.StatusReady {
			readyIDs, readyHeads = append(readyIDs, b.ID), append(readyHeads, b.Head)
		} else {
			otherIDs = append(otherIDs, b.ID)
		}
	}
	return queueAutoMerges(ctx, q, readyIDs, readyHeads, otherIDs)
}

// setStatus works out the status of the branch of branchID from where it stands, and stores it with the checks behind
// it.
func setStatus(ctx context.Context, q *queries.Queries, branchID uuid.UUID, standing code.Standing) (code.BranchStatus, error) {
	status, checks := code.Evaluate(standing)
	encoded, err := json.Marshal(checksJSON(checks))
	if err != nil {
		return "", fmt.Errorf("encoding the checks: %w", err)
	}
	if err := q.SetBranchStatus(ctx, string(status), encoded, branchID); err != nil {
		return "", fmt.Errorf("storing the status of branch %s: %w", branchID, err)
	}
	return status, nil
}

// requirementsOf is what a merge into the repository's branch needs: nothing when /cobranch.yaml names no such branch.
func requirementsOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string) (git.Requirements, error) {
	row, err := q.MergeRequirementsOf(ctx, repoID, branch)
	if errors.Is(err, pgx.ErrNoRows) {
		return git.Requirements{Branch: branch}, nil
	}
	if err != nil {
		return git.Requirements{}, fmt.Errorf("reading the merge requirements of branch %s: %w", branch, err)
	}
	req := git.Requirements{Branch: branch, Annotations: row.Annotations, LinearHistory: row.LinearHistory}
	if row.Approvals != nil {
		req.Reviews = &git.ReviewRequirements{Approvals: int(*row.Approvals), AI: row.RequiresAiReview}
	}
	return req, nil
}

// reviewsFor lists the reviews on the repository's commits that heads name, and who is behind them, by commit, when
// any of requirements requires reviews; nothing otherwise.
func reviewsFor(ctx context.Context, q *queries.Queries, repoID uuid.UUID, heads []string,
	requirements map[string]git.Requirements) (map[string][]code.Review, map[string][]uuid.UUID, error) {
	for _, req := range requirements {
		if req.Reviews == nil {
			continue
		}
		reviews, err := reviewsAt(ctx, q, repoID, heads)
		if err != nil {
			return nil, nil, err
		}
		authors, err := authorsAt(ctx, q, repoID, heads)
		return reviews, authors, err
	}
	return nil, nil, nil
}

// reviewersFor works out where the AI reviewer stands on each of the branches, by ID, when any of requirements requires
// its approval or approvals, which its approval counts toward: whether it reviews the branch's pushes, and its latest
// review task of the branch's head. Nothing otherwise.
func reviewersFor(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branches []statusBranch,
	requirements map[string]git.Requirements) (map[uuid.UUID]code.AIReviewer, error) {
	required := false
	for _, req := range requirements {
		required = required || (req.Reviews != nil && (req.Reviews.AI || req.Reviews.Approvals > 0))
	}
	if !required {
		return nil, nil
	}
	reviewer, err := reviewerOf(ctx, q, repoID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(branches))
	for _, b := range branches {
		ids = append(ids, b.ID)
	}
	rows, err := q.ReviewTasksAt(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading the review tasks of the branches' heads: %w", err)
	}
	tasks := make(map[uuid.UUID]*code.AIReview, len(rows))
	for _, r := range rows {
		if r.BranchID != nil {
			tasks[*r.BranchID] = &code.AIReview{TaskNumber: r.Number, State: code.ReviewTaskState(r.State), Reason: r.Reason}
		}
	}
	out := make(map[uuid.UUID]code.AIReviewer, len(branches))
	for _, b := range branches {
		out[b.ID] = code.AIReviewer{ID: reviewer.row.PrincipalID, OffErr: reviewer.reviews(b.Name), Task: tasks[b.ID]}
	}
	return out, nil
}

// restatusRequiringAI works out again the status of the organization's live branches whose base requires the AI
// reviewer's approval, but those that wait for the push worker, once the reviewer's model changes.
func restatusRequiringAI(ctx context.Context, q *queries.Queries, orgID uuid.UUID) error {
	rows, err := q.BranchesRequiringAI(ctx, orgID)
	if err != nil {
		return fmt.Errorf("finding the branches that require the AI reviewer's approval: %w", err)
	}
	byRepo := map[uuid.UUID][]statusBranch{}
	var repos []uuid.UUID
	for _, r := range rows {
		if _, ok := byRepo[r.RepoID]; !ok {
			repos = append(repos, r.RepoID)
		}
		byRepo[r.RepoID] = append(byRepo[r.RepoID], branchOf(queries.BranchesWaitingForRow(r)))
	}
	for _, repoID := range repos {
		if err := restatus(ctx, q, repoID, byRepo[repoID]); err != nil {
			return err
		}
	}
	return nil
}

// annotationsAt lists the annotations on the repository's commits that shas name, by commit.
func annotationsAt(ctx context.Context, q *queries.Queries, repoID uuid.UUID, shas []string) (map[string][]code.Annotation, error) {
	rows, err := q.AnnotationsOf(ctx, repoID, shas)
	if err != nil {
		return nil, fmt.Errorf("reading the annotations: %w", err)
	}
	out := map[string][]code.Annotation{}
	for _, r := range rows {
		out[r.Annotation.Sha] = append(out[r.Annotation.Sha], annotationOf(r.Annotation, r.PrincipalDisplayName))
	}
	return out, nil
}

func checksJSON(checks []code.Check) []checkJSON {
	out := make([]checkJSON, 0, len(checks))
	for _, c := range checks {
		out = append(out, checkJSON(c))
	}
	return out
}

// checksOf reads the checks a branch's row keeps; none while its status was never worked out.
func checksOf(encoded []byte) ([]code.Check, error) {
	if len(encoded) == 0 {
		return nil, nil
	}
	var rows []checkJSON
	if err := json.Unmarshal(encoded, &rows); err != nil {
		return nil, fmt.Errorf("reading a branch's checks: %w", err)
	}
	out := make([]code.Check, 0, len(rows))
	for _, c := range rows {
		out = append(out, code.Check(c))
	}
	return out, nil
}

// int32Of is n as a nullable column takes it.
func int32Of(n *int) *int32 {
	if n == nil {
		return nil
	}
	v := int32(*n)
	return &v
}
