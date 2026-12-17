package code

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// autoMergeLease is how long a claim holds a queued merge, longer than building and recording a merge mostly takes: a
// Git server that stops while it holds one leaves it to another once the claim lapses. Two that build the same merge
// record it once, as the second finds main moved.
const autoMergeLease = 2 * time.Minute

// QueuedMerge is a merge a branch's auto-merge waits to make, as a Git server claimed it: the branch, the head it
// stood Ready at, and the auto-merge's holder, method and version as they were when it was claimed.
type QueuedMerge struct {
	BranchID uuid.UUID
	OrgID    uuid.UUID
	RepoID   uuid.UUID
	Branch   string
	Head     string
	// Holder is who the merge is for, with their kind and whether they are suspended.
	Holder auth.Principal
	// HolderEmail is the first email the holder holds verified, which the merge's commit writes; "" for none.
	HolderEmail string
	Method      MergeMethod
	Version     int64
}

// AutoMergeQueue is the queue of the merges that branches' auto-merges wait to make: the transaction that makes a
// branch Ready queues its merge at that head, and the Git servers claim and make them
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md, "When it merges").
type AutoMergeQueue interface {
	// ClaimAutoMerge claims the queued merge that waited longest, and that no Git server holds, until until: false when
	// none waits.
	ClaimAutoMerge(ctx context.Context, until time.Time) (QueuedMerge, bool, error)
	// DropAutoMerge drops m from the queue while its auto-merge is still at m's version and queued at m's head: the
	// auto-merge stays on, waiting for the next change to queue it again.
	DropAutoMerge(ctx context.Context, m QueuedMerge) error
	// EndAutoMerge turns m's auto-merge off while it is still at m's version, for reason, which the branch then says
	// with message, and records event auto_merge.changed.
	EndAutoMerge(ctx context.Context, m QueuedMerge, reason AutoMergeReason, message string) error
	// RequeueAutoMerges queues the merges of the branches that stand Ready with auto-merge on and nothing queued,
	// whose queued merge was dropped as the branch or main moved, and says how many it queued.
	RequeueAutoMerges(ctx context.Context) (int, error)
}

// HolderMerges builds and records a merge for a branch's auto-merge's holder, with the checks the merge API makes for
// them, as a push of the base by them: the Git server, which alone builds merges.
type HolderMerges interface {
	MergeFor(ctx context.Context, holder auth.User, repoID uuid.UUID, req MergeRequest) (MergeResult, error)
}

// AutoMerger makes the merges branches' auto-merges queue, each for its holder, once the holder may still merge and
// the branch still stands Ready at the head it was queued at; it never bypasses a requirement. A merge whose branch
// or base moved while it was built drops from the queue, and one refused for good, or whose holder may merge no
// more, turns the auto-merge off, saying why. The Git server runs it.
type AutoMerger struct {
	store  Store
	merges HolderMerges
}

// NewAutoMerger returns the AutoMerger that reads branches from store, which also keeps their auto-merges, and has
// merges build the merges.
func NewAutoMerger(store Store, merges HolderMerges) *AutoMerger {
	return &AutoMerger{store: store, merges: merges}
}

// Requeue queues again the merges of the branches that stand Ready with auto-merge on and nothing queued: the Git
// servers' sweep, every minute, in case a merge dropped as the branch or main moved and no change queued it since.
func (a *AutoMerger) Requeue(ctx context.Context) (int, error) {
	ctx, span := tracer.Start(ctx, "code.AutoMerger.Requeue")
	defer span.End()
	queued, err := a.store.RequeueAutoMerges(ctx)
	if err != nil {
		return 0, recordFailure(span, "queueing the Ready branches' auto-merges again", err)
	}
	span.SetAttributes(attribute.Int("cobranch.auto_merge.requeued_count", queued))
	return queued, nil
}

// MergeNext claims the queued merge that waited longest and makes it, or settles why it can't: false when none waits.
// A merge that fails otherwise drops from the queue, for the next sweep to queue again, and its error is answered.
func (a *AutoMerger) MergeNext(ctx context.Context) (bool, error) {
	ctx, span := tracer.Start(ctx, "code.AutoMerger.MergeNext")
	defer span.End()
	m, ok, err := a.store.ClaimAutoMerge(ctx, time.Now().Add(autoMergeLease))
	if err != nil {
		return false, recordFailure(span, "claiming a queued auto-merge", err)
	}
	if !ok {
		return false, nil
	}
	span.SetAttributes(attribute.String("cobranch.repository.id", m.RepoID.String()), attribute.String("cobranch.branch", m.Branch),
		attribute.String("cobranch.auto_merge.holder.id", m.Holder.ID.String()), attribute.String("cobranch.commit.sha", m.Head))
	if err := a.merge(ctx, m); err != nil {
		if dropErr := a.store.DropAutoMerge(ctx, m); dropErr != nil {
			err = errors.Join(err, dropErr)
		}
		return true, recordFailure(span, "making the auto-merge of "+m.Branch, err)
	}
	return true, nil
}

// merge makes m's merge for its holder once the branch still stands Ready at m's head, or settles why it doesn't.
func (a *AutoMerger) merge(ctx context.Context, m QueuedMerge) error {
	if m.Holder.Suspended {
		return a.end(ctx, m, AutoMergeHolderCannotMerge, m.Holder.DisplayName+" is suspended")
	}
	b, err := a.store.Branch(ctx, m.RepoID, m.Branch)
	if errors.Is(err, repos.ErrNotFound) {
		return nil // archived since it was claimed, which turned its auto-merge off
	}
	if err != nil {
		return fmt.Errorf("reading the branch: %w", err)
	}
	if b.Head != m.Head || b.Status != StatusReady {
		return a.drop(ctx, m)
	}
	base, err := baseRequirements(ctx, a.store, m.RepoID, b)
	if err != nil {
		return err
	}
	req, err := mergeRequest(b, MergeInput{Head: m.Head, Method: m.Method}, base.LinearHistory, false)
	if err != nil {
		return a.settle(ctx, m, err)
	}
	req.By, req.AutoMergeVersion = Merger{ID: m.Holder.ID, Name: m.Holder.DisplayName, Email: m.HolderEmail}, m.Version
	holder := auth.User{Principal: m.Holder}
	if _, err := a.merges.MergeFor(auth.WithViewer(ctx, auth.Authentication{User: holder}), holder, m.RepoID, req); err != nil {
		return a.settle(ctx, m, err)
	}
	return nil // the merge's push ended the auto-merge as merged, in its transaction
}

// settle settles m after its merge failed with err: nothing when its auto-merge went off or changed meanwhile, which
// that change settled; off, saying so, when the holder may merge no more; dropped from the queue when the branch or
// main moved, or the branch stands Ready no more; off with the refusal when it is refused for good while the branch
// still stands Ready at m's head. Any other failure is answered.
func (a *AutoMerger) settle(ctx context.Context, m QueuedMerge, err error) error {
	var refused *MergeError
	var invalid *orgs.ValidationError
	switch {
	case errors.Is(err, ErrAutoMergeChanged):
		return nil
	case errors.Is(err, ErrAutoMergeHolderSuspended):
		return a.end(ctx, m, AutoMergeHolderCannotMerge, m.Holder.DisplayName+" is suspended")
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, repos.ErrNotFound):
		return a.end(ctx, m, AutoMergeHolderCannotMerge, m.Holder.DisplayName+" may no longer merge "+m.Branch)
	case errors.Is(err, ErrBranchMoved):
		return a.drop(ctx, m)
	case errors.As(err, &invalid):
		return a.end(ctx, m, AutoMergeRefused, invalid.Message)
	case !errors.As(err, &refused):
		return err
	}
	switch refused.Code {
	case MergeNothing, MergeNotReady, MergeNotFastForward, MergeConflict:
		// A Ready branch is up to date with its base: only a base that moved since makes it lack anything to merge,
		// lag behind or conflict, and the push that moved it works its status out again.
		return a.drop(ctx, m)
	}
	ready, err := a.readyAt(ctx, m)
	if err != nil {
		return err
	}
	if !ready {
		return a.drop(ctx, m)
	}
	return a.end(ctx, m, AutoMergeRefused, refused.Message)
}

// readyAt reports whether m's branch still stands Ready at m's head: a merge refused while it does is refused for
// good, and one refused after a change made it stand otherwise waits for the next change.
func (a *AutoMerger) readyAt(ctx context.Context, m QueuedMerge) (bool, error) {
	b, err := a.store.Branch(ctx, m.RepoID, m.Branch)
	if errors.Is(err, repos.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading the branch again: %w", err)
	}
	return b.Head == m.Head && b.Status == StatusReady, nil
}

// drop drops m from the queue, leaving its auto-merge on, waiting for the next change.
func (a *AutoMerger) drop(ctx context.Context, m QueuedMerge) error {
	if err := a.store.DropAutoMerge(ctx, m); err != nil {
		return fmt.Errorf("dropping the queued merge: %w", err)
	}
	return nil
}

// end turns m's auto-merge off for reason, which its branch then says with message.
func (a *AutoMerger) end(ctx context.Context, m QueuedMerge, reason AutoMergeReason, message string) error {
	if err := a.store.EndAutoMerge(ctx, m, reason, message); err != nil {
		return fmt.Errorf("turning the auto-merge off, %s: %w", reason, err)
	}
	return nil
}
