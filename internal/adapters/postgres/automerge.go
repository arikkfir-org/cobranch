package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// autoMergeEndedJSON is how branches.auto_merge_ended keeps why and when a branch's auto-merge last went off
// (db/migrations/00114_auto_merge.sql): who stopped it, the head a push moved the branch to or a merge took in, the
// refusal or the reason for the holder, and, for a branch the merge queue landed or ejected, its candidate and the
// required annotation that failed on it.
type autoMergeEndedJSON struct {
	Reason     code.AutoMergeReason `json:"reason"`
	At         time.Time            `json:"at"`
	By         *uuid.UUID           `json:"by,omitempty"`
	Head       string               `json:"head,omitempty"`
	Message    string               `json:"message,omitempty"`
	Candidate  *endedCandidateJSON  `json:"candidate,omitempty"`
	Annotation string               `json:"annotation,omitempty"`
}

// endedCandidateJSON is how autoMergeEndedJSON keeps a merge queue's candidate: its number and its commit.
type endedCandidateJSON struct {
	Number int64  `json:"number"`
	Commit string `json:"commit"`
}

// AutoMergeOf reads the auto-merge of the repository's live branch of name: nil while it is off, repos.ErrNotFound for
// no such branch (code.AutoMergeStore).
func (s *CodeStore) AutoMergeOf(ctx context.Context, repoID uuid.UUID, name string) (*code.AutoMerge, error) {
	r, err := s.db.Of(Repositories, repoID).AutoMergeNamed(ctx, repoID, name)
	if err != nil {
		return nil, wrapRepo("reading the branch's auto-merge", err)
	}
	am := autoMergeOf(r.PrincipalID, r.HolderName, r.HolderUsername, r.Method, r.Version, r.CreatedAt)
	if am == nil {
		return nil, nil
	}
	return am, s.placeInQueue(ctx, repoID, map[uuid.UUID]*code.AutoMerge{r.ID: am})
}

// autoMergeOf is the auto-merge a row's columns hold: nil for one that is off, without a holder.
func autoMergeOf(holderID *uuid.UUID, holderName, holderUsername, method *string, version *int64, since *time.Time) *code.AutoMerge {
	if holderID == nil || version == nil || since == nil {
		return nil
	}
	am := &code.AutoMerge{Holder: code.Principal{ID: *holderID, Username: orEmpty(holderUsername)}, Version: *version, Since: *since}
	if holderName != nil {
		am.Holder.DisplayName = *holderName
	}
	if method != nil {
		am.Method = code.MergeMethod(*method)
	}
	return am
}

// EnableAutoMerge turns the auto-merge of the repository's live branch of name on for actor, by method, in a
// transaction that names them: a new one for version 0, or one at version that it makes theirs. It queues the merge
// at once when the branch is Ready, clears why it went off before, and records event auto_merge.changed
// (code.AutoMergeStore).
func (s *CodeStore) EnableAutoMerge(ctx context.Context, actor auth.Principal, repoID uuid.UUID, name string, version int64,
	method code.MergeMethod) (code.AutoMerge, code.AutoMergeAction, error) {
	var (
		am       code.AutoMerge
		action   code.AutoMergeAction
		branchID uuid.UUID
	)
	err := s.db.Of(Repositories, repoID).Transact(ctx, "turning auto-merge on", actor.ID, func(ctx context.Context, q *queries.Queries) error {
		b, err := q.AutoMergeBranch(ctx, repoID, name)
		if err != nil {
			return wrapRepo("finding the branch", err)
		}
		branchID = b.ID
		var queued *string
		if b.Status != nil && *b.Status == string(code.StatusReady) {
			queued = &b.Head
		}
		if am, action, err = setAutoMerge(ctx, q, b, actor, repoID, version, method, queued); err != nil {
			return err
		}
		if err := q.SetAutoMergeEnded(ctx, nil, b.ID); err != nil {
			return fmt.Errorf("clearing why it went off: %w", err)
		}
		if queued != nil {
			if err := q.NotifyAutoMerges(ctx); err != nil {
				return fmt.Errorf("notifying the Git servers: %w", err)
			}
		}
		return orgEvent(ctx, q, &b.OrgID, actor.ID, "auto_merge.changed", repoID, map[string]any{
			"branch": name, "branchID": b.ID, "action": action, "holder": actor.ID, "method": method,
		})
	})
	if err != nil {
		return code.AutoMerge{}, "", err
	}
	return am, action, s.placeInQueue(ctx, repoID, map[uuid.UUID]*code.AutoMerge{branchID: &am})
}

// setAutoMerge writes the auto-merge of branch b for actor, by method, queued at queued (nil for none): a new one for
// version 0, or the one at version (code.AnyAutoMerge for whichever is on), which it makes theirs, as taken over when
// someone else held it. code.ErrAutoMergeChanged when it is on for version 0, or at another version, or off, for any
// other.
func setAutoMerge(ctx context.Context, q *queries.Queries, b queries.AutoMergeBranchRow, actor auth.Principal, repoID uuid.UUID, version int64,
	method code.MergeMethod, queued *string) (code.AutoMerge, code.AutoMergeAction, error) {
	var methodColumn *string
	if method != "" {
		methodColumn = (*string)(&method)
	}
	am := code.AutoMerge{Holder: code.Principal{ID: actor.ID, DisplayName: actor.DisplayName, Username: actor.Username},
		Method: method}
	if version == code.AnyAutoMerge && b.Version != nil {
		version = *b.Version
	}
	switch {
	case version == 0 && b.PrincipalID != nil, version != 0 && (b.Version == nil || *b.Version != version):
		return code.AutoMerge{}, "", code.ErrAutoMergeChanged
	case version == 0:
		r, err := q.InsertAutoMerge(ctx, queries.InsertAutoMergeParams{BranchID: b.ID, OrgID: b.OrgID, RepoID: repoID, PrincipalID: actor.ID,
			Method: methodColumn, QueuedHead: queued})
		if err != nil {
			return code.AutoMerge{}, "", fmt.Errorf("turning it on: %w", err)
		}
		am.Version, am.Since = r.Version, r.CreatedAt
		return am, code.AutoMergeOn, nil
	}
	r, err := q.ChangeAutoMerge(ctx, queries.ChangeAutoMergeParams{PrincipalID: actor.ID, Method: methodColumn, QueuedHead: queued,
		BranchID: b.ID, Version: version})
	if err != nil {
		return code.AutoMerge{}, "", fmt.Errorf("making it %s's: %w", actor.ID, err)
	}
	am.Version, am.Since = r.Version, r.CreatedAt
	if *b.PrincipalID != actor.ID {
		return am, code.AutoMergeTakenOver, nil
	}
	return am, code.AutoMergeOn, nil
}

// DisableAutoMerge turns the auto-merge of the repository's live branch of name off for actor while it is at version
// (code.AnyAutoMerge for any), in a transaction that names them, says it was turned off, and records event
// auto_merge.changed (code.AutoMergeStore).
func (s *CodeStore) DisableAutoMerge(ctx context.Context, actor, repoID uuid.UUID, name string, version int64) error {
	return s.db.Of(Repositories, repoID).Transact(ctx, "turning auto-merge off", actor, func(ctx context.Context, q *queries.Queries) error {
		b, err := q.AutoMergeBranch(ctx, repoID, name)
		if err != nil {
			return wrapRepo("finding the branch", err)
		}
		if b.PrincipalID == nil {
			return code.ErrAutoMergeOff
		}
		deleted, err := q.DeleteAutoMerge(ctx, b.ID, version == code.AnyAutoMerge, version)
		if errors.Is(err, pgx.ErrNoRows) {
			return code.ErrAutoMergeChanged
		}
		if err != nil {
			return fmt.Errorf("turning it off: %w", err)
		}
		return autoMergeWentOff(ctx, q, b.OrgID, repoID, b.ID, name, actor, deleted,
			autoMergeEndedJSON{Reason: code.AutoMergeTurnedOff, At: time.Now(), By: &actor})
	})
}

// endAutoMerge turns off the auto-merge of the repository's branch of branchID, whatever version it is at, for the
// reason ended says, which the branch then keeps, and records event auto_merge.changed for actorID: nothing while it is
// off. The transactions of the pushes that merge, move or archive a branch end its auto-merge through it.
func endAutoMerge(ctx context.Context, q *queries.Queries, orgID, repoID, branchID uuid.UUID, name string, actorID uuid.UUID,
	ended autoMergeEndedJSON) error {
	deleted, err := q.DeleteAutoMerge(ctx, branchID, true, 0)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("turning the auto-merge of %s off: %w", name, err)
	}
	return autoMergeWentOff(ctx, q, orgID, repoID, branchID, name, actorID, deleted, ended)
}

// autoMergeWentOff has the branch of branchID say why its auto-merge, deleted, went off, and records event
// auto_merge.changed for actorID, with its holder and method.
func autoMergeWentOff(ctx context.Context, q *queries.Queries, orgID, repoID, branchID uuid.UUID, name string, actorID uuid.UUID,
	deleted queries.DeleteAutoMergeRow, ended autoMergeEndedJSON) error {
	encoded, err := json.Marshal(ended)
	if err != nil {
		return fmt.Errorf("encoding why the auto-merge went off: %w", err)
	}
	if err := q.SetAutoMergeEnded(ctx, encoded, branchID); err != nil {
		return fmt.Errorf("saying why the auto-merge of %s went off: %w", name, err)
	}
	details := map[string]any{"branch": name, "branchID": branchID, "action": code.AutoMergeOff, "holder": deleted.PrincipalID,
		"reason": ended.Reason}
	if deleted.Method != nil {
		details["method"] = *deleted.Method
	}
	if ended.Head != "" {
		details["head"] = ended.Head
	}
	if ended.Message != "" {
		details["message"] = ended.Message
	}
	return orgEvent(ctx, q, &orgID, actorID, "auto_merge.changed", repoID, details)
}

// endAutoMerges ends the auto-merges the push ends, before it moves its refs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md, "What turns it off"): of each
// branch it merges at the head the branch stands at once it applies, or deletes, as merged, by auto-merge when it is
// the auto-merge's own merge and by hand otherwise; and of each branch it moves on, when its pusher may not merge, as
// pushed. after are the repository's branches once the push applies. A branch it archives otherwise ends its
// auto-merge as it is archived. An auto-merge's own merge records only while that auto-merge still waits for it.
func endAutoMerges(ctx context.Context, q *queries.Queries, orgID uuid.UUID, push git.Push, after map[string]string) error {
	if err := checkAutoMergeWaits(ctx, q, push); err != nil {
		return err
	}
	ends := autoMergeEnds(push, after)
	if len(ends) == 0 {
		return nil
	}
	names := make([]string, 0, len(ends))
	for name := range ends {
		names = append(names, name)
	}
	ids, err := liveBranchIDs(ctx, q, push.RepoID, names)
	if err != nil {
		return err
	}
	for name, id := range ids {
		if err := endAutoMerge(ctx, q, orgID, push.RepoID, id, name, push.PusherID, ends[name]); err != nil {
			return err
		}
	}
	return nil
}

// autoMergeEnds are why the push ends the auto-merges it ends, by branch: those of the branches it merges as merged,
// and of those it moves on, when its pusher may not merge, as pushed (endAutoMerges).
func autoMergeEnds(push git.Push, after map[string]string) map[string]autoMergeEndedJSON {
	at := time.Now()
	ends := map[string]autoMergeEndedJSON{}
	for _, h := range push.Merges() {
		if tip, live := after[h.Branch]; live && tip != h.SHA {
			continue // merged up to an earlier head: the branch still has commits to merge
		}
		reason := code.AutoMergeMergedByHand
		if push.AutoMergeVersion != 0 && push.MergeHead != nil && push.MergeHead.Branch == h.Branch {
			reason = code.AutoMergeMerged
		}
		end := autoMergeEndedJSON{Reason: reason, At: at, By: &push.PusherID, Head: h.SHA}
		if qp := push.Queue; qp != nil && qp.Step == git.QueueLand && qp.Number > 0 && qp.Branch == h.Branch {
			end.Candidate = &endedCandidateJSON{Number: qp.Number, Commit: qp.Commit}
		}
		ends[h.Branch] = end
	}
	if push.MayMerge {
		return ends
	}
	for _, u := range push.Updates {
		name, ok := git.Branch(u.Name)
		if _, merged := ends[name]; !ok || merged || u.Old == git.ZeroSHA || u.New == git.ZeroSHA {
			continue
		}
		ends[name] = autoMergeEndedJSON{Reason: code.AutoMergePushed, At: at, By: &push.PusherID, Head: u.New}
	}
	return ends
}

// checkAutoMergeWaits refuses, with code.ErrAutoMergeChanged, the merge an auto-merge asked for once that auto-merge
// is no longer on at the version that asked, queued at the head it merges: it went off, someone took it over or
// changed it, the branch stands Ready there no more, or its organization is being deleted, while the Git server built
// the merge. The push's transaction holds the branches locked, and the auto-merge too once it waits, so none of those
// changes can come before the push records. It refuses with code.ErrAutoMergeHolderSuspended once the auto-merge's
// holder was suspended meanwhile.
func checkAutoMergeWaits(ctx context.Context, q *queries.Queries, push git.Push) error {
	if push.AutoMergeVersion == 0 || push.MergeHead == nil {
		return nil
	}
	suspended, err := q.LockWaitingAutoMerge(ctx, queries.LockWaitingAutoMergeParams{RepoID: push.RepoID, Name: push.MergeHead.Branch,
		Version: push.AutoMergeVersion, Head: push.MergeHead.SHA})
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("merging %s for its auto-merge at version %d: %w", push.MergeHead.Branch, push.AutoMergeVersion,
			code.ErrAutoMergeChanged)
	}
	if err != nil {
		return fmt.Errorf("checking the auto-merge of %s: %w", push.MergeHead.Branch, err)
	}
	if suspended {
		return fmt.Errorf("merging %s for its auto-merge at version %d: %w", push.MergeHead.Branch, push.AutoMergeVersion,
			code.ErrAutoMergeHolderSuspended)
	}
	return nil
}

// queueAutoMerges queues the merges of the restatused branches that stand Ready, at the heads they stand Ready at, and
// notifies the Git servers when any has its auto-merge on: a branch queued already may be the first of a merge queue
// again, once it stands Ready again at the same head. The others no longer stand Ready where their merges were queued,
// so those drop, and their auto-merges wait for the next change
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md, "When it merges").
func queueAutoMerges(ctx context.Context, q *queries.Queries, readyIDs []uuid.UUID, readyHeads []string, otherIDs []uuid.UUID) error {
	if len(otherIDs) > 0 {
		if err := q.UnqueueAutoMerges(ctx, otherIDs); err != nil {
			return fmt.Errorf("dropping the auto-merges of branches that aren't Ready: %w", err)
		}
	}
	if len(readyIDs) == 0 {
		return nil
	}
	queued, err := q.QueueAutoMerges(ctx, readyIDs, readyHeads)
	if err != nil {
		return fmt.Errorf("queueing the auto-merges of Ready branches: %w", err)
	}
	if len(queued) == 0 {
		if err := q.NotifyAutoMergesOf(ctx, readyIDs); err != nil {
			return fmt.Errorf("notifying the Git servers: %w", err)
		}
		return nil
	}
	if err := q.NotifyAutoMerges(ctx); err != nil {
		return fmt.Errorf("notifying the Git servers: %w", err)
	}
	return nil
}

// withAutoMerges sets the auto-merge of each of branches, on or ended, for a member: a visitor reads none, as the
// table that keeps them is closed to visitors.
func (s *CodeStore) withAutoMerges(ctx context.Context, scope Scope, branches []code.Branch) error {
	ids := make([]uuid.UUID, 0, len(branches))
	for _, b := range branches {
		ids = append(ids, b.ID)
	}
	rows, err := autoMergesOf(ctx, scope, ids)
	if err != nil {
		return err
	}
	for i := range branches {
		r, ok := rows[branches[i].ID]
		if !ok {
			continue
		}
		branches[i].AutoMerge = autoMergeOf(r.PrincipalID, r.HolderName, r.HolderUsername, r.Method, r.Version, r.CreatedAt)
		if branches[i].AutoMergeEnded, err = autoMergeEndedOf(r.AutoMergeEnded, r.EndedByName, r.EndedByUsername); err != nil {
			return err
		}
	}
	return nil
}

// withAutoMergesEnded sets why the auto-merge of each of the archived branches last went off, as it stood when the
// branch was archived, for a member: a visitor reads none, as of a live branch.
func (s *CodeStore) withAutoMergesEnded(ctx context.Context, repoID uuid.UUID, list []code.ArchivedBranch) ([]code.ArchivedBranch, error) {
	ids := make([]uuid.UUID, 0, len(list))
	for _, b := range list {
		ids = append(ids, b.ID)
	}
	rows, err := autoMergesOf(ctx, s.db.Of(Repositories, repoID), ids)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if r, ok := rows[list[i].ID]; ok {
			if list[i].AutoMergeEnded, err = autoMergeEndedOf(r.AutoMergeEnded, r.EndedByName, r.EndedByUsername); err != nil {
				return nil, err
			}
		}
	}
	return list, nil
}

// autoMergesOf reads the auto-merges of the branches ids names, on or ended, by branch, for a member: none for a
// visitor, whose role the table that keeps them refuses.
func autoMergesOf(ctx context.Context, scope Scope, ids []uuid.UUID) (map[uuid.UUID]queries.AutoMergesOfRow, error) {
	if auth.Visiting(ctx) || len(ids) == 0 {
		return nil, nil
	}
	rows, err := scope.AutoMergesOf(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading the branches' auto-merges: %w", err)
	}
	byBranch := make(map[uuid.UUID]queries.AutoMergesOfRow, len(rows))
	for _, r := range rows {
		byBranch[r.BranchID] = r
	}
	return byBranch, nil
}

// autoMergeEndedOf is why a branch's auto-merge last went off as its column keeps it, naming who stopped it by
// byName and byUsername: nil for none, and By nil once they are gone.
func autoMergeEndedOf(column []byte, byName, byUsername *string) (*code.AutoMergeEnded, error) {
	if column == nil {
		return nil, nil
	}
	var j autoMergeEndedJSON
	if err := json.Unmarshal(column, &j); err != nil {
		return nil, fmt.Errorf("decoding why the auto-merge went off: %w", err)
	}
	ended := &code.AutoMergeEnded{Reason: j.Reason, At: j.At, Head: j.Head, Message: j.Message, Annotation: j.Annotation}
	if j.Candidate != nil {
		ended.Candidate = &code.EndedCandidate{Number: j.Candidate.Number, Commit: j.Candidate.Commit}
	}
	if j.By != nil && byName != nil {
		ended.By = &code.Principal{ID: *j.By, DisplayName: *byName, Username: orEmpty(byUsername)}
	}
	return ended, nil
}

// ClaimAutoMerge claims, until until, the queued merge that waited longest and that no Git server holds: false when
// none waits (code.AutoMergeQueue).
func (s *CodeStore) ClaimAutoMerge(ctx context.Context, until time.Time) (code.QueuedMerge, bool, error) {
	r, err := s.db.Everywhere("the Git servers' queue of auto-merges, across organizations").ClaimAutoMerge(ctx, until)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.QueuedMerge{}, false, nil
	}
	if err != nil {
		return code.QueuedMerge{}, false, fmt.Errorf("claiming a queued auto-merge: %w", err)
	}
	m := code.QueuedMerge{BranchID: r.BranchID, OrgID: r.OrgID, RepoID: r.RepoID, Branch: r.BranchName, Head: r.QueuedHead,
		Holder: auth.Principal{ID: r.PrincipalID, Kind: auth.Kind(r.PrincipalKind), DisplayName: r.PrincipalName, Username: orEmpty(r.PrincipalUsername),
			Suspended: r.PrincipalSuspended},
		HolderEmail: r.PrincipalEmail, Version: r.Version}
	if r.Method != nil {
		m.Method = code.MergeMethod(*r.Method)
	}
	return m, true, nil
}

// DropAutoMerge drops m from the queue while its auto-merge is at m's version and queued at m's head
// (code.AutoMergeQueue).
func (s *CodeStore) DropAutoMerge(ctx context.Context, m code.QueuedMerge) error {
	if err := s.db.In(m.OrgID).DropAutoMerge(ctx, m.BranchID, m.Version, m.Head); err != nil {
		return fmt.Errorf("dropping the queued auto-merge of %s: %w", m.Branch, err)
	}
	return nil
}

// EndAutoMerge turns m's auto-merge off while it is at m's version, for reason and message, which the branch then
// says, as a change of Cobranch's own; nothing when it changed since m was claimed (code.AutoMergeQueue).
func (s *CodeStore) EndAutoMerge(ctx context.Context, m code.QueuedMerge, reason code.AutoMergeReason, message string) error {
	return s.db.In(m.OrgID).Transact(ctx, "turning the auto-merge of "+m.Branch+" off", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		deleted, err := q.DeleteAutoMerge(ctx, m.BranchID, false, m.Version)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("turning it off: %w", err)
		}
		return autoMergeWentOff(ctx, q, m.OrgID, m.RepoID, m.BranchID, m.Branch, auth.CobranchID, deleted,
			autoMergeEndedJSON{Reason: reason, At: time.Now(), By: &deleted.PrincipalID, Head: m.Head, Message: message})
	})
}

// RequeueAutoMerges queues the merges of the live branches that stand Ready with auto-merge on and nothing queued, in
// every organization, and counts them (code.AutoMergeQueue).
func (s *CodeStore) RequeueAutoMerges(ctx context.Context) (int, error) {
	n, err := s.db.Everywhere("the Git servers' sweep of auto-merges, across organizations").RequeueAutoMerges(ctx)
	if err != nil {
		return 0, fmt.Errorf("queueing the Ready branches' auto-merges again: %w", err)
	}
	return int(n), nil
}
