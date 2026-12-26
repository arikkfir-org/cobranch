-- RepositoryLive answers whether the repository is live, once HoldRepositoryOrganization holds its organization: false
-- once it is being deleted.
-- name: RepositoryLive :one
SELECT (deleting_at IS NULL)::boolean AS live FROM repositories WHERE id = $1;

-- LockLiveRepository locks one of the organization's live repositories for its deletion, which locked the
-- organization's row first: FOR NO KEY UPDATE, which waits for a push being recorded. No row when it isn't the
-- organization's, or is being deleted.
-- name: LockLiveRepository :one
SELECT id FROM repositories WHERE id = @repo_id AND org_id = @org_id AND deleting_at IS NULL FOR NO KEY UPDATE;

-- TerraformEnvironments counts the repository's live environments that hold Terraform roots, or whose delivery's pod
-- may be applying some: one that a claim took, until it ends.
-- name: TerraformEnvironments :one
SELECT count(*) FROM environments e WHERE e.repo_id = @repo_id AND e.deleted_at IS NULL
    AND (e.terraform IS NOT NULL OR EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id
        AND d.terraform IS NOT NULL AND d.state IN ('rendering', 'applying')));

-- MarkRepositoryDeleting makes the repository Deleting since deleting_at, by deleted_by.
-- name: MarkRepositoryDeleting :exec
UPDATE repositories SET deleting_at = @deleting_at::timestamptz, deleted_by = @deleted_by::uuid WHERE id = @repo_id;

-- DeleteRepositoryAccess frees the repository's slugs, its current one and the old ones that redirected to it, and
-- deletes every grant on it, Anonymous's among them, which takes it private.
-- name: DeleteRepositoryAccess :exec
WITH slugs AS (
    DELETE FROM repository_slugs s WHERE s.repo_id = @repo_id::uuid
)
DELETE FROM grants g WHERE g.scope = 'repository' AND g.scope_id = @repo_id::uuid;

-- CancelRepositoryWork ends the repository's work for cancelled_by, for the reason: its GitHub mirrors turn deleting, so
-- their worker lets their repositories go and archives them; its runs and tasks that haven't ended are cancelled, and
-- so are its deliveries that haven't started applying.
-- name: CancelRepositoryWork :exec
WITH github_mirrors AS (
    UPDATE mirrors m SET state = 'deleting', due_at = now(), due_trigger = 'change', attempts = 0, plan = NULL, plan_id = NULL,
        confirmed_plan_id = NULL, updated_by = @cancelled_by::uuid, updated_at = now()
    WHERE m.repo_id = @repo_id::uuid AND m.host = 'github' AND m.state <> 'deleting'
), runs AS (
    UPDATE job_runs r SET state = 'cancelled', reason = @reason::text, ended_at = now(), lease_until = NULL
    WHERE r.repo_id = @repo_id::uuid AND r.state IN ('waiting', 'queued', 'running')
), tasks AS (
    UPDATE agent_tasks t SET state = 'cancelled', cancelled_by = @cancelled_by::uuid, reason = @reason::text, ended_at = now()
    WHERE t.repo_id = @repo_id::uuid AND t.state IN ('queued', 'running', 'waiting')
)
UPDATE deliveries d SET state = 'cancelled', reason = @reason::text, ended_at = now(), lease_until = NULL
WHERE d.repo_id = @repo_id::uuid AND d.state IN ('waiting', 'queued', 'rendering');

-- RepositoriesToPurge lists the repositories being deleted whose rows may go, the earliest deleted first, each with its
-- organization and how many of its environments live still: those whose environments' teardowns all ended and whose
-- GitHub mirrors let their repositories go, and those deleted before @before.
-- name: RepositoriesToPurge :many
SELECT r.id, r.org_id, r.deleting_at::timestamptz AS deleting_at,
    (SELECT count(*) FROM environments e WHERE e.repo_id = r.id AND e.deleted_at IS NULL) AS live_environments
FROM repositories r
WHERE r.deleting_at IS NOT NULL
  AND (r.deleting_at < @before::timestamptz OR (
    NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.repo_id = r.id
        AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting'))
    AND NOT EXISTS (SELECT 1 FROM mirrors m WHERE m.repo_id = r.id AND m.state = 'deleting')
    AND NOT EXISTS (SELECT 1 FROM environments e WHERE e.repo_id = r.id AND e.deleted_at IS NULL
        AND NOT EXISTS (SELECT 1 FROM deliveries t WHERE t.environment_id = e.id AND t.kind = 'teardown'
            AND t.queued_at >= r.deleting_at))))
ORDER BY r.deleting_at, r.id;

-- RepositoryPrincipals lists the principals the repository owns: its jobs, the agents its main /cobranch.yaml
-- declared, its delivery targets and its mirrors.
-- name: RepositoryPrincipals :many
SELECT principal_id FROM jobs WHERE repo_id = @repo_id::uuid
UNION SELECT principal_id FROM agents WHERE repo_id = @repo_id::uuid
UNION SELECT principal_id FROM delivery_targets WHERE repo_id = @repo_id::uuid
UNION SELECT principal_id FROM mirrors WHERE repo_id = @repo_id::uuid;

-- PurgeRepository deletes a repository being deleted, which takes every row that carries its repo_id with it, its packs'
-- rows among them, and the grants on it; no row deleted when it isn't one.
-- name: PurgeRepository :execrows
WITH access AS (
    DELETE FROM grants g WHERE g.scope = 'repository' AND g.scope_id = @id::uuid
)
DELETE FROM repositories WHERE id = @id::uuid AND deleting_at IS NOT NULL;

-- DeletePrincipals deletes the principals of ids, with their grants.
-- name: DeletePrincipals :exec
DELETE FROM principals WHERE id = ANY (@ids::uuid[]);

-- DeleteRepositoryEvents deletes the organization's events about the repository: those whose subject it is, and those
-- that name it by its ID, as repo or as repoId (an issue's branch links). Never by its slug, which another repository
-- may have taken.
-- name: DeleteRepositoryEvents :exec
DELETE FROM events WHERE org_id = @org_id::uuid AND (subject_id = @repo_id::uuid OR details ->> 'repo' = sqlc.arg(repo_id)::uuid::text
    OR details ->> 'repoId' = sqlc.arg(repo_id)::uuid::text);

-- LockRepositoryIssueBranches locks the live branches linked to the issues of a repository, by ID, as every link change
-- locks branches.
-- name: LockRepositoryIssueBranches :exec
SELECT b.id FROM branches b
WHERE b.archived_at IS NULL
  AND b.id IN (SELECT l.branch_id FROM branch_issues l JOIN issues i ON i.id = l.issue_id WHERE i.repo_id = @repo_id::uuid AND NOT l.unlinked)
ORDER BY b.id
FOR UPDATE;

-- LockRepositoryIssues locks the issues of a repository, and those of other repositories that their deletion changes:
-- the ones they relate to, the ones in their epics and the epics they are in. It locks them in LockIssues' order, and
-- answers each one's number and whether it is the repository's.
-- name: LockRepositoryIssues :many
SELECT i.number, (i.repo_id = @repo_id::uuid)::boolean AS of_repository FROM issues i
WHERE i.id IN (
    SELECT o.id FROM issues o WHERE o.repo_id = @repo_id::uuid
    UNION SELECT o.epic_id FROM issues o WHERE o.repo_id = @repo_id::uuid
    UNION SELECT c.id FROM issues c JOIN issues o ON o.id = c.epic_id WHERE o.repo_id = @repo_id::uuid
    UNION SELECT r.to_issue_id FROM issue_relations r JOIN issues o ON o.id = r.from_issue_id WHERE o.repo_id = @repo_id::uuid
    UNION SELECT r.from_issue_id FROM issue_relations r JOIN issues o ON o.id = r.to_issue_id WHERE o.repo_id = @repo_id::uuid)
ORDER BY i.kind = 'epic', i.id
FOR UPDATE;
