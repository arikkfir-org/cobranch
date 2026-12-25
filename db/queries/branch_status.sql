-- LockLiveBranches locks a repository's live branches, by ID, as every transaction that changes their status locks
-- them, so that those transactions never wait for each other in a circle. One that locks a run or an annotation, or
-- may queue runs, takes the repository's run queue first (LockRunQueue).
-- name: LockLiveBranches :exec
SELECT id FROM branches WHERE repo_id = $1 AND archived_at IS NULL ORDER BY id FOR UPDATE;

-- name: DeleteMergeRequirements :exec
DELETE FROM merge_requirements WHERE repo_id = $1;

-- name: InsertMergeRequirements :batchexec
INSERT INTO merge_requirements (repo_id, branch, org_id, annotations, linear_history, approvals, reviewers, merge_queue_timeout_seconds, resolved_threads, linked_issue)
VALUES (@repo_id, @branch, @org_id, @annotations, @linear_history, sqlc.narg(approvals), @reviewers::text[], sqlc.narg(merge_queue_timeout_seconds), @resolved_threads, @linked_issue);

-- MergeRequirementsOf finds what a merge into a repository's branch needs: none when /cobranch.yaml names no such
-- branch.
-- name: MergeRequirementsOf :one
SELECT annotations, linear_history, approvals, reviewers, merge_queue_timeout_seconds, resolved_threads, linked_issue FROM merge_requirements WHERE repo_id = $1 AND branch = $2;

-- SetBranchFacts stores what a push's objects say of a live branch against its base, and has it wait for the push,
-- when the push moved it or its base (force), or the facts changed, or none were stored before.
-- name: SetBranchFacts :batchexec
UPDATE branches SET base = @base::text, ahead = @ahead::integer, behind = @behind::integer, merges = sqlc.narg(merges)::integer,
    status = 'processing', pending_push_id = @push_id::uuid
WHERE repo_id = @repo_id AND name = @name AND archived_at IS NULL
  AND (@force::boolean OR status IS NULL OR ahead IS DISTINCT FROM @ahead::integer OR behind IS DISTINCT FROM @behind::integer
       OR merges IS DISTINCT FROM sqlc.narg(merges)::integer);

-- BranchesWaitingFor lists the live branches that wait for a push, by ID, locked until the transaction ends.
-- name: BranchesWaitingFor :many
SELECT id, repo_id, name, head, base, ahead, behind, merges, pending_push_id, merged_head, changed_paths FROM branches
WHERE pending_push_id = $1 AND archived_at IS NULL
ORDER BY id
FOR UPDATE;

-- BranchesAt lists a repository's live branches whose head is a commit and that have a base, by ID, locked until the
-- transaction ends.
-- name: BranchesAt :many
SELECT id, repo_id, name, head, base, ahead, behind, merges, pending_push_id, merged_head, changed_paths FROM branches
WHERE repo_id = $1 AND head = $2 AND archived_at IS NULL AND base IS NOT NULL
ORDER BY id
FOR UPDATE;

-- BranchesCommentedOn lists the live branch of an ID, and with a commit those of its repository whose head it is, that
-- have a base, but those that wait for the push worker, by ID, locked until the transaction ends: those whose status
-- a change to the branch's review comments works out again, with a review of the commit when it brought them.
-- name: BranchesCommentedOn :many
SELECT id, repo_id, name, head, base, ahead, behind, merges, pending_push_id, merged_head, changed_paths FROM branches
WHERE (id = @id OR (repo_id = @repo_id AND head = sqlc.narg(sha)::text))
  AND archived_at IS NULL AND base IS NOT NULL AND pending_push_id IS NULL
ORDER BY id
FOR UPDATE;

-- OpenReviewThreads counts the open threads that reviews' comments started in each of the branches' chats.
-- name: OpenReviewThreads :many
SELECT branch_id, count(*)::integer AS open_count FROM chat_threads
WHERE branch_id = ANY (@branch_ids::uuid[]) AND review_id IS NOT NULL AND resolved_at IS NULL
GROUP BY branch_id;

-- LinkedBranches finds which of the branches are linked to an issue.
-- name: LinkedBranches :many
SELECT DISTINCT branch_id FROM branch_issues WHERE branch_id = ANY (@branch_ids::uuid[]) AND NOT unlinked;

-- BranchesRequiringIssue lists those of the live branches of ids whose base requires a linked issue, but those that
-- wait for the push worker, by ID, locked until the transaction ends: those whose status a change of their links to
-- issues works out again.
-- name: BranchesRequiringIssue :many
SELECT b.id, b.repo_id, b.name, b.head, b.base, b.ahead, b.behind, b.merges, b.pending_push_id, b.merged_head, b.changed_paths FROM branches b
WHERE b.id = ANY (@branch_ids::uuid[]) AND b.archived_at IS NULL AND b.pending_push_id IS NULL
  AND EXISTS (SELECT 1 FROM merge_requirements r WHERE r.repo_id = b.repo_id AND r.branch = b.base AND r.linked_issue)
ORDER BY b.id
FOR UPDATE;

-- OrgBranches lists an organization's live branches that have a base, but those that wait for the push worker, by ID,
-- locked until the transaction ends: those whose status a change of the organization's reviewers works out again.
-- name: OrgBranches :many
SELECT b.id, b.repo_id, b.name, b.head, b.base, b.ahead, b.behind, b.merges, b.pending_push_id, b.merged_head, b.changed_paths FROM branches b
WHERE b.org_id = $1 AND b.archived_at IS NULL AND b.base IS NOT NULL AND b.pending_push_id IS NULL
ORDER BY b.id
FOR UPDATE;

-- BranchesNaming lists the live branches that have a base, but those that wait for the push worker, whose status
-- requires the review of a username of usernames (lower case), in every organization the scope sees, by ID, locked
-- until the transaction ends: those whose status a username's change works out again.
-- name: BranchesNaming :many
SELECT b.id, b.repo_id, b.name, b.head, b.base, b.ahead, b.behind, b.merges, b.pending_push_id, b.merged_head, b.changed_paths FROM branches b
WHERE b.archived_at IS NULL AND b.base IS NOT NULL AND b.pending_push_id IS NULL
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(CASE jsonb_typeof(b.checks) WHEN 'array' THEN b.checks ELSE '[]' END) c
    WHERE c->>'kind' = 'reviewer' AND lower(c->>'name') = ANY(@usernames::text[]))
ORDER BY b.id
FOR UPDATE;

-- SetChangedPaths stores the paths a live branch's change against main touches at its head, which a push to it
-- brought: null when they aren't known.
-- name: SetChangedPaths :batchexec
UPDATE branches SET changed_paths = sqlc.narg(paths)::text[] WHERE repo_id = @repo_id AND name = @name AND archived_at IS NULL;

-- name: SetBranchStatus :exec
UPDATE branches SET status = @status::text, checks = @checks, pending_push_id = NULL WHERE id = @id;

-- RecordMerge records a merge of a branch into its base, at the head merged, onto the base's tip before the push,
-- for the pusher, at when Cobranch recorded the push: the branch the push's transaction found by its ID, deleted since
-- or not, or, for a push recorded before pushes kept their branches' IDs, the live branch of its name. A merge that
-- created the base was made onto no tip: its base is empty, which records none. A new merge waits for a review and a
-- delivery of its own. A merge of the head merged before keeps the delivery it had.
-- name: RecordMerge :batchexec
UPDATE branches SET merged_head = @head::text, merged_base = NULLIF(@base::text, ''), merged_by = @merged_by, merged_at = @merged_at::timestamptz,
    reviewed_at = NULL, delivered_at = CASE WHEN merged_head = @head::text THEN delivered_at END
WHERE repo_id = @repo_id AND (id = sqlc.narg(id)::uuid OR (sqlc.narg(id)::uuid IS NULL AND name = @name AND archived_at IS NULL));

-- LiveBranchIDs finds the IDs of those of a repository's live branches that names name.
-- name: LiveBranchIDs :many
SELECT id, name FROM branches WHERE repo_id = @repo_id AND name = ANY (@names::text[]) AND archived_at IS NULL;

-- IncomingBranches finds those of a repository's live branches that names name, as a push into a branch with merge
-- requirements finds them before it applies: their heads, bases, status and checks.
-- name: IncomingBranches :many
SELECT name, head, base, status, checks FROM branches WHERE repo_id = @repo_id AND name = ANY (@names::text[]) AND archived_at IS NULL;
