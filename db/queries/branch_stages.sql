-- LockBranchStage locks a branch, live or archived, and reads what its stage follows from, the stage its issues last
-- saw, and its repository's slug.
-- name: LockBranchStage :one
SELECT b.id, b.org_id, b.repo_id, r.slug AS repo_slug, b.name, b.head, b.merged_head, b.archived_at, b.reviewed_at, b.delivered_at, b.stage
FROM branches b JOIN repositories r ON r.id = b.repo_id
WHERE b.id = @id
FOR UPDATE OF b;

-- SetBranchStage records the stage a branch is at now.
-- name: SetBranchStage :exec
UPDATE branches SET stage = @stage::text WHERE id = @id;

-- LinkedIssueIDs lists the issues a branch is linked to, by ID: the order in which Cobranch locks issues.
-- name: LinkedIssueIDs :many
SELECT l.issue_id FROM branch_issues l WHERE l.branch_id = @branch_id AND NOT l.unlinked ORDER BY l.issue_id;

-- LockIssueStatus locks an issue and reads its status, who set it and the epic it is in.
-- name: LockIssueStatus :one
SELECT i.org_id, i.number, i.status, i.status_origin, i.epic_id FROM issues i WHERE i.id = @id FOR UPDATE;

-- FollowedBranches lists the verbs and stages of the branches linked to an issue.
-- name: FollowedBranches :many
SELECT l.verb, b.stage FROM branch_issues l JOIN branches b ON b.id = l.branch_id WHERE l.issue_id = @issue_id AND NOT l.unlinked;

-- FollowStatus moves an issue to the status its branches give it, or an epic to the one its issues give it, and says
-- which of the two set it. It stamps when it closed, keeps that time while it stays closed, and clears it when it opens.
-- name: FollowStatus :exec
UPDATE issues SET status = @status::text, status_origin = @status_origin, updated_at = now(),
    closed_at = CASE WHEN @status::text IN ('delivered', 'canceled', 'duplicate') THEN
        CASE WHEN status IN ('delivered', 'canceled', 'duplicate') THEN closed_at ELSE now() END END
WHERE id = @id;

-- StagedBranches lists the branches whose stage a push may have changed, with what it did to each: those it merged,
-- deleted since or not, those it archived, those it restored and those it moved. It finds a merged branch by the ID
-- the push kept, or by its name while it is live, for a push recorded before pushes kept IDs. It finds an archived
-- branch by its name and the head it was archived at. It leaves out the branches only Cobranch writes. A branch comes
-- once, with the first of merged, archived, restored and pushed that it had.
-- name: StagedBranches :many
WITH updates AS (
    SELECT substr(u ->> 'name', length('refs/heads/') + 1) AS name, u ->> 'old' AS old, u ->> 'new' AS new
    FROM pushes p, jsonb_array_elements(p.ref_updates) u
    WHERE p.id = @push_id AND starts_with(u ->> 'name', 'refs/heads/')
), staged AS (
    SELECT b.id, b.name, 'merged' AS event, 1 AS rank
    FROM pushes p, jsonb_array_elements(p.merged_heads) m, branches b
    WHERE p.id = @push_id AND b.repo_id = @repo_id
      AND (b.id = (m ->> 'id')::uuid OR (m ->> 'id' IS NULL AND b.name = m ->> 'branch' AND b.archived_at IS NULL))
    UNION ALL
    SELECT a.id, a.name, 'archived', 2
    FROM updates u CROSS JOIN LATERAL (
        SELECT b.id, b.name FROM branches b
        WHERE b.repo_id = @repo_id AND b.name = u.name AND b.head = u.old AND b.archived_at IS NOT NULL
        ORDER BY b.archived_at DESC LIMIT 1
    ) a
    WHERE u.new = '0000000000000000000000000000000000000000' AND u.old <> '0000000000000000000000000000000000000000'
    UNION ALL
    SELECT b.id, b.name, CASE WHEN u.old = '0000000000000000000000000000000000000000' THEN 'restored' ELSE 'pushed' END,
        CASE WHEN u.old = '0000000000000000000000000000000000000000' THEN 3 ELSE 4 END
    FROM updates u JOIN branches b ON b.repo_id = @repo_id AND b.name = u.name AND b.archived_at IS NULL
    WHERE u.new <> '0000000000000000000000000000000000000000'
)
SELECT DISTINCT ON (s.id) s.id, s.event::text AS event
FROM staged s
WHERE NOT starts_with(s.name, 'cobranch/')
ORDER BY s.id, s.rank;

-- MarkReviewed records that a review of a repository's commit reached the live branches at it, but main: those that
-- got no review since their last merge, and have something to merge. A job's review doesn't count, and neither does one by
-- the commit's author or by the pusher who first brought it. It locks the branches in the order of their IDs, as
-- restage does, and answers the branches it marked.
-- name: MarkReviewed :many
WITH marked AS (
    SELECT b.id FROM branches b
    WHERE b.repo_id = @repo_id AND b.head = @sha::text AND b.archived_at IS NULL AND b.reviewed_at IS NULL
      AND b.merged_head IS DISTINCT FROM b.head AND b.name <> 'main' AND NOT starts_with(b.name, 'cobranch/')
      AND NOT EXISTS (SELECT 1 FROM principals p WHERE p.id = @reviewer_id AND p.kind = 'job')
      AND NOT EXISTS (SELECT 1 FROM commits c LEFT JOIN pushes pu ON pu.id = c.first_push_id
          WHERE c.repo_id = @repo_id AND c.sha = @sha::text AND (c.author_id = @reviewer_id OR pu.pusher_id = @reviewer_id))
    ORDER BY b.id
    FOR UPDATE OF b
)
UPDATE branches b SET reviewed_at = now()
FROM marked WHERE b.id = marked.id
RETURNING b.id;

-- DeliverMerges records that every environment that follows main now holds the merges of those of a repository's
-- branches whose merges waited for it, and answers those branches. An environment counts while it is live and doesn't
-- run dry. It holds a merge when it is Healthy at a commit that is the head merged, or has it as a later parent of a
-- merge, or descends from one that does along main's first parents. The walk from each environment's commit stops at
-- the base of the oldest merge that waits. With no environment that counts, every merge is delivered at once. An
-- environment that isn't Healthy holds none. It locks the branches in the order of their IDs, as restage does.
-- name: DeliverMerges :many
WITH RECURSIVE environments_of_main AS (
    SELECT e.id, e.revision, e.health FROM environments e
    WHERE e.repo_id = @repo_id AND e.deleted_at IS NULL AND e.branch = 'main' AND NOT e.dry_run
), waiting AS (
    SELECT b.id, b.merged_head, b.merged_base, b.merged_at FROM branches b
    WHERE b.repo_id = @repo_id AND b.merged_head IS NOT NULL AND b.delivered_at IS NULL
), chain (environment_id, sha, parents) AS (
    SELECT e.id, c.sha, c.parents FROM environments_of_main e JOIN commits c ON c.repo_id = @repo_id AND c.sha = e.revision
    WHERE e.health = 'healthy' AND EXISTS (SELECT 1 FROM waiting)
    UNION
    SELECT chain.environment_id, c.sha, c.parents
    FROM chain JOIN commits c ON c.repo_id = @repo_id AND c.sha = chain.parents[1]
    WHERE chain.sha IS DISTINCT FROM (SELECT w.merged_base FROM waiting w ORDER BY w.merged_at, w.id LIMIT 1)
), held AS (
    SELECT w.id FROM waiting w
    WHERE NOT EXISTS (SELECT 1 FROM environments_of_main e WHERE NOT EXISTS (SELECT 1 FROM chain
        WHERE chain.environment_id = e.id AND (chain.sha = w.merged_head OR w.merged_head = ANY (chain.parents[2:]))))
), locked AS (
    SELECT b.id FROM branches b JOIN held ON held.id = b.id
    WHERE b.delivered_at IS NULL
    ORDER BY b.id
    FOR UPDATE OF b
)
UPDATE branches b SET delivered_at = now()
FROM locked WHERE b.id = locked.id
RETURNING b.id;

-- UndeliveredRepositories lists the repositories with merges that wait for their delivery, by ID.
-- name: UndeliveredRepositories :many
SELECT DISTINCT b.repo_id FROM branches b WHERE b.merged_head IS NOT NULL AND b.delivered_at IS NULL ORDER BY b.repo_id;
