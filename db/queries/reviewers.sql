-- OrgReviewers lists an organization's reviewers, oldest first, each with its agent's name and username.
-- name: OrgReviewers :many
SELECT r.id, r.org_id, r.agent_id, a.name AS agent_name, p.username AS agent_username, r.required, r.repositories, r.branches, r.paths, r.instructions, r.include,
    r.max_diff_lines, r.version, r.created_by, r.created_at, r.updated_by, r.updated_at
FROM org_reviewers r JOIN agents a ON a.principal_id = r.agent_id JOIN principals p ON p.id = r.agent_id
WHERE r.org_id = @org_id ORDER BY r.created_at, r.id;

-- OrgReviewer finds one of an organization's reviewers, with its agent's name and username.
-- name: OrgReviewer :one
SELECT r.id, r.org_id, r.agent_id, a.name AS agent_name, p.username AS agent_username, r.required, r.repositories, r.branches, r.paths, r.instructions, r.include,
    r.max_diff_lines, r.version, r.created_by, r.created_at, r.updated_by, r.updated_at
FROM org_reviewers r JOIN agents a ON a.principal_id = r.agent_id JOIN principals p ON p.id = r.agent_id
WHERE r.id = @id AND r.org_id = @org_id;

-- OrgReviewerForUpdate locks one of an organization's reviewers to the end of the transaction.
-- name: OrgReviewerForUpdate :one
SELECT id, version FROM org_reviewers WHERE id = @id AND org_id = @org_id FOR UPDATE;

-- OrgAgentNamed finds the organization's own agent of a username, in any case: never a repository's.
-- name: OrgAgentNamed :one
SELECT a.principal_id, a.name FROM agents a JOIN principals p ON p.id = a.principal_id
WHERE a.org_id = @org_id AND a.repo_id IS NULL AND p.username = lower(@username);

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

-- ReviewerAgentsNamed finds the agents a repository's reviewers name, by their usernames, lower-case: the
-- organization's own and the repository's own unless it is retired. A username of a person, or of an agent of another
-- repository or organization, finds none, since only the repository's organization's agents review its pushes.
-- name: ReviewerAgentsNamed :many
SELECT p.username::text AS key, a.principal_id, a.name
FROM agents a JOIN principals p ON p.id = a.principal_id JOIN repositories r ON r.org_id = a.org_id
WHERE r.id = @repo_id AND p.username = ANY (@names::text[]) AND a.retired_at IS NULL AND (a.repo_id = r.id OR a.repo_id IS NULL);

-- RequiredReviewers finds the people and agents whose approval a repository's branches require, by their usernames,
-- lower-case, anywhere in the installation (principals_named, which answers an agent of another organization as its
-- username alone, with the nil ID), or by their IDs, each with whether they hold the permission on the repository, as
-- RepositoryPermissions reads it: through a grant on the repository, a role at its organization, or what a repository's
-- agent declares there until it is retired. A repository being deleted gives nobody anything.
-- name: RequiredReviewers :many
SELECT p.id::uuid AS id, p.kind::text AS kind, p.username::text AS username, p.suspended::boolean AS suspended, (
    EXISTS (SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id JOIN repositories rp ON rp.id = @repo_id::uuid
            WHERE g.principal_id = p.id AND @permission::text = ANY (r.permissions) AND rp.deleting_at IS NULL
              AND ((g.scope = 'repository' AND g.scope_id = rp.id) OR (g.scope = 'organization' AND g.scope_id = rp.org_id)))
    OR EXISTS (SELECT 1 FROM agents a JOIN repositories rp ON rp.id = a.repo_id
               WHERE a.principal_id = p.id AND a.repo_id = @repo_id::uuid AND a.retired_at IS NULL AND rp.deleting_at IS NULL
                 AND @permission::text = ANY (a.permissions))
)::boolean AS holds_permission
FROM (SELECT n.id, n.kind, n.username, n.suspended FROM principals_named(@repo_id::uuid, @usernames::text[]) AS n (id, kind, username, suspended)
      UNION
      SELECT i.id, i.kind, coalesce(i.username, ''), i.suspended FROM principals i WHERE i.id = ANY (@principal_ids::uuid[])) p;
