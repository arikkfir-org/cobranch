// Package reviewer fits the agent harness to review tasks, those of the agents that reviewers name
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "A review"). Before the
// model is asked, it reads the reviewers of the repository's pushes that name the task's agent and take its branch, and
// the branch's diff, through Cobranch's API, as the task's own token; it reviews a change it may not read itself, with a
// neutral review that says why, and otherwise gives the model Cobranch's review instructions before the agent's own,
// its reviewers' after them, and two tools: one reads the diff, the other submits the one review a task writes. A task
// whose agent opened threads on the branch before gets two more, which read those threads and settle them: it resolves
// what the new commit fixed or answered, leaves open what still stands, and opens again what came back.
package reviewer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/harness"
	"cobranch.dev/internal/services/reviewers"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/reviewer")

// Timeout is the longest a review task runs from its start, after which it fails and leaves no review.
const Timeout = 30 * time.Minute

var (
	// ErrNotFound is what API answers for a branch, file or directory that isn't there.
	ErrNotFound = errors.New("not found")
	// ErrForbidden is what API answers when the token may not read what it asked for.
	ErrForbidden = errors.New("forbidden")
)

// API is Cobranch's API as a review task's token reaches it.
type API interface {
	// BranchDiff answers the branch's change as a request to merge into its base.
	BranchDiff(ctx context.Context, org, repo, branch string) (code.Diff, error)
	// File answers the file at path of the commit ref names.
	File(ctx context.Context, org, repo, ref, path string) (code.File, error)
	// Tree answers the directory at path of the commit ref names; "" for the root.
	Tree(ctx context.Context, org, repo, ref, path string) (code.Tree, error)
	// Permissions answers the permissions the token holds on the repository; ErrNotFound when it may not read it.
	Permissions(ctx context.Context, org, repo string) ([]string, error)
	// RepositoryReviewers answers every reviewer of the repository's pushes, of both levels; ErrForbidden when the token
	// may not read the repository of its own.
	RepositoryReviewers(ctx context.Context, org, repo string) ([]reviewers.RepositoryReviewer, error)
	// Reviews answers every review of the commit, in the order they were submitted.
	Reviews(ctx context.Context, org, repo, sha string) ([]code.Review, error)
	// SubmitReview submits the token's review of the commit.
	SubmitReview(ctx context.Context, org, repo, sha string, in code.ReviewInput) (code.Review, error)
	// BranchThreads answers every thread of the branch's chat, newest first, with its messages.
	BranchThreads(ctx context.Context, org, repo, branch string) ([]chats.Thread, error)
	// Reply posts message id to one of the branch's threads as the token; posting it again changes nothing.
	Reply(ctx context.Context, org, repo, branch string, thread, id uuid.UUID, body string) error
	// Resolve resolves one of the branch's threads as the token, or opens it again.
	Resolve(ctx context.Context, org, repo, branch string, thread uuid.UUID, resolved bool) error
}

// Reviewer prepares review tasks: the harness's Kind for agents.KindReview.
type Reviewer struct {
	api API
}

var _ harness.Kind = (*Reviewer)(nil)

// New returns a Reviewer that reads and reviews through api.
func New(api API) *Reviewer {
	return &Reviewer{api: api}
}

// Prepare readies the review task w (harness.Kind): it ends one whose agent may not read the repository or review
// there, one that already submitted its review, one whose branch is gone or moved on, one that no reviewer takes any
// more, and one whose change it may not read, with a neutral review; and gives any other the instructions, the tools
// and the timeout.
func (r *Reviewer) Prepare(ctx context.Context, w agents.Work) (harness.Kit, error) {
	t := w.Task
	ctx, span := tracer.Start(ctx, "reviewer.Reviewer.Prepare", trace.WithAttributes(attribute.String("cobranch.org.slug", w.OrgSlug),
		attribute.Int64("cobranch.task.number", t.Number), attribute.String("cobranch.repository.slug", t.RepoSlug),
		attribute.String("cobranch.branch", t.Branch), attribute.String("cobranch.commit", t.SHA)))
	defer span.End()
	if t.RepoSlug == "" || t.Branch == "" || t.SHA == "" {
		return ending(agents.TaskFailed, "The review task names no repository, branch and commit to review."), nil
	}
	rv := &review{api: r.api, org: w.OrgSlug, task: t}
	if endKit, err := rv.permitted(ctx); err != nil || endKit != nil {
		return orEnd(endKit), recordFailure(span, err)
	}
	list, endKit, err := rv.reviewers(ctx)
	if err != nil || endKit != nil {
		return orEnd(endKit), recordFailure(span, err)
	}
	if submittedReview, err := rv.submitted(ctx); err != nil || submittedReview != nil {
		return reviewed(submittedReview), recordFailure(span, err)
	}
	d, endKit, err := rv.change(ctx)
	if err != nil || endKit != nil {
		return orEnd(endKit), recordFailure(span, err)
	}
	joined, endKit := rv.rules(list, changedPaths(d))
	if endKit != nil {
		return *endKit, nil
	}
	if endKit, err = rv.read(ctx, d, joined); err != nil || endKit != nil {
		return orEnd(endKit), recordFailure(span, err)
	}
	if err = rv.own(ctx); err != nil {
		return harness.Kit{}, recordFailure(span, err)
	}
	instructions, err := rv.instructions(ctx, joined)
	if err != nil {
		return harness.Kit{}, recordFailure(span, err)
	}
	tools := []harness.Tool{readDiff{rv}, submitReview{rv}}
	if len(rv.threads) > 0 {
		tools = append(tools, readThreads{rv}, settleThread{rv})
	}
	return harness.Kit{Tools: tools, Lead: rv.lead(), Instructions: instructions, Unfinished: rv.unfinished, Timeout: Timeout, Quiet: true,
		MayCall: mayCall}, nil
}

// Comments are the MCP server's tools that change something and that a review may call: they comment and reply, and
// resolve the threads its agent opened. It submits its review with its own tool.
var Comments = []string{"start_branch_thread", "post_branch_message", "resolve_branch_thread", "start_archived_branch_thread",
	"post_archived_branch_message", "resolve_archived_branch_thread", "start_issue_thread", "post_issue_message", "resolve_issue_thread"}

// mayCall reports whether a review may call t, as its token does (auth.RefuseReviews): one that only reads, or
// one of Comments.
func mayCall(t harness.ServerTool) bool {
	return t.ReadOnly || slices.Contains(Comments, t.Name)
}

// review is the review task the harness works: its organization and task, and once read, the change it reviews, with
// how many of its files the reviewers' paths leave out and how many it leaves out as generated, and the threads its
// agent opened on the branch before, with those the task settled.
type review struct {
	api                API
	org                string
	task               agents.Task
	diff               code.Diff
	ignoredFileCount   int
	generatedFileCount int
	threads            []chats.Thread
	settled            map[uuid.UUID]bool
}

// submitted answers the review the task submitted, nil before it did: the reviewer's latest of the commit since the
// task was created. A task that a newer one supersedes is cancelled in the transaction that creates the newer, and an
// ended task's token is refused, so no other task's review falls in that time.
func (rv *review) submitted(ctx context.Context) (*code.Review, error) {
	reviews, err := rv.api.Reviews(ctx, rv.org, rv.task.RepoSlug, rv.task.SHA)
	if err != nil {
		return nil, fmt.Errorf("reading the commit's reviews: %w", err)
	}
	for i := len(reviews) - 1; i >= 0; i-- {
		if r := reviews[i]; r.Reviewer != nil && r.Reviewer.ID == rv.task.Agent.ID && !r.SubmittedAt.Before(rv.task.CreatedAt) {
			return &r, nil
		}
	}
	return nil, nil
}

// unfinished says what the task has left to do before it may succeed: submit its review (harness.Kit).
func (rv *review) unfinished(ctx context.Context) (string, error) {
	submittedReview, err := rv.submitted(ctx)
	if err != nil || submittedReview != nil {
		return "", err
	}
	return "submit your review of " + short(rv.task.SHA) + " with " + submitName + " first", nil
}

// reviewed is the kit of a task that already submitted done; an empty one for nil.
func reviewed(submittedReview *code.Review) harness.Kit {
	if submittedReview == nil {
		return harness.Kit{}
	}
	return ending(agents.TaskSucceeded, "Reviewed "+short(submittedReview.SHA)+": "+string(submittedReview.State)+".")
}

// ending is the kit of a task that ends as state says, for why: its summary when it succeeds, its reason otherwise.
func ending(state agents.TaskState, why string) harness.Kit {
	change := agents.StateChange{State: state, Summary: why}
	if state != agents.TaskSucceeded {
		change = agents.StateChange{State: state, Reason: cut(why, agents.MaxReason)}
	}
	return harness.Kit{End: &change}
}

// orEnd is end, or an empty kit for nil.
func orEnd(endKit *harness.Kit) harness.Kit {
	if endKit == nil {
		return harness.Kit{}
	}
	return *endKit
}

// short is a commit's name as a reader recognizes it: its first 12 characters.
func short(sha string) string {
	return sha[:min(len(sha), 12)]
}

// cut answers at most the first n characters of s.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// recordFailure records err, if any, on span, and returns it.
func recordFailure(span trace.Span, err error) error {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}
