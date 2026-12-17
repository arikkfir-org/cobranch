package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// queueRefusal is what a push into the default branch gets while it requires the merge queue, unless the queue lands a
// candidate or the pusher may bypass it.
const queueRefusal = git.DefaultBranch + " merges through its merge queue: add your branch to the queue instead"

// queueViolations adds the merge queue to what the push's move of the default branch breaks, while reqs require it and
// the push isn't the queue landing a candidate
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.md, "Only the queue moves
// main"). An auto-merge's own merge, which the queue took the place of while the Git server built it, is refused with
// code.ErrAutoMergeChanged instead: its auto-merge then waits for the queue.
func queueViolations(push git.Push, timeoutSeconds *int32, broken []string) ([]string, error) {
	if timeoutSeconds == nil || (push.Queue != nil && push.Queue.Step == git.QueueLand) {
		return broken, nil
	}
	if push.Queue == nil && push.AutoMergeVersion != 0 && push.MergeHead != nil {
		return nil, fmt.Errorf("merging %s for its auto-merge while %s requires the merge queue: %w", push.MergeHead.Branch, git.DefaultBranch,
			code.ErrAutoMergeChanged)
	}
	return append([]string{queueRefusal}, broken...), nil
}

// recordQueue records what a push of the merge queue's does with its candidate, in the push's transaction, which holds
// the repository locked: a build records the candidate, a landing ends it as landed, and an end ends it as dropped or
// ejected, an ejection turning the branch's auto-merge off. A candidate that ended, or a queue that main no longer
// requires, meanwhile refuses the push with code.ErrAutoMergeChanged: the Git server then looks again.
func recordQueue(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	if push.Queue == nil {
		return nil
	}
	switch push.Queue.Step {
	case git.QueueBuild:
		return recordCandidate(ctx, q, orgID, push)
	case git.QueueLand:
		return landCandidate(ctx, q, push)
	case git.QueueEnd:
		return endCandidate(ctx, q, orgID, push)
	}
	return fmt.Errorf("recording the merge queue's step %q: no such step", push.Queue.Step)
}

// recordCandidate records the candidate the push builds, while main still requires the queue and tests no other, and
// frees its branch's claim.
func recordCandidate(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	qp := push.Queue
	if _, err := queueStillOn(ctx, q, push); err != nil {
		return err
	}
	switch _, err := q.OpenQueueCandidate(ctx, push.RepoID); {
	case err == nil:
		return fmt.Errorf("building candidate #%d while another is under test: %w", qp.Number, code.ErrAutoMergeChanged)
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("finding the candidate under test: %w", err)
	}
	ids, err := liveBranchIDs(ctx, q, push.RepoID, []string{qp.Branch})
	if err != nil {
		return err
	}
	id, ok := ids[qp.Branch]
	if !ok {
		return fmt.Errorf("building candidate #%d of %s, which is gone: %w", qp.Number, qp.Branch, code.ErrBranchMoved)
	}
	pusherID := push.PusherID
	if err := q.InsertQueueCandidate(ctx, queries.InsertQueueCandidateParams{ID: uuid.Must(uuid.NewV7()), OrgID: orgID, RepoID: push.RepoID,
		Number: qp.Number, BranchID: &id, Branch: qp.Branch, PrincipalID: &pusherID, AutoMergeVersion: push.AutoMergeVersion, Head: qp.Head,
		Base: qp.Base, Sha: qp.Commit, TimeoutSeconds: int32(qp.Timeout / time.Second)}); err != nil { //nolint:gosec // at most a day
		return fmt.Errorf("recording candidate #%d: %w", qp.Number, err)
	}
	// The branch's claim ends with its candidate built: once the candidate is dropped, it is built again at once.
	if err := q.ReleaseQueueFront(ctx, id, push.AutoMergeVersion); err != nil {
		return fmt.Errorf("freeing %s's claim: %w", qp.Branch, err)
	}
	return nil
}

// queueStillOn refuses, with code.ErrAutoMergeChanged, a push of the queue's while main no longer requires it. It
// answers main's requirements otherwise.
func queueStillOn(ctx context.Context, q *queries.Queries, push git.Push) (git.Requirements, error) {
	reqs, err := requirementsOf(ctx, q, push.RepoID, git.DefaultBranch)
	if err != nil {
		return git.Requirements{}, err
	}
	if reqs.MergeQueue == nil {
		return git.Requirements{}, fmt.Errorf("%s of %s's candidate: %s no longer requires the merge queue: %w", push.Queue.Step, push.Queue.Branch,
			git.DefaultBranch, code.ErrAutoMergeChanged)
	}
	return reqs, nil
}

// candidatePassed refuses, with code.ErrAutoMergeChanged, the landing of a candidate on which an annotation that main
// requires isn't Successful any more. The queue saw them all Successful before it landed the candidate. A run may have
// set one again since then, and the queue then looks at the candidate again.
func candidatePassed(ctx context.Context, q *queries.Queries, push git.Push, required []string) error {
	if len(required) == 0 {
		return nil
	}
	rows, err := q.AnnotationsOf(ctx, push.RepoID, []string{push.Queue.Commit})
	if err != nil {
		return fmt.Errorf("reading the annotations of candidate #%d: %w", push.Queue.Number, err)
	}
	successful := map[string]bool{}
	for _, r := range rows {
		successful[r.Annotation.Name] = r.Annotation.Status == string(code.AnnotationSuccessful)
	}
	for _, name := range required {
		if !successful[name] {
			return fmt.Errorf("landing candidate #%d while %s isn't Successful on it: %w", push.Queue.Number, name, code.ErrAutoMergeChanged)
		}
	}
	return nil
}

// landCandidate ends the candidate the push lands, which must still be open for the branch's head at the auto-merge's
// version, with every annotation main requires Successful on it. A candidate with the same files as the branch's head lands with no hidden branch, while no other is under
// test.
func landCandidate(ctx context.Context, q *queries.Queries, push git.Push) error {
	qp := push.Queue
	reqs, err := queueStillOn(ctx, q, push)
	if err != nil {
		return err
	}
	if qp.Number == 0 {
		switch open, err := q.OpenQueueCandidate(ctx, push.RepoID); {
		case err == nil:
			return fmt.Errorf("landing %s while candidate #%d is under test: %w", qp.Branch, open.Number, code.ErrAutoMergeChanged)
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("finding the candidate under test: %w", err)
		}
		return nil
	}
	if err := candidatePassed(ctx, q, push, reqs.Annotations); err != nil {
		return err
	}
	ended, err := q.EndQueueCandidate(ctx, queries.EndQueueCandidateParams{Outcome: string(git.QueueLanded), RepoID: push.RepoID, Number: qp.Number,
		Sha: qp.Commit})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("landing candidate #%d, which ended: %w", qp.Number, code.ErrAutoMergeChanged)
	case err != nil:
		return fmt.Errorf("ending candidate #%d: %w", qp.Number, err)
	case ended.Head != qp.Head || ended.AutoMergeVersion != push.AutoMergeVersion:
		return fmt.Errorf("landing candidate #%d of another head or auto-merge: %w", qp.Number, code.ErrAutoMergeChanged)
	}
	return landCommit(ctx, q, push)
}

// landCommit records that the push, which lands a candidate, brought the candidate's commit to main. The push that built
// the candidate brought it to a hidden branch, which this push deletes.
func landCommit(ctx context.Context, q *queries.Queries, push git.Push) error {
	ids, err := liveBranchIDs(ctx, q, push.RepoID, []string{git.DefaultBranch})
	if err != nil {
		return err
	}
	in := queries.LandQueueCommitParams{PushID: push.ID, RepoID: push.RepoID, Sha: push.Queue.Commit}
	if id, ok := ids[git.DefaultBranch]; ok {
		in.BranchID = &id
	}
	if err := q.LandQueueCommit(ctx, in); err != nil {
		return fmt.Errorf("recording that candidate #%d's commit came to %s: %w", push.Queue.Number, git.DefaultBranch, err)
	}
	return nil
}

// endCandidate ends the candidate whose hidden branch the push deletes, as its step says: dropped, or ejected, which
// turns its branch's auto-merge off, while it is at the version the candidate holds, saying why.
func endCandidate(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push) error {
	qp := push.Queue
	ended, err := q.EndQueueCandidate(ctx, queries.EndQueueCandidateParams{Outcome: string(qp.Outcome), Message: qp.Message, RepoID: push.RepoID,
		Number: qp.Number, Sha: qp.Commit})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("ending candidate #%d, which ended: %w", qp.Number, code.ErrAutoMergeChanged)
	case err != nil:
		return fmt.Errorf("ending candidate #%d: %w", qp.Number, err)
	case qp.Outcome != git.QueueEjected || ended.BranchID == nil:
		return nil
	}
	deleted, err := q.DeleteAutoMerge(ctx, *ended.BranchID, false, ended.AutoMergeVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // turned off or changed meanwhile: nothing of it to end
	}
	if err != nil {
		return fmt.Errorf("turning the auto-merge of %s off: %w", ended.Branch, err)
	}
	why := autoMergeEndedJSON{Reason: code.AutoMergeEjected, At: time.Now(), Head: ended.Head, Message: qp.Message, Annotation: qp.Annotation,
		Candidate: &endedCandidateJSON{Number: qp.Number, Commit: qp.Commit}}
	if qp.HolderGone {
		why.Reason, why.By = code.AutoMergeHolderCannotMerge, &deleted.PrincipalID
	}
	return autoMergeWentOff(ctx, q, orgID, push.RepoID, *ended.BranchID, ended.Branch, auth.CobranchID, deleted, why)
}

// ClaimCandidate claims, until until, the open candidate that has been due longest and that no Git server holds, and
// reads where it stands: false when none is due (code.MergeQueueStore).
func (s *CodeStore) ClaimCandidate(ctx context.Context, until time.Time) (code.CandidateStanding, bool, error) {
	r, err := s.db.Everywhere("the Git servers' merge queues, across organizations").ClaimQueueCandidate(ctx, until)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.CandidateStanding{}, false, nil
	}
	if err != nil {
		return code.CandidateStanding{}, false, fmt.Errorf("claiming a candidate: %w", err)
	}
	standing := code.CandidateStanding{Candidate: code.Candidate{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, Number: r.Number, Branch: r.Branch,
		Head: r.Head, AutoMergeVersion: r.AutoMergeVersion, Base: r.Base, Commit: r.Sha, Since: r.CreatedAt, TimeoutAt: r.TimeoutAt},
		CheckedAt: r.CheckedAt, WakeCount: r.WakeCount}
	if r.BranchID != nil {
		standing.Candidate.BranchID = *r.BranchID
	}
	err = s.db.In(r.OrgID).Transact(ctx, "reading where candidate #"+fmt.Sprint(r.Number)+" stands", uuid.Nil,
		func(ctx context.Context, q *queries.Queries) error {
			return readStanding(ctx, q, r.PrincipalID, &standing)
		})
	if err != nil {
		return code.CandidateStanding{}, false, err
	}
	return standing, true, nil
}

// readStanding reads where standing's candidate stands, for holderID, who it was built for: nil once they are gone.
func readStanding(ctx context.Context, q *queries.Queries, holderID *uuid.UUID, standing *code.CandidateStanding) error {
	c := &standing.Candidate
	if holderID != nil {
		h, err := q.QueueHolder(ctx, *holderID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("reading who candidate #%d is for: %w", c.Number, err)
		}
		if err == nil {
			c.Holder = auth.Principal{ID: *holderID, Kind: auth.Kind(h.Kind), DisplayName: h.DisplayName, Username: orEmpty(h.Username),
				Suspended: h.Suspended}
			c.HolderEmail = h.Email
		}
	}
	settings, err := q.QueueSettings(ctx, c.RepoID)
	if err != nil {
		return fmt.Errorf("reading the merge queue's settings: %w", err)
	}
	standing.QueueOn, standing.Required, standing.MainTip = settings.MergeQueueTimeoutSeconds != nil, settings.Annotations, orEmpty(settings.MainTip)
	rows, err := q.MergeQueue(ctx, c.RepoID)
	if err != nil {
		return fmt.Errorf("reading the merge queue: %w", err)
	}
	if len(rows) > 0 {
		front := queuedBranchOf(rows[0], 1)
		standing.Front = &front
	}
	annotations, err := annotationsAt(ctx, q, c.RepoID, []string{c.Commit})
	if err != nil {
		return err
	}
	standing.Annotations = annotations[c.Commit]
	return nil
}

// queuedBranchOf is the branch a row of the merge queue holds, at position.
func queuedBranchOf(r queries.MergeQueueRow, position int) code.QueuedBranch {
	return code.QueuedBranch{BranchID: r.BranchID, Branch: r.Name, Head: r.QueuedHead, Version: r.Version, QueuedAt: r.QueuedAt, Position: position,
		Holder: code.Principal{ID: r.PrincipalID, DisplayName: r.HolderName, Username: orEmpty(r.HolderUsername)}}
}

// ReleaseCandidate frees s's candidate to wait: due again at its timeout, unless something woke it since s was read
// (code.MergeQueueStore).
func (s *CodeStore) ReleaseCandidate(ctx context.Context, standing code.CandidateStanding) error {
	c := standing.Candidate
	if err := s.db.In(c.OrgID).ReleaseQueueCandidate(ctx, standing.WakeCount, c.ID); err != nil {
		return fmt.Errorf("freeing candidate #%d: %w", c.Number, err)
	}
	return nil
}

// ClaimQueueFront claims, until until, the first branch in the queue of a repository that tests no candidate, while
// it stands Ready at the head it was queued at: false when none waits (code.MergeQueueStore).
func (s *CodeStore) ClaimQueueFront(ctx context.Context, until time.Time) (code.QueueFront, bool, error) {
	r, err := s.db.Everywhere("the Git servers' merge queues, across organizations").ClaimQueueFront(ctx, until)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.QueueFront{}, false, nil
	}
	if err != nil {
		return code.QueueFront{}, false, fmt.Errorf("claiming the first branch of a merge queue: %w", err)
	}
	m := code.QueuedMerge{BranchID: r.BranchID, OrgID: r.OrgID, RepoID: r.RepoID, Branch: r.BranchName, Head: r.QueuedHead, Method: code.MethodMerge,
		Holder: auth.Principal{ID: r.PrincipalID, Kind: auth.Kind(r.PrincipalKind), DisplayName: r.PrincipalName, Username: orEmpty(r.PrincipalUsername),
			Suspended: r.PrincipalSuspended},
		HolderEmail: r.PrincipalEmail, Version: r.Version}
	return code.QueueFront{Merge: m, Number: r.Number, Timeout: time.Duration(r.TimeoutSeconds) * time.Second}, true, nil
}

// ReleaseQueueFront frees f's claim while its auto-merge is at f's version (code.MergeQueueStore).
func (s *CodeStore) ReleaseQueueFront(ctx context.Context, f code.QueueFront) error {
	if err := s.db.In(f.Merge.OrgID).ReleaseQueueFront(ctx, f.Merge.BranchID, f.Merge.Version); err != nil {
		return fmt.Errorf("freeing %s for another try: %w", f.Merge.Branch, err)
	}
	return nil
}

// MergeQueue reads the repository's merge queue, with the annotations on its candidate: nil while main requires none
// (code.MergeQueueReader).
func (s *CodeStore) MergeQueue(ctx context.Context, repoID uuid.UUID) (*code.MergeQueue, error) {
	var queue *code.MergeQueue
	err := s.db.Of(Repositories, repoID).Transact(ctx, "reading the merge queue", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		var err error
		queue, err = mergeQueueAt(ctx, q, repoID, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return queue, nil
}

// mergeQueueAt reads the repository's merge queue, with the annotations on its candidate when withAnnotations is true:
// nil while main requires none.
func mergeQueueAt(ctx context.Context, q *queries.Queries, repoID uuid.UUID, withAnnotations bool) (*code.MergeQueue, error) {
	settings, err := q.QueueSettings(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the merge queue's settings: %w", err)
	}
	if settings.MergeQueueTimeoutSeconds == nil {
		return nil, nil
	}
	rows, err := q.MergeQueue(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("reading the merge queue: %w", err)
	}
	queue := &code.MergeQueue{Branches: make([]code.QueuedBranch, 0, len(rows))}
	for i, r := range rows {
		queue.Branches = append(queue.Branches, queuedBranchOf(r, i+1))
	}
	open, err := q.OpenQueueCandidate(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return queue, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the candidate under test: %w", err)
	}
	queue.Candidate = &code.QueueCandidate{Number: open.Number, Branch: git.CandidateBranch(open.Number), Queued: open.Branch, Head: open.Head,
		Commit: open.Sha, Base: open.Base, Since: open.CreatedAt, TimeoutAt: open.TimeoutAt}
	if withAnnotations {
		annotations, err := annotationsAt(ctx, q, repoID, []string{open.Sha})
		if err != nil {
			return nil, err
		}
		queue.Candidate.Annotations = append([]code.Annotation{}, annotations[open.Sha]...)
	}
	return queue, nil
}

// withQueuePlaces sets the place in the repository's merge queue of each of branches whose auto-merge is on, while
// main requires the queue. A visitor reads no auto-merge, so nothing.
func (s *CodeStore) withQueuePlaces(ctx context.Context, repoID uuid.UUID, branches []code.Branch) error {
	merges := map[uuid.UUID]*code.AutoMerge{}
	for i := range branches {
		if branches[i].AutoMerge != nil {
			merges[branches[i].ID] = branches[i].AutoMerge
		}
	}
	return s.placeInQueue(ctx, repoID, merges)
}

// withQueuePlacesIn sets the place in its repository's merge queue of each of branches, the branches of out, in order.
func (s *CodeStore) withQueuePlacesIn(ctx context.Context, out []code.RepoBranch, branches []code.Branch) error {
	byRepo := map[uuid.UUID]map[uuid.UUID]*code.AutoMerge{}
	for i := range branches {
		if branches[i].AutoMerge == nil {
			continue
		}
		if byRepo[out[i].RepoID] == nil {
			byRepo[out[i].RepoID] = map[uuid.UUID]*code.AutoMerge{}
		}
		byRepo[out[i].RepoID][branches[i].ID] = branches[i].AutoMerge
	}
	for repoID, merges := range byRepo {
		if err := s.placeInQueue(ctx, repoID, merges); err != nil {
			return err
		}
	}
	return nil
}

// placeInQueue sets the place in the repository's merge queue of each auto-merge of merges, by its branch's ID, while
// main requires the queue: the first branch's with the candidate under test. A branch not in the queue keeps none.
func (s *CodeStore) placeInQueue(ctx context.Context, repoID uuid.UUID, merges map[uuid.UUID]*code.AutoMerge) error {
	if auth.Visiting(ctx) || len(merges) == 0 {
		return nil
	}
	var queue *code.MergeQueue
	err := s.db.Of(Repositories, repoID).Transact(ctx, "reading the merge queue", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		var err error
		queue, err = mergeQueueAt(ctx, q, repoID, false)
		return err
	})
	if err != nil || queue == nil {
		return err
	}
	for _, qb := range queue.Branches {
		am, ok := merges[qb.BranchID]
		if !ok {
			continue
		}
		place := &code.QueuePlace{Position: qb.Position}
		if c := queue.Candidate; c != nil && qb.Position == 1 && c.Queued == qb.Branch {
			place.Candidate = &code.QueuedCandidate{Number: c.Number, Branch: c.Branch, Commit: c.Commit, Base: c.Base, Since: c.Since}
		}
		am.Queue = place
	}
	return nil
}

// withCandidate sets e's candidate, for an event on the hidden branch of a merge queue's candidate: the branch it
// tests, which jobs and targets match, and where it merges that branch. An event on another branch keeps none.
func withCandidate(ctx context.Context, q *queries.Queries, e *jobs.Event) error {
	if e.Candidate != nil {
		return nil
	}
	branch, ok := git.Branch(e.Ref)
	if !ok {
		return nil
	}
	number, ok := git.CandidateNumber(branch)
	if !ok {
		return nil
	}
	candidates, err := candidatesOf(ctx, q, e.RepoID, []int64{number})
	if err != nil {
		return err
	}
	if c, ok := candidates[number]; ok {
		e.Candidate = &c
	}
	return nil
}

// candidatesOf reads the repository's candidates numbered numbers, open or ended, by number.
func candidatesOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, numbers []int64) (map[int64]jobs.Candidate, error) {
	if len(numbers) == 0 {
		return nil, nil
	}
	rows, err := q.QueueCandidates(ctx, repoID, numbers)
	if err != nil {
		return nil, fmt.Errorf("reading the merge queue's candidates: %w", err)
	}
	out := make(map[int64]jobs.Candidate, len(rows))
	for _, r := range rows {
		out[r.Number] = jobs.Candidate{Number: r.Number, Branch: r.Branch, Head: r.Head, Base: r.Base}
	}
	return out, nil
}

// matchedBranch is the name that targets match a branch by: the queued branch's, for the hidden branch of a merge
// queue's candidate, and "" for another hidden branch or a candidate Cobranch has no record of, which no target
// matches.
func matchedBranch(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string) (string, error) {
	if !git.Hidden(branch) {
		return branch, nil
	}
	e := jobs.Event{RepoID: repoID, Ref: "refs/heads/" + branch}
	if err := withCandidate(ctx, q, &e); err != nil || e.Candidate == nil {
		return "", err
	}
	return e.Candidate.Branch, nil
}
