-- OrgReviewers lists an organization's reviewers, oldest first, each with its agent's name.
-- name: OrgReviewers :many
SELECT r.id, r.org_id, r.agent_id, a.name AS agent_name, p.username AS agent_username, r.required, r.repositories, r.branches, r.paths, r.instructions, r.include,
    r.max_diff_lines, r.version, r.created_by, r.created_at, r.updated_by, r.updated_at
FROM org_reviewers r JOIN agents a ON a.principal_id = r.agent_id JOIN principals p ON p.id = r.agent_id
WHERE r.org_id = @org_id ORDER BY r.created_at, r.id;

-- OrgReviewer finds one of an organization's reviewers, with its agent's name.
-- name: OrgReviewer :one
SELECT r.id, r.org_id, r.agent_id, a.name AS agent_name, p.username AS agent_username, r.required, r.repositories, r.branches, r.paths, r.instructions, r.include,
    r.max_diff_lines, r.version, r.created_by, r.created_at, r.updated_by, r.updated_at
FROM org_reviewers r JOIN agents a ON a.principal_id = r.agent_id JOIN principals p ON p.id = r.agent_id
WHERE r.id = @id AND r.org_id = @org_id;

-- OrgReviewerForUpdate locks one of an organization's reviewers to the end of the transaction.
-- name: OrgReviewerForUpdate :one
SELECT id, version FROM org_reviewers WHERE id = @id AND org_id = @org_id FOR UPDATE;

-- OrgAgentNamed finds the organization's own agent of name, in any case: never a repository's.
-- name: OrgAgentNamed :one
SELECT principal_id, name FROM agents WHERE org_id = @org_id AND repo_id IS NULL AND lower(name) = lower(@name);

-- InsertOrgReviewer writes a reviewer of the organization's.
-- name: InsertOrgReviewer :exec
INSERT INTO org_reviewers (id, org_id, agent_id, required, repositories, branches, paths, instructions, include, max_diff_lines, created_by,
    updated_by)
VALUES (@id, @org_id, @agent_id, @required, @repositories::text[], @branches::text[], @paths::text[], @instructions, @include::text[],
    @max_diff_lines, @actor_id::uuid, @actor_id::uuid);

-- UpdateOrgReviewer replaces what a manager sets of one of an organization's reviewers.
-- name: UpdateOrgReviewer :exec
UPDATE org_reviewers SET agent_id = @agent_id, required = @required, repositories = @repositories::text[], branches = @branches::text[],
    paths = @paths::text[], instructions = @instructions, include = @include::text[], max_diff_lines = @max_diff_lines,
    updated_by = @actor_id::uuid, updated_at = now()
WHERE id = @id AND org_id = @org_id;

-- DeleteOrgReviewer deletes one of an organization's reviewers.
-- name: DeleteOrgReviewer :exec
DELETE FROM org_reviewers WHERE id = @id AND org_id = @org_id;

-- ReviewerAgentsNamed finds the agents a repository's reviewers name, by their names in any case: for each, the
-- repository's own of that name unless it is retired, and otherwise the organization's own, as a job's agent is found.
-- name: ReviewerAgentsNamed :many
SELECT DISTINCT ON (lower(a.name)) lower(a.name)::text AS key, a.principal_id, a.name, p.username
FROM agents a JOIN repositories r ON r.org_id = a.org_id JOIN principals p ON p.id = a.principal_id
WHERE r.id = @repo_id AND lower(a.name) = ANY (@names::text[]) AND a.retired_at IS NULL AND (a.repo_id = r.id OR a.repo_id IS NULL)
ORDER BY lower(a.name), a.repo_id IS NULL;
