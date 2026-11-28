-- DueBranches lists at most @per_repository of the live branches of each repository of a live organization that its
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
    WHERE b.archived_at IS NULL AND b.name <> 'main'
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
