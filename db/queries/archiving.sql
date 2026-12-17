-- DueBranches lists at most @per_repository of the live branches of each live repository of a live organization that its
-- archive policy names at @now, those due longest first in each repository, with why: a branch merged at its head is
-- due the policy's mergedAfterSeconds after its merge, any other its inactiveAfterSeconds after the last push to it,
-- message in its conversation or review of its head; a wait of null is never. A repository's policy is the archive key
-- of the /cobranch.yaml at main's head, and without that file, or in a file kept before Cobranch read the key, a
-- merged branch is due at once and any other never; while main's file doesn't parse, none is due, since what it says
-- of them is unknown. main, a branch main's file names under branches, and one an agent task on it hasn't ended are
-- never due. With @push_id, only the branches that push merged into main count.
-- name: DueBranches :many
WITH policies AS (
    SELECT m.repo_id,
        CASE WHEN f.settings ? 'archive' THEN (f.settings #>> '{archive,mergedAfterSeconds}')::bigint ELSE 0 END AS merged_after_seconds,
        CASE WHEN f.settings ? 'archive' THEN (f.settings #>> '{archive,inactiveAfterSeconds}')::bigint END AS inactive_after_seconds
    FROM branches m
    JOIN organizations o ON o.id = m.org_id AND o.deleting_at IS NULL
    JOIN repositories r ON r.id = m.repo_id AND r.deleting_at IS NULL
    LEFT JOIN settings_files f ON f.repo_id = m.repo_id AND f.blob = m.settings_blob
    WHERE m.name = 'main' AND m.archived_at IS NULL AND coalesce(f.error, '') = ''
), candidates AS (
    SELECT b.repo_id, b.id, b.name, b.head, coalesce(b.merged_head = b.head, false) AS merged,
        CASE WHEN b.merged_head = b.head THEN b.merged_at + make_interval(secs => p.merged_after_seconds::double precision)
            WHEN p.inactive_after_seconds IS NULL THEN NULL
            ELSE greatest(b.updated_at,
                (SELECT max(cm.created_at) FROM chat_threads ct JOIN chat_messages cm ON cm.thread_id = ct.id WHERE ct.branch_id = b.id),
                (SELECT max(r.submitted_at) FROM reviews r WHERE r.repo_id = b.repo_id AND r.sha = b.head))
                + make_interval(secs => p.inactive_after_seconds::double precision)
        END AS due_at
    FROM branches b JOIN policies p ON p.repo_id = b.repo_id
    WHERE b.archived_at IS NULL AND b.name <> 'main' AND NOT starts_with(b.name, 'cobranch/')
        AND (sqlc.narg(push_id)::uuid IS NULL OR b.id IN (
            SELECT (h ->> 'id')::uuid FROM pushes pu, jsonb_array_elements(pu.merged_heads) h
            WHERE pu.id = sqlc.narg(push_id)::uuid AND h ? 'id'))
        AND NOT EXISTS (SELECT 1 FROM merge_requirements r WHERE r.repo_id = b.repo_id AND r.branch = b.name)
        AND NOT EXISTS (SELECT 1 FROM agent_tasks t WHERE t.branch_id = b.id AND t.ended_at IS NULL)
), due AS (
    SELECT c.*, row_number() OVER (PARTITION BY c.repo_id ORDER BY c.due_at, c.id) AS place
    FROM candidates c
    WHERE c.due_at <= @now::timestamptz
)
SELECT d.repo_id, d.name, d.head, (CASE WHEN d.merged THEN 'merged' ELSE 'inactive' END)::text AS cause
FROM due d
WHERE d.place <= @per_repository::bigint
ORDER BY d.repo_id, d.place;

-- MainArchiveSettings reads the archive key of the /cobranch.yaml at a repository's main, null for a file without one
-- or for none, with why the file doesn't parse and whether there is one: what the repository's policy is.
-- name: MainArchiveSettings :one
SELECT (f.settings -> 'archive')::jsonb AS archive, coalesce(f.error, '')::text AS settings_error, (f.blob IS NOT NULL)::boolean AS has_file
FROM branches m LEFT JOIN settings_files f ON f.repo_id = m.repo_id AND f.blob = m.settings_blob
WHERE m.repo_id = @repo_id AND m.name = 'main' AND m.archived_at IS NULL;

-- ArchivedBranchAt finds the branch of a name a push archived at a head: the latest archived so.
-- name: ArchivedBranchAt :one
SELECT id FROM branches WHERE repo_id = @repo_id AND name = @name AND head = @head AND archived_at IS NOT NULL
ORDER BY archived_at DESC, id DESC LIMIT 1;

-- CancelArchivedRuns cancels the runs on an archived branch's ref that haven't ended and were queued by the time its
-- archiving was recorded, saying the branch was archived, and answers each one's job and commit. Runs queued later
-- are a namesake's.
-- name: CancelArchivedRuns :many
UPDATE job_runs r SET state = 'cancelled', reason = 'The branch was archived.', ended_at = now(), lease_until = NULL
FROM jobs j
WHERE j.principal_id = r.job_id AND r.repo_id = @repo_id AND r.ref = @ref AND r.state IN ('waiting', 'queued', 'running')
    AND r.queued_at <= @pushed_at::timestamptz
RETURNING r.id, r.org_id, r.number, r.job_id, j.name AS job_name, r.sha;

-- CancelArchivedTasks cancels the agent tasks on an archived branch that haven't ended and were assigned by the time its
-- archiving was recorded, for whoever archived it, saying the branch was archived, but their own, and answers them.
-- Tasks assigned later were asked in its chat once it was archived, and read it as it was kept.
-- name: CancelArchivedTasks :many
UPDATE agent_tasks SET state = 'cancelled', cancelled_by = @cancelled_by, ended_at = now(), reason = 'The branch was archived.'
WHERE branch_id = @branch_id AND state IN ('queued', 'running', 'waiting') AND agent_id <> @cancelled_by
    AND created_at <= @pushed_at::timestamptz
RETURNING id, org_id, number, kind, repo_id, sha;

-- TasksAtWork lists the agent tasks on a branch that haven't ended, but an agent's own, by number, with whether each
-- is private and who assigned it: those a person's archive cancels once they confirm, and those that hold back the
-- deletion of an archived branch for good.
-- name: TasksAtWork :many
SELECT t.number, t.title, t.state, t.private, t.assigned_by, a.name AS agent_name
FROM agent_tasks t JOIN agents a ON a.principal_id = t.agent_id
WHERE t.branch_id = @branch_id AND t.state IN ('queued', 'running', 'waiting') AND t.agent_id <> @agent_id
ORDER BY t.number;
