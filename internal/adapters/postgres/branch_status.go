package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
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

// checkJSON is how a branch's row keeps a check behind its status. A reviewer's check kept before a person could be
// one names its agent by AgentID alone, which reads as an agent's PrincipalID.
type checkJSON struct {
	Kind         code.CheckKind        `json:"kind"`
	Name         string                `json:"name,omitempty"`
	PrincipalID  uuid.UUID             `json:"principalID,omitzero"`
	ReviewerKind auth.Kind             `json:"reviewerKind,omitempty"`
	AgentID      uuid.UUID             `json:"agentID,omitzero"`
	Status       code.AnnotationStatus `json:"status,omitempty"`
	Count        int                   `json:"count,omitempty"`
	Required     int                   `json:"required,omitempty"`
	Reviewer     code.ReviewerState    `json:"reviewer,omitempty"`
	Reason       string                `json:"reason,omitempty"`
	Met          bool                  `json:"met"`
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
			Annotations: nonNil(r.Annotations), LinearHistory: r.LinearHistory, Reviewers: []string{}, ResolvedThreads: r.ResolvedThreads, LinkedIssue: r.LinkedIssue}
		if r.Reviews != nil {
			row.Approvals, row.Reviewers = int32Of(&r.Reviews.Approvals), nonNil(r.Reviews.Reviewers)
		}
		if r.MergeQueue != nil {
			seconds := int(r.MergeQueue.Timeout / time.Second)
			row.MergeQueueTimeoutSeconds = int32Of(&seconds)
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
	for _, b := range branches {
		if !slices.Contains(heads, b.Head) {
			heads = append(heads, b.Head)
		}
	}
	requirements, err := basesRequirements(ctx, q, repoID, branches)
	if err != nil {
		return err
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
	openThreads, err := openThreadsOf(ctx, q, branches)
	if err != nil {
		return err
	}
	linked, err := linkedOf(ctx, q, branches)
	if err != nil {
		return err
	}
	var readyIDs, otherIDs []uuid.UUID
	var readyHeads []string
	for _, b := range branches {
		merged := b.MergedHead != nil && *b.MergedHead == b.Head
		status, err := setStatus(ctx, q, b.ID, code.Standing{Requirements: requirements[b.Base], Facts: b.Facts, Annotations: annotations[b.Head],
			Reviews: reviews[b.Head], Authors: authors[b.Head], Required: reviewing[b.ID].required, Tasks: reviewing[b.ID].tasks, OpenThreads: openThreads[b.ID],
			LinkedIssue: linked[b.ID], Merged: merged})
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

// basesRequirements is what a merge into each of branches' bases in the repository needs, by the base's name.
func basesRequirements(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branches []statusBranch) (map[string]git.Requirements, error) {
	out := map[string]git.Requirements{}
	for _, b := range branches {
		if _, ok := out[b.Base]; ok {
			continue
		}
		req, err := requirementsOf(ctx, q, repoID, b.Base)
		if err != nil {
			return nil, err
		}
		out[b.Base] = req
	}
	return out, nil
}

// openThreadsOf counts the open threads that reviews' comments started in each of branches' chats.
func openThreadsOf(ctx context.Context, q *queries.Queries, branches []statusBranch) (map[uuid.UUID]int, error) {
	ids := make([]uuid.UUID, 0, len(branches))
	for _, b := range branches {
		ids = append(ids, b.ID)
	}
	rows, err := q.OpenReviewThreads(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("counting the branches' open review comments: %w", err)
	}
	out := make(map[uuid.UUID]int, len(rows))
	for _, r := range rows {
		if r.BranchID != nil {
			out[*r.BranchID] = int(r.OpenCount)
		}
	}
	return out, nil
}

// linkedOf finds which of branches are linked to an issue.
func linkedOf(ctx context.Context, q *queries.Queries, branches []statusBranch) (map[uuid.UUID]bool, error) {
	ids := make([]uuid.UUID, 0, len(branches))
	for _, b := range branches {
		ids = append(ids, b.ID)
	}
	linkedIDs, err := q.LinkedBranches(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the branches linked to issues: %w", err)
	}
	out := make(map[uuid.UUID]bool, len(linkedIDs))
	for _, id := range linkedIDs {
		out[id] = true
	}
	return out, nil
}

// restatusLinked works out again the status of the live branches of branchIDs whose base requires a linked issue, in
// the transaction of a change to their links to issues; but those that wait for the push worker, which then works
// theirs out.
func restatusLinked(ctx context.Context, q *queries.Queries, branchIDs ...uuid.UUID) error {
	rows, err := q.BranchesRequiringIssue(ctx, branchIDs)
	if err != nil {
		return fmt.Errorf("finding the branches that require a linked issue: %w", err)
	}
	branches := make([]queries.BranchesWaitingForRow, len(rows))
	for i, r := range rows {
		branches[i] = queries.BranchesWaitingForRow(r)
	}
	return restatusEach(ctx, q, branches)
}

// restatusCommented works out again the status of the repository's live branch of branchID, in the transaction of a
// change to its review comments, since they hold its merge wherever its head is, and with it that of the branches
// whose head is the commit a review brought them with, nil without one, in one lock; but those that wait for the push
// worker, which then works theirs out. A review without comments names no branch: uuid.Nil.
func restatusCommented(ctx context.Context, q *queries.Queries, repoID, branchID uuid.UUID, sha *string) error {
	rows, err := q.BranchesCommentedOn(ctx, branchID, repoID, sha)
	if err != nil {
		return fmt.Errorf("finding branch %s: %w", branchID, err)
	}
	branches := make([]queries.BranchesWaitingForRow, len(rows))
	for i, r := range rows {
		branches[i] = queries.BranchesWaitingForRow(r)
	}
	return restatusEach(ctx, q, branches)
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

// requirementsOf is what a merge into the repository's branch needs: nothing when /cobranch.yaml names no such branch,
// but the default branch's merge queue and its review comments resolved.
func requirementsOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string) (git.Requirements, error) {
	row, err := q.MergeRequirementsOf(ctx, repoID, branch)
	if errors.Is(err, pgx.ErrNoRows) {
		return git.Requirements{Branch: branch, MergeQueue: mergeQueueOf(branch, nil), ResolvedThreads: branch == git.DefaultBranch}, nil
	}
	if err != nil {
		return git.Requirements{}, fmt.Errorf("reading the merge requirements of branch %s: %w", branch, err)
	}
	req := git.Requirements{Branch: branch, Annotations: row.Annotations, LinearHistory: row.LinearHistory,
		MergeQueue: mergeQueueOf(branch, row.MergeQueueTimeoutSeconds), ResolvedThreads: row.ResolvedThreads, LinkedIssue: row.LinkedIssue}
	if row.Approvals != nil {
		req.Reviews = &git.ReviewRequirements{Approvals: int(*row.Approvals), Reviewers: row.Reviewers}
	}
	return req, nil
}

// mergeQueueOf is the merge queue of branch, which only the default branch has, by how many seconds its
// /cobranch.yaml lets a candidate take: nil for git.DefaultQueueTimeout.
func mergeQueueOf(branch string, timeoutSeconds *int32) *git.MergeQueue {
	switch {
	case branch != git.DefaultBranch:
		return nil
	case timeoutSeconds == nil:
		return &git.MergeQueue{Timeout: git.DefaultQueueTimeout}
	}
	return &git.MergeQueue{Timeout: time.Duration(*timeoutSeconds) * time.Second}
}

// reviewsFor lists the reviews on the repository's commits that heads name, and who is behind them, by commit, when
// any of requirements requires reviews or any branch of reviewing requires a reviewer's approval; nothing otherwise.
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
	branches := make([]queries.BranchesWaitingForRow, len(rows))
	for i, r := range rows {
		branches[i] = queries.BranchesWaitingForRow(r)
	}
	return restatusEach(ctx, q, branches)
}

// restatusNaming works out again the status of the live branches that have a base, but those that wait for the push
// worker, whose base requires the review of one of usernames, in every organization q's scope sees, once a username
// changes hands: the name a person or an agent leaves now names no one, and the one they take names them.
func restatusNaming(ctx context.Context, q *queries.Queries, usernames ...string) error {
	lower := make([]string, 0, len(usernames))
	for _, u := range usernames {
		if u != "" {
			lower = append(lower, strings.ToLower(u))
		}
	}
	if len(lower) == 0 {
		return nil
	}
	rows, err := q.BranchesNaming(ctx, lower)
	if err != nil {
		return fmt.Errorf("finding the branches that require %v: %w", lower, err)
	}
	branches := make([]queries.BranchesWaitingForRow, len(rows))
	for i, r := range rows {
		branches[i] = queries.BranchesWaitingForRow(r)
	}
	return restatusEach(ctx, q, branches)
}

// restatusNamingApart works out again the status of the branches, in any organization, that require one of usernames,
// in a transaction of its own for actor, once the change that moved them has committed: that change's transaction
// can't, pinned to one organization or holding branches already, since every transaction that changes branches'
// statuses locks them in one statement by ID. When it fails, the change stays made, and those branches as they were.
func restatusNamingApart(ctx context.Context, db *DB, actor uuid.UUID, usernames ...string) error {
	if !slices.ContainsFunc(usernames, func(u string) bool { return u != "" }) {
		return nil
	}
	err := db.Everywhere(sharedUsernames).Transact(ctx, "restatusing the branches that require usernames that moved", actor,
		func(ctx context.Context, q *queries.Queries) error {
			return restatusNaming(ctx, q, usernames...)
		})
	if err != nil {
		return fmt.Errorf("the change is made: %w", err)
	}
	return nil
}

// restatusEach works out again the status of rows' branches, a repository at a time.
func restatusEach(ctx context.Context, q *queries.Queries, rows []queries.BranchesWaitingForRow) error {
	byRepo := map[uuid.UUID][]statusBranch{}
	var repoIDs []uuid.UUID
	for _, r := range rows {
		if _, ok := byRepo[r.RepoID]; !ok {
			repoIDs = append(repoIDs, r.RepoID)
		}
		byRepo[r.RepoID] = append(byRepo[r.RepoID], branchOf(r))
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

// checksJSON is checks as a branch's row keeps them.
func checksJSON(checks []code.Check) []checkJSON {
	out := make([]checkJSON, 0, len(checks))
	for _, c := range checks {
		out = append(out, checkJSON{Kind: c.Kind, Name: c.Name, PrincipalID: c.PrincipalID, ReviewerKind: c.ReviewerKind, Status: c.Status,
			Count: c.Count, Required: c.Required, Reviewer: c.Reviewer, Reason: c.Reason, Met: c.Met})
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
		check := code.Check{Kind: c.Kind, Name: c.Name, PrincipalID: c.PrincipalID, ReviewerKind: c.ReviewerKind, Status: c.Status,
			Count: c.Count, Required: c.Required, Reviewer: c.Reviewer, Reason: c.Reason, Met: c.Met}
		if c.PrincipalID == uuid.Nil && c.AgentID != uuid.Nil {
			check.PrincipalID, check.ReviewerKind = c.AgentID, auth.KindAgent
		}
		out = append(out, check)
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

// branchReviewing is where the reviewers of a branch's head stand: the people and agents whose approval of it is
// required, and each agent's latest review task of it, by the agents' names.
type branchReviewing struct {
	required []code.RequiredReviewer
	tasks    []code.ReviewTask
}

// reviewingOf works out, for each of the branches by ID, the people and agents whose approval of its head is required
// (those whose usernames its base's requirements name, then the agents of the organization's required reviewers that
// take the head) and each agent's latest review task of the head.
func reviewingOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branches []statusBranch,
	requirements map[string]git.Requirements) (map[uuid.UUID]branchReviewing, error) {
	list, err := reviewersOf(ctx, q, repoID)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(branches))
	taking := make(map[uuid.UUID][]reviewers.Reviewing, len(branches))
	agentIDs := []uuid.UUID{}
	for _, b := range branches {
		ids = append(ids, b.ID)
		taking[b.ID] = reviewers.Taking(list.list, b.Name, b.ChangedPaths)
		for _, g := range taking[b.ID] {
			if g.Required {
				agentIDs = append(agentIDs, g.Agent.ID)
			}
		}
	}
	var names []string
	for _, req := range requirements {
		if req.Reviews != nil {
			names = append(names, req.Reviews.Reviewers...)
		}
	}
	found, err := requiredPrincipals(ctx, q, repoID, reviewers.Names(names...), agentIDs)
	if err != nil {
		return nil, err
	}
	rows, err := q.ReviewTasksAt(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading the review tasks of the branches' heads: %w", err)
	}
	tasks := reviewTasksOf(rows)
	out := make(map[uuid.UUID]branchReviewing, len(branches))
	for _, b := range branches {
		out[b.ID] = branchReviewing{required: requiredReviewers(requirements[b.Base], found, taking[b.ID], tasks[b.ID]), tasks: tasks[b.ID]}
	}
	return out, nil
}

// requiredPrincipal is a person or an agent whose approval a branch may require: who they are, their username, and why
// they can't approve in the repository, "" when they can.
type requiredPrincipal struct {
	ID       uuid.UUID
	Kind     auth.Kind
	Username string
	Barred   string
}

// foundPrincipals are the people and agents requiredPrincipals finds, by lower-case username and by ID.
type foundPrincipals struct {
	byUsername map[string]requiredPrincipal
	byID       map[uuid.UUID]requiredPrincipal
}

// requiredPrincipals finds the people and agents who hold usernames, lower-case, and the agents of agentIDs, each
// barred from approving in the repository when suspended or without reviews.submit there, as an agent of another
// organization always is, which it finds with the nil ID. Nothing for neither.
func requiredPrincipals(ctx context.Context, q *queries.Queries, repoID uuid.UUID, usernames []string, agentIDs []uuid.UUID) (foundPrincipals, error) {
	out := foundPrincipals{byUsername: map[string]requiredPrincipal{}, byID: map[uuid.UUID]requiredPrincipal{}}
	if len(usernames) == 0 && len(agentIDs) == 0 {
		return out, nil
	}
	rows, err := q.RequiredReviewers(ctx, queries.RequiredReviewersParams{RepoID: repoID, Permission: code.PermReview, Usernames: nonNil(usernames),
		PrincipalIDs: agentIDs})
	if err != nil {
		return out, fmt.Errorf("finding the required reviewers %v: %w", usernames, err)
	}
	for _, r := range rows {
		p := requiredPrincipal{ID: r.ID, Kind: auth.Kind(r.Kind), Username: r.Username}
		switch {
		case r.Suspended:
			p.Barred = code.BarredSuspended
		case !r.HoldsPermission:
			p.Barred = code.BarredPermission
		}
		if r.ID != uuid.Nil {
			out.byID[r.ID] = p
		}
		if r.Username != "" {
			out.byUsername[r.Username] = p
		}
	}
	return out, nil
}

// requiredReviewers lists the people and agents whose approval of a head is required: those whose usernames req
// names, as found finds them, then the agents of the organization's required reviewers among taking, those reviewing
// the head, by their usernames; each once, with why they can't approve and, for an agent, whether it reviews the head
// and its latest review task of it, among tasks.
func requiredReviewers(req git.Requirements, found foundPrincipals, taking []reviewers.Reviewing, tasks []code.ReviewTask) []code.RequiredReviewer {
	var out []code.RequiredReviewer
	add := func(name string, p requiredPrincipal) {
		if p.ID != uuid.Nil && slices.ContainsFunc(out, func(r code.RequiredReviewer) bool { return r.PrincipalID == p.ID }) {
			return
		}
		r := code.RequiredReviewer{Name: name, PrincipalID: p.ID, Kind: p.Kind, Barred: p.Barred}
		if p.Kind == auth.KindAgent {
			r.Reviews = slices.ContainsFunc(taking, func(g reviewers.Reviewing) bool { return g.Agent.ID == p.ID })
			if at := slices.IndexFunc(tasks, func(t code.ReviewTask) bool { return t.Agent.ID == p.ID }); at >= 0 {
				r.Task = &tasks[at]
			}
		}
		out = append(out, r)
	}
	if req.Reviews != nil {
		for _, name := range req.Reviews.Reviewers {
			add(name, found.byUsername[strings.ToLower(name)])
		}
	}
	for _, g := range taking {
		if g.Required {
			p := found.byID[g.Agent.ID]
			p.ID, p.Kind = g.Agent.ID, auth.KindAgent
			add(cmp.Or(p.Username, g.Agent.DisplayName), p)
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
