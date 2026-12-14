package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/reviewers"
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
	// ChangedPaths are the paths its change against its base touches at its head, nil when they aren't known.
	ChangedPaths []string
}

// checkJSON is how a branch's row keeps a check behind its status.
type checkJSON struct {
	Kind     code.CheckKind        `json:"kind"`
	Name     string                `json:"name,omitempty"`
	AgentID  uuid.UUID             `json:"agentID,omitzero"`
	Status   code.AnnotationStatus `json:"status,omitempty"`
	Count    int                   `json:"count,omitempty"`
	Required int                   `json:"required,omitempty"`
	Reviewer code.ReviewerState    `json:"reviewer,omitempty"`
	Reason   string                `json:"reason,omitempty"`
	Met      bool                  `json:"met"`
}

// recordFacts stores what the push's objects say of the repository's branches once it applies, in the push's
// transaction: the paths each branch it moves changes; when it moves the default branch, the merge requirements of its
// /cobranch.yaml replace the repository's, and every branch with a base waits for the push; otherwise those it moved,
// and those whose facts changed, do.
func recordFacts(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	if err := recordChanges(ctx, q, push); err != nil {
		return err
	}
	movesDefault := push.MovesDefault()
	if movesDefault {
		if err := replaceRequirements(ctx, q, orgID, push); err != nil {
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
			Annotations: nonNil(r.Annotations), LinearHistory: r.LinearHistory, Reviewers: []string{}}
		if r.Reviews != nil {
			row.Approvals, row.Reviewers = int32Of(&r.Reviews.Approvals), nonNil(r.Reviews.Reviewers)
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

// recordChanges stores the paths that each branch the push moves changes against the default branch.
func recordChanges(ctx context.Context, q *queries.Queries, push git.Push) error {
	if len(push.Changes) == 0 {
		return nil
	}
	rows := make([]queries.SetChangedPathsParams, 0, len(push.Changes))
	for _, c := range push.Changes {
		rows = append(rows, queries.SetChangedPathsParams{Paths: c.Paths, RepoID: push.RepoID, Name: c.Branch})
	}
	var firstErr error
	q.SetChangedPaths(ctx, rows).Exec(func(i int, err error) {
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("storing the paths branch %s changes: %w", rows[i].Name, err)
		}
	})
	return firstErr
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
// transaction of a change to its annotations or its review tasks, unless they wait for the push worker, which then
// works it out.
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
	b := statusBranch{ID: r.ID, Name: r.Name, Head: r.Head, WaitsFor: r.PendingPushID, MergedHead: r.MergedHead, ChangedPaths: r.ChangedPaths}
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
// on its head and the review tasks of the agents reviewing it, and stores it with the checks behind it, ending its wait
// for the push worker; it queues the merges of those that stand Ready with auto-merge on, and drops those of the
// others.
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
	reviewing, err := reviewingOf(ctx, q, repoID, branches, requirements)
	if err != nil {
		return err
	}
	reviews, authors, err := reviewsFor(ctx, q, repoID, heads, requirements, reviewing)
	if err != nil {
		return err
	}
	var readyIDs, otherIDs []uuid.UUID
	var readyHeads []string
	for _, b := range branches {
		merged := b.MergedHead != nil && *b.MergedHead == b.Head
		status, err := setStatus(ctx, q, b.ID, code.Standing{Requirements: requirements[b.Base], Facts: b.Facts, Annotations: annotations[b.Head],
			Reviews: reviews[b.Head], Authors: authors[b.Head], Required: reviewing[b.ID].required, Tasks: reviewing[b.ID].tasks, Merged: merged})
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
		req.Reviews = &git.ReviewRequirements{Approvals: int(*row.Approvals), Reviewers: row.Reviewers}
	}
	return req, nil
}

// reviewsFor lists the reviews on the repository's commits that heads name, and who is behind them, by commit, when
// any of requirements requires reviews or any branch of reviewing requires an agent's approval; nothing otherwise.
func reviewsFor(ctx context.Context, q *queries.Queries, repoID uuid.UUID, heads []string, requirements map[string]git.Requirements,
	reviewing map[uuid.UUID]branchReviewing) (map[string][]code.Review, map[string][]uuid.UUID, error) {
	needed := false
	for _, req := range requirements {
		needed = needed || req.Reviews != nil
	}
	for _, r := range reviewing {
		needed = needed || len(r.required) > 0
	}
	if !needed {
		return nil, nil, nil
	}
	reviews, err := reviewsAt(ctx, q, repoID, heads)
	if err != nil {
		return nil, nil, err
	}
	authors, err := authorsAt(ctx, q, repoID, heads)
	return reviews, authors, err
}

// restatusOrg works out again the status of the organization's live branches that have a base, but those that wait
// for the push worker, once its reviewers change.
func restatusOrg(ctx context.Context, q *queries.Queries, orgID uuid.UUID) error {
	rows, err := q.OrgBranches(ctx, orgID)
	if err != nil {
		return fmt.Errorf("finding the organization's branches: %w", err)
	}
	byRepo := map[uuid.UUID][]statusBranch{}
	var repoIDs []uuid.UUID
	for _, r := range rows {
		if _, ok := byRepo[r.RepoID]; !ok {
			repoIDs = append(repoIDs, r.RepoID)
		}
		byRepo[r.RepoID] = append(byRepo[r.RepoID], branchOf(queries.BranchesWaitingForRow(r)))
	}
	for _, repoID := range repoIDs {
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
		out[r.Annotation.Sha] = append(out[r.Annotation.Sha], annotationOf(r.Annotation, r.PrincipalDisplayName, r.PrincipalUsername))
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

// branchReviewing is where the agents reviewing a branch's head stand: those whose approval of it is required, and each
// agent's latest review task of it, by the agents' names.
type branchReviewing struct {
	required []code.RequiredReviewer
	tasks    []code.ReviewTask
}

// reviewingOf works out, for each of the branches by ID, the agents whose approval of its head is required (those its
// base's requirements name, then the agents of the organization's required reviewers that take the head) and each
// agent's latest review task of the head.
func reviewingOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branches []statusBranch,
	requirements map[string]git.Requirements) (map[uuid.UUID]branchReviewing, error) {
	list, err := reviewersOf(ctx, q, repoID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, req := range requirements {
		if req.Reviews != nil {
			names = append(names, req.Reviews.Reviewers...)
		}
	}
	named, err := agentsNamed(ctx, q, repoID, reviewers.Names(names...))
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
	tasks := reviewTasksOf(rows)
	out := make(map[uuid.UUID]branchReviewing, len(branches))
	for _, b := range branches {
		taking := reviewers.Taking(list.list, b.Name, b.ChangedPaths)
		out[b.ID] = branchReviewing{required: requiredReviewers(requirements[b.Base], named, taking, tasks[b.ID]), tasks: tasks[b.ID]}
	}
	return out, nil
}

// requiredReviewers lists the agents whose approval of a head is required: those req names, as named finds them by
// lower-case name, then the agents of the organization's required reviewers among taking, those reviewing the head;
// each once, with whether it reviews the head and its latest review task of it, among tasks.
func requiredReviewers(req git.Requirements, named map[string]agents.Principal, taking []reviewers.Reviewing, tasks []code.ReviewTask) []code.RequiredReviewer {
	var out []code.RequiredReviewer
	add := func(name string, agentID uuid.UUID) {
		if agentID != uuid.Nil && slices.ContainsFunc(out, func(r code.RequiredReviewer) bool { return r.AgentID == agentID }) {
			return
		}
		r := code.RequiredReviewer{Name: name, AgentID: agentID}
		if agentID != uuid.Nil {
			r.Reviews = slices.ContainsFunc(taking, func(g reviewers.Reviewing) bool { return g.Agent.ID == agentID })
			if at := slices.IndexFunc(tasks, func(t code.ReviewTask) bool { return t.Agent.ID == agentID }); at >= 0 {
				r.Task = &tasks[at]
			}
		}
		out = append(out, r)
	}
	if req.Reviews != nil {
		for _, name := range req.Reviews.Reviewers {
			add(name, named[strings.ToLower(name)].ID)
		}
	}
	for _, g := range taking {
		if g.Required {
			add(g.Agent.DisplayName, g.Agent.ID)
		}
	}
	return out
}

// reviewTasksOf is the latest review task of each agent of each branch, by branch ID and then by the agents' names.
func reviewTasksOf(rows []queries.ReviewTasksAtRow) map[uuid.UUID][]code.ReviewTask {
	out := map[uuid.UUID][]code.ReviewTask{}
	for _, r := range rows {
		if r.BranchID != nil {
			out[*r.BranchID] = append(out[*r.BranchID], code.ReviewTask{Agent: code.Principal{ID: r.AgentID, DisplayName: r.AgentName,
				Username: orEmpty(r.AgentUsername)},
				TaskNumber: r.Number, State: code.ReviewTaskState(r.State), Reason: r.Reason})
		}
	}
	for _, tasks := range out {
		code.SortReviewTasks(tasks)
	}
	return out
}
