-- ReviewedBranch finds a repository's live branch of a name, its head, and the paths its change against main touches
-- there, null when they aren't known.
-- name: ReviewedBranch :one
SELECT id, head, changed_paths FROM branches WHERE repo_id = $1 AND name = $2 AND archived_at IS NULL;

-- HasReview reports whether an agent has a review task for a branch's head that is still open or ended with its
-- review.
-- name: HasReview :one
SELECT EXISTS (SELECT 1 FROM agent_tasks WHERE branch_id = @branch_id AND sha = @sha AND agent_id = @agent_id AND kind = 'review'
    AND state IN ('queued', 'running', 'waiting', 'succeeded'))::boolean;

-- CancelStaleReviews cancels a repository's open review tasks whose branch was archived or moved on from their head,
-- saying which, and answers them.
-- name: CancelStaleReviews :many
UPDATE agent_tasks t SET state = 'cancelled', ended_at = now(),
    reason = CASE WHEN b.archived_at IS NOT NULL THEN 'The branch was archived.' ELSE 'A newer push to the branch superseded it.' END
FROM branches b
WHERE b.id = t.branch_id AND t.repo_id = @repo_id AND t.kind = 'review' AND t.state IN ('queued', 'running', 'waiting')
    AND (b.archived_at IS NOT NULL OR b.head <> t.sha)
RETURNING t.id, t.org_id, t.number, t.agent_id;

-- CancelAgentReviews cancels an agent's open review tasks of a branch for whoever asked it for another review, and
-- answers them.
-- name: CancelAgentReviews :many
UPDATE agent_tasks SET state = 'cancelled', ended_at = now(), cancelled_by = @cancelled_by, reason = @reason
WHERE branch_id = @branch_id AND agent_id = @agent_id AND kind = 'review' AND state IN ('queued', 'running', 'waiting')
RETURNING id, org_id, number, agent_id;

-- HoldTask has a task that hasn't started wait for a member, for a reason.
-- name: HoldTask :exec
UPDATE agent_tasks SET state = 'waiting', reason = @reason WHERE id = @id AND state = 'queued';

-- ReviewTasksAt finds the latest review task of each agent of each of the branches at the head the branch is at, with
-- the agent's name, by branch and then the agent's name.
-- name: ReviewTasksAt :many
SELECT DISTINCT ON (t.branch_id, t.agent_id) t.branch_id, t.agent_id, a.name AS agent_name, p.username AS agent_username, t.number, t.state, t.reason
FROM agent_tasks t JOIN branches b ON b.id = t.branch_id AND b.head = t.sha JOIN agents a ON a.principal_id = t.agent_id
    JOIN principals p ON p.id = t.agent_id
WHERE t.branch_id = ANY (@branch_ids::uuid[]) AND t.kind = 'review'
ORDER BY t.branch_id, t.agent_id, t.number DESC;
