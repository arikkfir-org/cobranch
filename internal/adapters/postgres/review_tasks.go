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
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/reviewers"
)

// The review tasks of the agents that reviewers name: one for each agent reviewing each branch head a push brings, in
// the push worker's transaction, and another whenever a member asks one of them
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "A review").

// outsideReason is why the review of a head pushed from outside the organization waits.
const outsideReason = "Pushed from outside the organization: a member starts its review."

// repositoryReviewers are every reviewer of a repository's pushes, as reviewers.Assemble lists them, and the
// repository's organization.
type repositoryReviewers struct {
	orgID uuid.UUID
	list  []reviewers.RepositoryReviewer
}

// reviewersOf reads every reviewer of the repository's pushes: its organization's whose repositories take it, then
// those its main /cobranch.yaml declares, each with the agent of its username.
func reviewersOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID) (repositoryReviewers, error) {
	repo, err := q.RepositoryByID(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return repositoryReviewers{}, repos.ErrNotFound
	}
	if err != nil {
		return repositoryReviewers{}, fmt.Errorf("reading repository %s: %w", repoID, err)
	}
	rows, err := q.OrgReviewers(ctx, repo.OrgID)
	if err != nil {
		return repositoryReviewers{}, fmt.Errorf("listing the organization's reviewers: %w", err)
	}
	orgList := make([]reviewers.Reviewer, 0, len(rows))
	for _, r := range rows {
		orgList = append(orgList, orgReviewerOf(queries.OrgReviewerRow(r)))
	}
	main, err := mainSettings(ctx, q, repoID)
	if err != nil {
		return repositoryReviewers{}, err
	}
	found, err := agentsNamed(ctx, q, repoID, reviewers.DeclaredNames(main.Reviewers))
	if err != nil {
		return repositoryReviewers{}, err
	}
	return repositoryReviewers{orgID: repo.OrgID, list: reviewers.Assemble(repo.Slug, orgList, main.Reviewers, found)}, nil
}

// agentsNamed finds the agents of usernames, lower-case, by username: the organization's own, and the repository's own
// unless it is retired. Nothing for no usernames.
func agentsNamed(ctx context.Context, q *queries.Queries, repoID uuid.UUID, usernames []string) (map[string]agents.Principal, error) {
	if len(usernames) == 0 {
		return nil, nil
	}
	rows, err := q.ReviewerAgentsNamed(ctx, repoID, usernames)
	if err != nil {
		return nil, fmt.Errorf("finding the agents of usernames %v: %w", usernames, err)
	}
	out := make(map[string]agents.Principal, len(rows))
	for _, r := range rows {
		out[r.Key] = agents.Principal{ID: r.PrincipalID, DisplayName: r.Name, Username: r.Key}
	}
	return out, nil
}

// queueReviews is the push worker's step for reviews: it cancels the repository's open review tasks whose branch the
// push deleted or moved on from, then queues, for the head of each branch but the default that the push created or
// moved and still names, the review of each agent that a reviewer taking it names. An agent that has a review task for
// the head already, open or ended with its review, gets no other.
func queueReviews(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	if err := cancelStaleReviews(ctx, q, push.RepoID); err != nil {
		return err
	}
	var updates []refUpdateJSON
	if err := json.Unmarshal(push.RefUpdates, &updates); err != nil {
		return fmt.Errorf("reading the push's ref updates: %w", err)
	}
	var list *repositoryReviewers
	for _, u := range updates {
		name, isBranch := git.Branch(u.Name)
		if !isBranch || u.New == git.ZeroSHA || name == git.DefaultBranch || git.Hidden(name) {
			continue
		}
		branch, err := q.ReviewedBranch(ctx, push.RepoID, name)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading branch %s: %w", name, err)
		}
		if branch.Head != u.New {
			continue // a later push moved it on, and queues the reviews of where it is
		}
		if list == nil {
			found, err := reviewersOf(ctx, q, push.RepoID)
			if err != nil {
				return err
			}
			list = &found
		}
		if err := queuePushReviews(ctx, q, *list, push, name, branch); err != nil {
			return err
		}
	}
	return nil
}

// queuePushReviews queues the review of the branch's head by each agent that a reviewer of list taking it names, but
// those that have one, each waiting for a member when the push came from outside the organization.
func queuePushReviews(ctx context.Context, q *queries.Queries, list repositoryReviewers, push queries.ClaimPushRow, name string,
	branch queries.ReviewedBranchRow) error {
	taking := reviewers.Taking(list.list, name, branch.ChangedPaths)
	if len(taking) == 0 {
		return nil
	}
	var pusher uuid.UUID
	if push.PusherID != nil {
		pusher = *push.PusherID
	}
	wait, err := waitsForMember(ctx, q, push.RepoID, pusher)
	if err != nil {
		return err
	}
	for _, g := range taking {
		reviewed, err := q.HasReview(ctx, &branch.ID, &branch.Head, g.Agent.ID)
		if err != nil {
			return fmt.Errorf("looking for %s's review of branch %s at %s: %w", g.Agent.DisplayName, name, branch.Head, err)
		}
		if reviewed {
			continue
		}
		if _, err := insertReview(ctx, q, g.Agent.ID, reviewTask(list.orgID, push.RepoID, name, branch, g.Agent), wait); err != nil {
			return err
		}
	}
	return nil
}

// reviewTask is the agent's review task of the branch's head, assigned by the agent itself, so that it runs on its own
// grants.
func reviewTask(orgID, repoID uuid.UUID, name string, branch queries.ReviewedBranchRow, agent agents.Principal) agents.Task {
	return agents.Task{ID: uuid.Must(uuid.NewV7()), OrgID: orgID, Agent: agent, AssignedBy: &agents.Principal{ID: agent.ID},
		Kind: agents.KindReview, Title: code.ReviewTitle(name, branch.Head), Instructions: code.ReviewInstructions(name, branch.Head),
		RepoID: repoID, BranchID: branch.ID, SHA: branch.Head}
}

// cancelStaleReviews cancels the repository's open review tasks whose branch was archived or moved on from their head,
// each recorded as its agent's own doing, as Cobranch's changes to its tasks are.
func cancelStaleReviews(ctx context.Context, q *queries.Queries, repoID uuid.UUID) error {
	rows, err := q.CancelStaleReviews(ctx, &repoID)
	if err != nil {
		return fmt.Errorf("cancelling the reviews of heads the branches moved on from: %w", err)
	}
	for _, t := range rows {
		if err := orgEvent(ctx, q, &t.OrgID, t.AgentID, "task.cancelled", t.ID, map[string]any{"number": t.Number}); err != nil {
			return err
		}
	}
	return nil
}

// insertReview numbers the review task t in its organization and records it for actor, Queued, or Waiting for a
// member when wait is true, and answers it.
func insertReview(ctx context.Context, q *queries.Queries, actor uuid.UUID, t agents.Task, wait bool) (code.ReviewTask, error) {
	number, err := q.NextTaskNumber(ctx, t.OrgID)
	if err != nil {
		return code.ReviewTask{}, fmt.Errorf("numbering the review: %w", err)
	}
	if err := q.InsertTask(ctx, queries.InsertTaskParams{ID: t.ID, OrgID: t.OrgID, Number: number, AgentID: t.Agent.ID, Kind: t.Kind,
		AssignedBy: &t.AssignedBy.ID, Title: t.Title, Instructions: t.Instructions, RepoID: &t.RepoID, BranchID: &t.BranchID,
		Sha: &t.SHA}); err != nil {
		return code.ReviewTask{}, fmt.Errorf("recording the review: %w", err)
	}
	out := code.ReviewTask{Agent: code.Principal{ID: t.Agent.ID, DisplayName: t.Agent.DisplayName, Username: t.Agent.Username},
		TaskNumber: number, State: code.ReviewQueued}
	if wait {
		if err := q.HoldTask(ctx, outsideReason, t.ID); err != nil {
			return code.ReviewTask{}, fmt.Errorf("holding the review for a member: %w", err)
		}
		out.State, out.Reason = code.ReviewWaiting, outsideReason
	}
	details := map[string]any{"number": number, "agent": t.Agent.ID, "kind": t.Kind}
	if err := orgEvent(ctx, q, &t.OrgID, actor, "task.assigned", t.ID, details); err != nil {
		return code.ReviewTask{}, err
	}
	return out, nil
}

// RequestReview has the agent of the name review the branch's head again for actor, under the repository's run lock,
// as the push worker queues reviews: it cancels the agent's open review tasks of the branch, in actor's name, and
// queues one that starts at once, even for a head pushed from outside the organization; then it works out the status
// of the branches at the head again. Of the agents that reviewers taking the head name, the first of the name in any
// case answers, or without a name the only one; code.ErrReviewOff when none has it but the repository's or its
// organization's agent of the name, as for the default branch, whose pushes nobody reviews, code.ErrNoReviewAgent
// without one, and code.ErrSeveralReviewAgents without a name for more than one (code.Store).
func (s *CodeStore) RequestReview(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, branch, agent string) (code.ReviewTask, error) {
	var out code.ReviewTask
	err := s.db.Of(Repositories, repoID).Transact(ctx, "requesting a review", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockRunQueue(ctx, repoID); err != nil {
			return fmt.Errorf("locking the repository's runs: %w", err)
		}
		live, err := liveRepository(ctx, q, repoID)
		if err != nil {
			return err
		}
		if !live {
			return repos.ErrNotFound
		}
		row, err := q.ReviewedBranch(ctx, repoID, branch)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("reading branch %s: %w", branch, err)
		}
		list, err := reviewersOf(ctx, q, repoID)
		if err != nil {
			return err
		}
		var taking []reviewers.Reviewing
		if branch != git.DefaultBranch {
			taking = reviewers.Taking(list.list, branch, row.ChangedPaths)
		}
		reviewing, err := reviewingAgent(ctx, q, repoID, taking, agent)
		if err != nil {
			return err
		}
		if err := cancelAgentReviews(ctx, q, actor, row.ID, reviewing); err != nil {
			return err
		}
		if out, err = insertReview(ctx, q, actor, reviewTask(list.orgID, repoID, branch, row, reviewing), false); err != nil {
			return err
		}
		return restatusAt(ctx, q, repoID, row.Head)
	})
	return out, err
}

// reviewingAgent finds the agent of the username among those reviewing a head (taking), or without one the only one:
// code.ErrNoReviewAgent when no agent of the repository's or its organization's holds the username, code.ErrReviewOff
// when the agent doesn't review the head, or none does, and code.ErrSeveralReviewAgents without a username for more
// than one.
func reviewingAgent(ctx context.Context, q *queries.Queries, repoID uuid.UUID, taking []reviewers.Reviewing, username string) (agents.Principal, error) {
	if username == "" {
		return onlyReviewingAgent(taking)
	}
	found, err := agentsNamed(ctx, q, repoID, reviewers.Names(username))
	if err != nil {
		return agents.Principal{}, err
	}
	agent, ok := found[strings.ToLower(username)]
	if !ok {
		return agents.Principal{}, code.ErrNoReviewAgent
	}
	at := slices.IndexFunc(taking, func(g reviewers.Reviewing) bool { return g.Agent.ID == agent.ID })
	if at < 0 {
		return agents.Principal{}, code.ErrReviewOff
	}
	return taking[at].Agent, nil
}

// onlyReviewingAgent is the one agent reviewing a head (taking, one per agent): code.ErrReviewOff when none reviews
// it, and code.ErrSeveralReviewAgents for more than one.
func onlyReviewingAgent(taking []reviewers.Reviewing) (agents.Principal, error) {
	switch len(taking) {
	case 0:
		return agents.Principal{}, code.ErrReviewOff
	case 1:
		return taking[0].Agent, nil
	default:
		return agents.Principal{}, code.ErrSeveralReviewAgents
	}
}

// cancelAgentReviews cancels the agent's open review tasks of the branch, in actor's name.
func cancelAgentReviews(ctx context.Context, q *queries.Queries, actor, branchID uuid.UUID, agent agents.Principal) error {
	rows, err := q.CancelAgentReviews(ctx, queries.CancelAgentReviewsParams{CancelledBy: &actor, Reason: "Another review was asked for.",
		BranchID: &branchID, AgentID: agent.ID})
	if err != nil {
		return fmt.Errorf("cancelling %s's open reviews of the branch: %w", agent.DisplayName, err)
	}
	for _, t := range rows {
		if err := orgEvent(ctx, q, &t.OrgID, actor, "task.cancelled", t.ID, map[string]any{"number": t.Number}); err != nil {
			return err
		}
	}
	return nil
}

// restatusReviewed works out again the status of the branches at the head a review task reviews, as the task moves:
// nothing for a task of another kind.
func restatusReviewed(ctx context.Context, q *queries.Queries, kind string, repoID *uuid.UUID, sha *string) error {
	if kind != string(agents.KindReview) || repoID == nil || sha == nil {
		return nil
	}
	return restatusAt(ctx, q, *repoID, *sha)
}
