package issues

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// Stage is how far a branch linked to an issue got. The issue is as far as its least advanced branch
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Branches drive the
// status").
type Stage string

// The five stages.
const (
	// StageActive is a live branch that isn't merged. It may have no commits of its own yet.
	StageActive Stage = "active"
	// StageReviewed is a live branch that got a review since its last merge. A job's review doesn't count, and neither
	// does one by its head's author or pusher.
	StageReviewed Stage = "reviewed"
	// StageMerged is a branch merged into main.
	StageMerged Stage = "merged"
	// StageDelivered is a merged branch whose merge every environment that follows main holds.
	StageDelivered Stage = "delivered"
	// StageAbandoned is a branch archived without a merge.
	StageAbandoned Stage = "abandoned"
)

// stageOrder ranks the stages that hold an issue back, the least advanced first. Abandoned holds none back.
var stageOrder = []Stage{StageActive, StageReviewed, StageMerged, StageDelivered}

// BranchFacts are what a branch's stage follows from.
type BranchFacts struct {
	// Archived is whether the branch is archived.
	Archived bool
	// Head is the commit the branch is at, or was at when it was archived.
	Head string
	// MergedHead is the head its last merge into main merged; empty when it never merged.
	MergedHead string
	// Reviewed is whether a review that counts reached it since its last merge.
	Reviewed bool
	// Delivered is whether every environment that follows main holds its last merge.
	Delivered bool
}

// StageOf is the stage of a branch. A merge is never lost: a merged branch that got new commits and was then archived
// is Merged or Delivered again, since only the new commits were dropped. A merged branch with new commits is Active
// until they get a review.
func StageOf(f BranchFacts) Stage {
	merged := f.MergedHead != "" && (f.Archived || f.Head == f.MergedHead)
	switch {
	case merged && f.Delivered:
		return StageDelivered
	case merged:
		return StageMerged
	case f.Archived:
		return StageAbandoned
	case f.Reviewed:
		return StageReviewed
	}
	return StageActive
}

// StatusOrigin says who set an issue's status last: a person by hand, or its branches. An epic has issues in place of
// branches.
type StatusOrigin string

// Who sets a status.
const (
	StatusOriginHand     StatusOrigin = "hand"
	StatusOriginBranches StatusOrigin = "branches"
	StatusOriginIssues   StatusOrigin = "issues"
)

// FollowedBranch is a branch linked to an issue as the issue follows it: its verb and its stage.
type FollowedBranch struct {
	Verb  Verb
	Stage Stage
}

// Follow is the status that an issue takes from the branches linked to it. status is the issue's status now, and
// origin says who set it. Some statuses stay: Duplicate, Canceled set by a person, and any status of an issue with no
// branch. When every branch is Abandoned, the issue is Canceled. Otherwise the least advanced of the other branches
// decides. Active gives In progress, and Reviewed gives In review. Merged gives Merged, and Delivered gives Delivered,
// but only when one of those branches fixes the issue. Part-of branches alone leave it In progress, since more work is
// to come. Cobranch calls Follow only when a linked branch changes stage or a link changes, so a status set by hand
// holds until then.
func Follow(status Status, origin StatusOrigin, branches []FollowedBranch) Status {
	if status == StatusDuplicate || (status == StatusCanceled && origin == StatusOriginHand) || len(branches) == 0 {
		return status
	}
	left := slices.DeleteFunc(slices.Clone(branches), func(b FollowedBranch) bool { return !slices.Contains(stageOrder, b.Stage) })
	if len(left) == 0 {
		return StatusCanceled
	}
	least := slices.MinFunc(left, func(a, b FollowedBranch) int {
		return slices.Index(stageOrder, a.Stage) - slices.Index(stageOrder, b.Stage)
	}).Stage
	switch {
	case least == StageActive:
		return StatusInProgress
	case least == StageReviewed:
		return StatusInReview
	case !slices.ContainsFunc(left, func(b FollowedBranch) bool { return b.Verb == VerbFixes }):
		return StatusInProgress
	case least == StageDelivered:
		return StatusDelivered
	}
	return StatusMerged
}

// CauseEvent is what happened to a branch that moved its issue: a link added, removed or given another verb, or a
// change of the branch's stage. Or it is what happened to an issue that moved its epic.
type CauseEvent string

// What moves an issue.
const (
	BranchLinked      CauseEvent = "linked"
	BranchUnlinked    CauseEvent = "unlinked"
	BranchVerbChanged CauseEvent = "verb_changed"
	// BranchPushed is a merged branch that got new commits.
	BranchPushed    CauseEvent = "pushed"
	BranchReviewed  CauseEvent = "reviewed"
	BranchMerged    CauseEvent = "merged"
	BranchDelivered CauseEvent = "delivered"
	BranchArchived  CauseEvent = "archived"
	BranchRestored  CauseEvent = "restored"
	// The rest move an epic: an issue that joined it or left it, was deleted, or changed status.
	IssueJoined        CauseEvent = "joined"
	IssueLeft          CauseEvent = "left"
	IssueDeleted       CauseEvent = "deleted"
	IssueStatusChanged CauseEvent = "status_changed"
)

// EventCause is the branch behind an issue.changed that the branches made, and what happened to it. Its repository's
// slug and its name are blank for a viewer who doesn't read the repository. Behind one that an epic's issues made, it
// is an issue instead.
type EventCause struct {
	RepositoryID   uuid.UUID
	RepositorySlug string
	Branch         string
	// Issue is the issue behind an epic's move; nil for a branch, and for a viewer who doesn't read the issue.
	Issue *RelatedIssue
	Event CauseEvent
}

// DeliverMerges records the merges that every environment of main holds, where no delivery recorded them, and moves
// their issues. It looks in every organization, and answers how many branches it delivered. It is Cobranch's own work,
// so it checks no permission. The hourly maintenance run calls it, because the transaction that records a delivery
// can fail.
func (s *Service) DeliverMerges(ctx context.Context) (int, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.DeliverMerges")
	defer span.End()
	deliveredCount, err := s.store.DeliverMerges(ctx)
	span.SetAttributes(attribute.Int("cobranch.issues.delivered_branches", deliveredCount))
	return deliveredCount, recordFailure(span, "delivering the merges that wait", err)
}
