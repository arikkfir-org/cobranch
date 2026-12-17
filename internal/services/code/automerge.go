package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// AutoMerge is a branch's auto-merge while it is on: someone who may merge the branch asked Cobranch to merge it for
// them the moment it is Ready (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md).
type AutoMerge struct {
	// Holder is who turned it on, whose merge it makes.
	Holder Principal
	// Method is how it merges; "" for the base's at that moment, as a merge asked of Cobranch without one.
	Method MergeMethod
	// Since is when its holder turned it on, or took it over.
	Since time.Time
	// Version names it as it is now, its ETag: a change names it to change it and no other. Versions never repeat,
	// across an auto-merge turned off and on again.
	Version int64
	// Queue is the branch's place in its base's merge queue while the base requires one and the branch stands Ready;
	// nil otherwise.
	Queue *QueuePlace
}

// QueuePlace is a branch's place in its base's merge queue: its Position, from 1, and, for the first branch, the
// candidate under test, nil until it is built.
type QueuePlace struct {
	Position  int
	Candidate *QueuedCandidate
}

// QueuedCandidate is the candidate the merge queue tests of its first branch: its number, its hidden branch, the
// commit, main's tip it holds, and since when it is tested.
type QueuedCandidate struct {
	Number int64
	Branch string
	Commit string
	Base   string
	Since  time.Time
}

// AutoMergeReason is why a branch's auto-merge went off.
type AutoMergeReason string

// The reasons an auto-merge goes off
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md, "What turns it off").
const (
	// AutoMergeMerged is auto-merge merging the branch, for its holder.
	AutoMergeMerged AutoMergeReason = "merged"
	// AutoMergeMergedByHand is someone merging the branch while auto-merge was on.
	AutoMergeMergedByHand AutoMergeReason = "merged_by_hand"
	// AutoMergeTurnedOff is someone holding repo.merge turning it off.
	AutoMergeTurnedOff AutoMergeReason = "turned_off"
	// AutoMergePushed is a push to the branch by someone who may not merge it: they don't ride on someone else's
	// say-so.
	AutoMergePushed AutoMergeReason = "pushed"
	// AutoMergeHolderCannotMerge is its holder no longer able to merge the branch when the merge came: without
	// repo.merge, suspended or gone; or its holder deleted, such as an API key or an agent.
	AutoMergeHolderCannotMerge AutoMergeReason = "holder_cannot_merge"
	// AutoMergeRefused is the merge refused for good, such as by a conflict, or a main whose new /cobranch.yaml
	// doesn't parse.
	AutoMergeRefused AutoMergeReason = "refused"
	// AutoMergeArchived is the branch archived.
	AutoMergeArchived AutoMergeReason = "archived"
	// AutoMergeEjected is the merge queue taking the branch out: a required annotation failed on its candidate, the
	// candidate took longer than the queue's timeout, or the branch conflicts with main.
	AutoMergeEjected AutoMergeReason = "ejected"
)

// AutoMergeEnded is why and when a branch's auto-merge last went off, until it is turned on again: who stopped it
// (who turned it off, pushed, merged or archived it, or the holder whose merge it couldn't make; nil once they are
// gone), the head a push moved the branch to or a merge took in, and the refusal or the reason for the holder.
type AutoMergeEnded struct {
	Reason  AutoMergeReason
	At      time.Time
	By      *Principal
	Head    string
	Message string
	// Candidate is the merge queue's candidate of the branch that landed or was ejected; nil when the merge queue built
	// none, such as for a conflict.
	Candidate *EndedCandidate
	// Annotation names the annotation main requires that failed on Candidate, for an ejection it caused; "" otherwise.
	Annotation string
}

// EndedCandidate is a merge queue's candidate whose test ended: its number and its commit.
type EndedCandidate struct {
	Number int64
	Commit string
}

// AutoMergeAction is what a change to a branch's auto-merge did, as event auto_merge.changed says.
type AutoMergeAction string

// The actions of event auto_merge.changed.
const (
	AutoMergeOn        AutoMergeAction = "on"
	AutoMergeTakenOver AutoMergeAction = "taken_over"
	AutoMergeOff       AutoMergeAction = "off"
)

// AnyAutoMerge is the version of a change to whatever auto-merge a branch has on.
const AnyAutoMerge int64 = -1

// ErrAutoMergeChanged answers a change to a branch's auto-merge that is at another version than the one it names, or
// is on while it names none; and refuses the merge of an auto-merge that went off, changed, or no longer waits at that
// head, or whose organization is being deleted, while the merge was built.
var ErrAutoMergeChanged = errors.New("the branch's auto-merge changed since it was read")

// ErrAutoMergeOff answers a read or a change of a branch's auto-merge that is off.
var ErrAutoMergeOff = errors.New("the branch's auto-merge is off")

// ErrAutoMergeHolderSuspended refuses the merge of an auto-merge whose holder was suspended while the merge was built.
var ErrAutoMergeHolderSuspended = errors.New("the auto-merge's holder is suspended")

// MergeDefault is the code of an auto-merge of the default branch, which merges into nothing.
const MergeDefault = "branch.default"

// AutoMergeStore keeps branches' auto-merges.
type AutoMergeStore interface {
	// AutoMergeOf reads the auto-merge of the repository's live branch of name: nil while it is off,
	// repos.ErrNotFound for no such branch.
	AutoMergeOf(ctx context.Context, repoID uuid.UUID, name string) (*AutoMerge, error)
	// EnableAutoMerge turns the auto-merge of the repository's live branch of name on for actor, by method, in a
	// transaction that names them: a new one while version is 0, or one at version (AnyAutoMerge for whichever is on)
	// that it makes theirs, by method.
	// It queues its merge at once when the branch is Ready, clears why it went off before and records event
	// auto_merge.changed, and answers it with the action it took: repos.ErrNotFound for no such branch,
	// ErrAutoMergeChanged when it is on for version 0, or at another version, or off, for any other.
	EnableAutoMerge(ctx context.Context, actor auth.Principal, repoID uuid.UUID, name string, version int64, method MergeMethod) (AutoMerge, AutoMergeAction, error)
	// DisableAutoMerge turns the auto-merge of the repository's live branch of name off for actor while it is at
	// version (AnyAutoMerge for any), in a transaction that names them, says it was turned off and records event
	// auto_merge.changed: repos.ErrNotFound for no such branch, ErrAutoMergeOff when it is off, ErrAutoMergeChanged
	// when it is at another version.
	DisableAutoMerge(ctx context.Context, actor, repoID uuid.UUID, name string, version int64) error
	// AutoMergeQueue is the queue of the merges that branches' auto-merges wait to make.
	AutoMergeQueue
}

// AutoMergeOf reads the auto-merge of one of the repository's live branches; it takes repo.read. ErrAutoMergeOff while
// it is off, and for a visitor, who reads no auto-merge.
func (s *Service) AutoMergeOf(ctx context.Context, v Viewer, repoID uuid.UUID, name string) (AutoMerge, error) {
	ctx, span := tracer.Start(ctx, "code.Service.AutoMergeOf")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return AutoMerge{}, recordFailure(span, "reading the branch's auto-merge", err)
	}
	if visiting {
		return AutoMerge{}, ErrAutoMergeOff
	}
	am, err := s.store.AutoMergeOf(ctx, repoID, name)
	switch {
	case err != nil:
		return AutoMerge{}, recordFailure(span, "reading the branch's auto-merge", err)
	case am == nil:
		return AutoMerge{}, ErrAutoMergeOff
	}
	return *am, nil
}

// EnableAutoMerge turns on the auto-merge of one of the repository's live branches for v, by method ("" for the
// base's at merge time): a new one for version 0, or one at version (AnyAutoMerge for whichever is on) that v takes
// over or changes the method of; it
// takes repo.merge. The default branch, and a branch with nothing to merge, are a *MergeError; a merge commit where
// main requires linear history an *orgs.ValidationError. A branch that is Ready already merges at once.
func (s *Service) EnableAutoMerge(ctx context.Context, v Viewer, repoID uuid.UUID, name string, version int64, method MergeMethod) (AutoMerge, AutoMergeAction, error) {
	ctx, span := tracer.Start(ctx, "code.Service.EnableAutoMerge")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name),
		attribute.String("cobranch.merge.method", string(method)))
	if err := s.requireMerge(ctx, v, repoID); err != nil {
		return AutoMerge{}, "", recordFailure(span, "turning auto-merge on", err)
	}
	if err := validateMerge(MergeInput{Method: method}); err != nil {
		return AutoMerge{}, "", err
	}
	b, err := s.store.Branch(ctx, repoID, name)
	if err != nil {
		return AutoMerge{}, "", recordFailure(span, "turning auto-merge on", err)
	}
	base, err := baseRequirements(ctx, s.store, repoID, b)
	if err != nil {
		return AutoMerge{}, "", recordFailure(span, "turning auto-merge on", err)
	}
	if err := autoMergeable(b, method, base); err != nil {
		return AutoMerge{}, "", err
	}
	am, action, err := s.store.EnableAutoMerge(ctx, v.Principal, repoID, name, version, method)
	if errors.Is(err, ErrAutoMergeChanged) {
		return AutoMerge{}, "", fmt.Errorf("turning auto-merge on: %w", err)
	}
	return am, action, recordFailure(span, "turning auto-merge on", err)
}

// DisableAutoMerge turns off the auto-merge of one of the repository's live branches for v while it is at version
// (AnyAutoMerge for any); it takes repo.merge, whoever turned it on.
func (s *Service) DisableAutoMerge(ctx context.Context, v Viewer, repoID uuid.UUID, name string, version int64) error {
	ctx, span := tracer.Start(ctx, "code.Service.DisableAutoMerge")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	if err := s.requireMerge(ctx, v, repoID); err != nil {
		return recordFailure(span, "turning auto-merge off", err)
	}
	err := s.store.DisableAutoMerge(ctx, v.ID, repoID, name, version)
	if errors.Is(err, ErrAutoMergeChanged) || errors.Is(err, ErrAutoMergeOff) {
		return fmt.Errorf("turning auto-merge off: %w", err)
	}
	return recordFailure(span, "turning auto-merge off", err)
}

// requireMerge checks that v may merge the repository's branches, or answers repos.ErrNotFound without repo.read and
// auth.ErrForbidden without repo.merge.
func (s *Service) requireMerge(ctx context.Context, v Viewer, repoID uuid.UUID) error {
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return err
	}
	if !slices.Contains(permissions, repos.PermMerge) {
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermMerge)
	}
	return nil
}

// autoMergeable refuses an auto-merge of b by method into b's base, which requires base: of the default branch, of a
// branch with nothing to merge, by merge commit where linear history allows only a fast-forward, and by fast-forward
// where the merge queue lands only merge commits.
func autoMergeable(b Branch, method MergeMethod, base git.Requirements) error {
	switch {
	case b.Base == "":
		return &MergeError{Code: MergeDefault, Message: b.Name + " merges into no branch"}
	case b.Status == StatusEmpty || b.Status == StatusMerged || (b.Facts != nil && b.Facts.Ahead == 0):
		return &MergeError{Code: MergeNothing, Message: b.Name + " has no commits " + b.Base + " lacks"}
	case base.MergeQueue != nil && method == MethodFastForward:
		return &orgs.ValidationError{Field: "method", Code: "method.invalid",
			Message: b.Base + " merges through its merge queue, which lands merge commits: merge by merge"}
	}
	_, err := mergeRequest(b, MergeInput{Method: method}, base.LinearHistory, true)
	var refused *MergeError
	if errors.As(err, &refused) {
		return nil // what stops a merge now, such as being behind, may not stop it once the branch is Ready
	}
	return err
}
