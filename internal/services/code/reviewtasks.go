package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// The review tasks of the agents that review a branch's head: one per agent that a reviewer whose patterns take the
// head names (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "A review").
var (
	// ErrNoReviewAgent is a request for a review by a name that no agent of the repository's or its organization's has.
	ErrNoReviewAgent = errors.New("no agent of the repository's or its organization's has that name")
	// ErrReviewOff is a request for a review by an agent none of whose reviewers takes the branch's head, or, without a
	// name, of a head that no agent reviews.
	ErrReviewOff = errors.New("none of the agent's reviewers takes this branch's head")
	// ErrSeveralReviewAgents is a request for a review without a name, of a head that more than one agent reviews.
	ErrSeveralReviewAgents = errors.New("several agents review this branch's head: name one")
)

// ReviewTaskState is where an agent's review task for a branch head stands: an agent task's state.
type ReviewTaskState string

// The states of a review task.
const (
	// ReviewWaiting waits for a member to start it: its head was pushed from outside the organization.
	ReviewWaiting ReviewTaskState = "waiting"
	// ReviewQueued waits for the controller to run it.
	ReviewQueued ReviewTaskState = "queued"
	// ReviewRunning is the agent at work.
	ReviewRunning ReviewTaskState = "running"
	// ReviewSucceeded ended with the agent's review submitted.
	ReviewSucceeded ReviewTaskState = "succeeded"
	// ReviewFailed ended without a review, for its Reason.
	ReviewFailed ReviewTaskState = "failed"
	// ReviewCancelled ended without a review: a newer push, the branch's deletion or a request for another review
	// superseded it, or someone cancelled it.
	ReviewCancelled ReviewTaskState = "cancelled"
)

// Open reports whether a review task in this state hasn't ended.
func (s ReviewTaskState) Open() bool {
	return s == ReviewWaiting || s == ReviewQueued || s == ReviewRunning
}

// ReviewTask is an agent's latest review task for a branch's head: the agent, the task's number among its
// organization's tasks, its state and why it is there, for one that waits or ended without a review.
type ReviewTask struct {
	Agent      Principal
	TaskNumber int64
	State      ReviewTaskState
	Reason     string
}

// SortReviewTasks orders tasks by their agents' names, as a branch lists them.
func SortReviewTasks(tasks []ReviewTask) {
	slices.SortFunc(tasks, func(a, b ReviewTask) int {
		return strings.Compare(strings.ToLower(a.Agent.DisplayName), strings.ToLower(b.Agent.DisplayName))
	})
}

// ReviewInstructions is what a review task asks of its agent, beside Cobranch's review instructions and the agent's
// own.
func ReviewInstructions(branch, sha string) string {
	return fmt.Sprintf("Review the changes of branch %s at commit %s against %s, and submit one review of that commit.",
		branch, sha, git.DefaultBranch)
}

// ReviewTitle is a review task's title: the branch and its head, within the 200 characters a title holds.
func ReviewTitle(branch, sha string) string {
	title := "Review " + branch + " at " + sha[:min(len(sha), 12)]
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:197]) + "..."
	}
	return title
}

// RequestReview has the agent of the name, the repository's own or else its organization's, review the branch's head
// again, for v, who holds repo.push on the repository; without a name, the only agent reviewing the head, as the AI
// reviewer did before reviewers named agents. It supersedes the agent's open review task of the branch, and starts one
// even for a head pushed from outside the organization. It answers the new task; ErrNoReviewAgent without the agent,
// ErrReviewOff when none of its reviewers takes the branch's head, ErrSeveralReviewAgents without a name for a head
// that more than one agent reviews, and repos.ErrNotFound without the branch.
func (s *Service) RequestReview(ctx context.Context, v Viewer, repoID uuid.UUID, branch, agent string) (ReviewTask, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RequestReview")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", branch),
		attribute.String("cobranch.agent.name", agent))
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return ReviewTask{}, recordFailure(span, "requesting a review", err)
	}
	if !slices.Contains(permissions, repos.PermPush) {
		return ReviewTask{}, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermPush)
	}
	t, err := s.store.RequestReview(ctx, v.ID, repoID, branch, strings.TrimSpace(agent))
	if err != nil {
		return ReviewTask{}, recordFailure(span, "requesting a review", err)
	}
	return t, nil
}
