-- InsertAgentPrincipal makes the principal of kind agent an agent is, owned by its organization.
-- name: InsertAgentPrincipal :exec
INSERT INTO principals (id, kind, display_name, username, org_id, created_by)
VALUES (@id, 'agent', @name, sqlc.narg(username), @org_id, sqlc.narg(created_by));

-- InsertAgent records an agent of its organization.
-- name: InsertAgent :exec
INSERT INTO agents (principal_id, org_id, name, description, instructions, built_in, created_by)
VALUES (@id, @org_id, @name, @description, @instructions, @built_in, sqlc.narg(created_by));

-- Agents lists an organization's agents by name, its own and its repositories', with their usernames, the display names
-- and usernames of their creators and the slugs of their repositories.
-- name: Agents :many
SELECT sqlc.embed(a), p.username, c.display_name AS creator_name, c.username AS creator_username, rp.slug AS repo_slug
FROM agents a JOIN principals p ON p.id = a.principal_id LEFT JOIN principals c ON c.id = a.created_by
    LEFT JOIN repositories rp ON rp.id = a.repo_id
WHERE a.org_id = @org_id ORDER BY lower(a.name), a.repo_id NULLS FIRST, a.principal_id;

-- Agent finds one of an organization's agents, with its username, the display name and username of its creator and the
-- slug of its repository.
-- name: Agent :one
SELECT sqlc.embed(a), p.username, c.display_name AS creator_name, c.username AS creator_username, rp.slug AS repo_slug
FROM agents a JOIN principals p ON p.id = a.principal_id LEFT JOIN principals c ON c.id = a.created_by
    LEFT JOIN repositories rp ON rp.id = a.repo_id
WHERE a.principal_id = @id AND a.org_id = @org_id;

-- AgentGrants lists the roles the agents ids name hold at their organization and on its repositories, those at the
-- organization first, with the roles' names and the repositories' slugs.
-- name: AgentGrants :many
SELECT g.principal_id, g.role_id, r.name AS role_name, g.scope_id, rp.slug AS repo_slug
FROM grants g JOIN roles r ON r.id = g.role_id LEFT JOIN repositories rp ON g.scope = 'repository' AND rp.id = g.scope_id
WHERE g.principal_id = ANY (@ids::uuid[]) AND g.scope IN ('organization', 'repository')
ORDER BY g.principal_id, g.scope = 'repository', rp.slug, r.name;

-- UpdateAgent changes an agent's fields that aren't null, and its cap when set_cap says so, to cap or to none for null,
-- when it is at version, or at any version when version is negative: none otherwise.
-- name: UpdateAgent :one
UPDATE agents SET name = coalesce(sqlc.narg(name), name), description = coalesce(sqlc.narg(description), description),
    instructions = coalesce(sqlc.narg(instructions), instructions),
    cap = CASE WHEN @set_cap::boolean THEN sqlc.narg(cap)::bigint ELSE cap END, updated_at = now()
WHERE principal_id = @id AND org_id = @org_id AND (@version::bigint < 0 OR version = @version::bigint)
RETURNING *;

-- RenameAgentPrincipal gives an agent's principal its new name, which the Console shows wherever it acted.
-- name: RenameAgentPrincipal :exec
UPDATE principals SET display_name = @name WHERE id = @id AND kind = 'agent';

-- LockAgent holds one of an organization's agents until the transaction ends, and answers its version.
-- name: LockAgent :one
SELECT version FROM agents WHERE principal_id = @id AND org_id = @org_id FOR UPDATE;

-- AgentSeesOrganization says whether an agent holds a role at its organization that reads the organization.
-- name: AgentSeesOrganization :one
SELECT EXISTS (
    SELECT FROM grants g JOIN roles r ON r.id = g.role_id
    WHERE g.principal_id = @id AND g.scope = 'organization' AND g.scope_id = @org_id::uuid AND 'org.read' = ANY (r.permissions)
);

-- DeleteAgentPrincipal deletes an agent's principal, and with it the agent, its grants and its tasks.
-- name: DeleteAgentPrincipal :execrows
DELETE FROM principals WHERE id = @id AND kind = 'agent' AND org_id = @org_id::uuid;

-- RepositorySlug finds one of an organization's repositories by ID and answers its slug.
-- name: RepositorySlug :one
SELECT slug FROM repositories WHERE id = @id AND org_id = @org_id;

-- TaskBranch finds one of a repository's live branches for a task, by ID, or by name when the ID is null.
-- name: TaskBranch :one
SELECT id, name FROM branches
WHERE repo_id = @repo_id AND archived_at IS NULL AND (id = sqlc.narg(id)::uuid OR (sqlc.narg(id)::uuid IS NULL AND name = @name));

-- ArchivedTaskBranch finds one of a repository's archived branches for a task, by ID, with the head it was archived at.
-- name: ArchivedTaskBranch :one
SELECT name, head FROM branches WHERE repo_id = @repo_id AND id = @id AND archived_at IS NOT NULL;

-- ThreadBranch answers the branch a chat thread belongs to.
-- name: ThreadBranch :one
SELECT branch_id FROM chat_threads WHERE id = $1;

-- NextTaskNumber gives an organization's next task number, under its counter's row lock until the transaction ends.
-- name: NextTaskNumber :one
INSERT INTO task_numbers (org_id, last) VALUES (@org_id, 1)
ON CONFLICT (org_id) DO UPDATE SET last = task_numbers.last + 1
RETURNING last;

-- InsertTask records a task, Queued.
-- name: InsertTask :exec
INSERT INTO agent_tasks (id, org_id, number, agent_id, kind, assigned_by, title, instructions, repo_id, branch_id, thread_id, issue_id, sha,
    private, run_id)
VALUES (@id, @org_id, @number, @agent_id, @kind, sqlc.narg(assigned_by), @title, @instructions, sqlc.narg(repo_id), sqlc.narg(branch_id),
    sqlc.narg(thread_id), sqlc.narg(issue_id), sqlc.narg(sha), @private, sqlc.narg(run_id));

-- ActiveThreadTask finds the number of a task that talks in the thread and has yet to end.
-- name: ActiveThreadTask :one
SELECT number FROM agent_tasks WHERE thread_id = $1 AND state IN ('queued', 'running', 'waiting') ORDER BY number LIMIT 1;

-- Tasks lists at most lim of an organization's tasks, newest first, numbered below before when it isn't null, of the
-- agent, the states and the repository when they're given, naming no repository or one of readable_repo_ids, and, of
-- the kinds in issue_kinds, only those about an issue of one of issue_scope_ids, with the names of their agents,
-- assigners, cancellers, repositories and branches, their runs' numbers, what each spent and the most it may spend: its
-- agent's cap, or 0 for none; what its pod waits for; and the organization's slug.
-- name: Tasks :many
SELECT sqlc.embed(t), ag.name AS agent_name, agp.username AS agent_username, asg.display_name AS assigner_name, asg.username AS assigner_username,
    cn.display_name AS canceller_name, cn.username AS canceller_username,
    rp.slug AS repo_slug, b.name AS branch_name, sp.spent, sp.input_tokens, sp.output_tokens, sp.cache_read_tokens, sp.cache_write_tokens,
    coalesce(ag.cap, 0)::bigint AS cap, jr.number AS run_number, o.slug AS org_slug, i.repo_id AS issue_repo_id, i.id AS subject_issue_id,
    tp.wait_since, tp.wait_reason, tp.wait_fails_at, tp.wait_stalled_at
FROM agent_tasks t JOIN agents ag ON ag.principal_id = t.agent_id JOIN principals agp ON agp.id = t.agent_id
    JOIN organizations o ON o.id = t.org_id
    LEFT JOIN principals asg ON asg.id = t.assigned_by LEFT JOIN principals cn ON cn.id = t.cancelled_by
    LEFT JOIN repositories rp ON rp.id = t.repo_id LEFT JOIN branches b ON b.id = t.branch_id
    LEFT JOIN job_runs jr ON jr.id = t.run_id LEFT JOIN agent_task_pods tp ON tp.task_id = t.id
    LEFT JOIN chat_threads ct ON ct.id = t.thread_id LEFT JOIN issues i ON i.id = coalesce(t.issue_id, ct.issue_id)
    CROSS JOIN LATERAL (
        SELECT coalesce(sum(s.cost), 0)::bigint AS spent, coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
            coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
            coalesce(sum(s.cache_read_tokens), 0)::bigint AS cache_read_tokens,
            coalesce(sum(s.cache_write_tokens), 0)::bigint AS cache_write_tokens
        FROM task_spend s WHERE s.task_id = t.id
    ) sp
WHERE t.org_id = @org_id
    AND (sqlc.narg(agent_id)::uuid IS NULL OR t.agent_id = sqlc.narg(agent_id)::uuid)
    AND (cardinality(@states::text[]) = 0 OR t.state = ANY (@states::text[]))
    AND (sqlc.narg(repo_id)::uuid IS NULL OR t.repo_id = sqlc.narg(repo_id)::uuid)
    AND (sqlc.narg(branch_id)::uuid IS NULL OR t.branch_id = sqlc.narg(branch_id)::uuid)
    AND (t.repo_id IS NULL OR t.repo_id = ANY (@readable_repo_ids::uuid[]))
    AND (NOT (t.kind = ANY (@issue_kinds::text[])) OR coalesce(i.repo_id = ANY (@issue_scope_ids::uuid[]) OR i.id = ANY (@issue_scope_ids::uuid[]), false))
    AND (sqlc.narg(before)::bigint IS NULL OR t.number < sqlc.narg(before)::bigint)
ORDER BY t.number DESC LIMIT @lim;

-- Task finds one of an organization's tasks by its number, with the names of its agent, assigner, canceller,
-- repository and branch, its run's number, what it spent and the most it may spend: its agent's cap, or 0 for none;
-- what its pod waits for; and its organization's slug.
-- name: Task :one
SELECT sqlc.embed(t), ag.name AS agent_name, agp.username AS agent_username, asg.display_name AS assigner_name, asg.username AS assigner_username,
    cn.display_name AS canceller_name, cn.username AS canceller_username,
    rp.slug AS repo_slug, b.name AS branch_name, sp.spent, sp.input_tokens, sp.output_tokens, sp.cache_read_tokens, sp.cache_write_tokens,
    coalesce(ag.cap, 0)::bigint AS cap, jr.number AS run_number, o.slug AS org_slug, i.repo_id AS issue_repo_id, i.id AS subject_issue_id,
    tp.wait_since, tp.wait_reason, tp.wait_fails_at, tp.wait_stalled_at
FROM agent_tasks t JOIN agents ag ON ag.principal_id = t.agent_id JOIN principals agp ON agp.id = t.agent_id
    JOIN organizations o ON o.id = t.org_id
    LEFT JOIN principals asg ON asg.id = t.assigned_by LEFT JOIN principals cn ON cn.id = t.cancelled_by
    LEFT JOIN repositories rp ON rp.id = t.repo_id LEFT JOIN branches b ON b.id = t.branch_id
    LEFT JOIN job_runs jr ON jr.id = t.run_id LEFT JOIN agent_task_pods tp ON tp.task_id = t.id
    LEFT JOIN chat_threads ct ON ct.id = t.thread_id LEFT JOIN issues i ON i.id = coalesce(t.issue_id, ct.issue_id)
    CROSS JOIN LATERAL (
        SELECT coalesce(sum(s.cost), 0)::bigint AS spent, coalesce(sum(s.input_tokens), 0)::bigint AS input_tokens,
            coalesce(sum(s.output_tokens), 0)::bigint AS output_tokens,
            coalesce(sum(s.cache_read_tokens), 0)::bigint AS cache_read_tokens,
            coalesce(sum(s.cache_write_tokens), 0)::bigint AS cache_write_tokens
        FROM task_spend s WHERE s.task_id = t.id
    ) sp
WHERE t.org_id = @org_id AND t.number = @number;

-- CancelTask cancels one of an organization's active tasks for by, when it is at version, or at any version when
-- version is negative: none otherwise.
-- name: CancelTask :one
UPDATE agent_tasks SET state = 'cancelled', cancelled_by = @cancelled_by, ended_at = now(), reason = @reason
WHERE org_id = @org_id AND number = @number AND state IN ('queued', 'running', 'waiting')
    AND (@version::bigint < 0 OR version = @version::bigint)
RETURNING *;

-- RepositoryAgents lists the agents a repository's main /cobranch.yaml declares or declared, the retired ones too,
-- with their usernames and the models they run on.
-- name: RepositoryAgents :many
SELECT a.principal_id, a.name, a.retired_at, p.username, a.provider, a.model FROM agents a JOIN principals p ON p.id = a.principal_id
WHERE a.repo_id = @repo_id ORDER BY a.name;

-- InsertRepositoryAgent records an agent a repository's main /cobranch.yaml declares, on a model or on none.
-- name: InsertRepositoryAgent :exec
INSERT INTO agents (principal_id, org_id, repo_id, name, description, instructions, image, provider, model, permissions, secrets,
    declaration_line, created_by)
VALUES (@id, @org_id, @repo_id, @name, @description, @instructions, @image, sqlc.narg(provider), sqlc.narg(model),
    @permissions::text[], @secrets, @declaration_line, sqlc.narg(created_by));

-- UpdateRepositoryAgent records what a repository's main /cobranch.yaml now says of one of its agents, under the name it
-- now writes, bringing it back when retired, and answers whether anything changed: a row unchanged keeps its version.
-- name: UpdateRepositoryAgent :execrows
UPDATE agents SET name = @name, description = @description, instructions = @instructions, image = @image, provider = sqlc.narg(provider),
    model = sqlc.narg(model), permissions = @permissions::text[], secrets = @secrets, declaration_line = @declaration_line, retired_at = NULL, updated_at = now()
WHERE principal_id = @id AND repo_id = @repo_id
    AND (name, description, instructions, image, provider, model, permissions, secrets, declaration_line, retired_at IS NULL)
        IS DISTINCT FROM (@name, @description, @instructions, @image, sqlc.narg(provider), sqlc.narg(model), @permissions::text[], @secrets, @declaration_line, true);

-- RetireRepositoryAgents retires those of a repository's agents its main /cobranch.yaml no longer declares, and
-- answers their IDs. A retired agent runs on no model, so it holds none of the organization's models or providers in
-- use; declaring it again puts it back on the file's.
-- name: RetireRepositoryAgents :many
UPDATE agents SET retired_at = now(), provider = NULL, model = NULL, updated_at = now()
WHERE repo_id = @repo_id AND retired_at IS NULL AND NOT (name = ANY (@declared_names::text[]))
RETURNING principal_id;

-- FreeUsernames takes the usernames of the agents ids names, which a repository's main /cobranch.yaml no longer declares,
-- so that anyone may take them.
-- name: FreeUsernames :exec
UPDATE principals SET username = NULL WHERE id = ANY (@ids::uuid[]) AND kind = 'agent' AND username IS NOT NULL;

-- CancelAgentTasks cancels the active tasks of the agents ids names, for reason, by nobody, and answers them.
-- name: CancelAgentTasks :many
UPDATE agent_tasks SET state = 'cancelled', ended_at = now(), reason = @reason
WHERE agent_id = ANY (@ids::uuid[]) AND state IN ('queued', 'running', 'waiting')
RETURNING id, number;

-- PickableModel reports whether an agent of the organization may newly run on the model of the provider: the catalog
-- lists it, and the organization has the provider.
-- name: PickableModel :one
SELECT EXISTS (SELECT FROM model_catalog c JOIN model_providers p ON p.org_id = @org_id AND p.provider = c.provider
    WHERE c.provider = @provider AND c.model = @model AND c.listed);

-- DefaultModel finds the organization's default model, when the catalog lists it and the organization has its provider.
-- name: DefaultModel :one
SELECT c.provider, c.model FROM organizations o JOIN model_providers p ON p.org_id = o.id AND p.provider = o.default_provider
    JOIN model_catalog c ON c.provider = o.default_provider AND c.model = o.default_model AND c.listed
WHERE o.id = @org_id;
