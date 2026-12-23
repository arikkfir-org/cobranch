-- Archived branches: a branch whose ref is removed is archived, never deleted, so its row says when it was archived, who
-- archived it and why, and where the default branch stood then
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Data model"). The
-- row already outlived its ref, as a deleted branch; only its columns' names said otherwise. PostgreSQL carries the new
-- names into the indexes' conditions by itself.
--
-- A server of the release before this one names the old columns, so its queries on them fail from this migration
-- until that server is replaced, as with 00079's renames
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/architecture.mdx).

-- +goose Up

ALTER TABLE branches RENAME COLUMN deleted_at TO archived_at;
ALTER TABLE branches RENAME COLUMN deleted_by TO archived_by;
ALTER TABLE branches RENAME CONSTRAINT branches_deleted_by_fkey TO branches_archived_by_fkey;
ALTER INDEX branches_deleted RENAME TO branches_archived;

-- Why it was archived: someone asked Cobranch to (request), or a client's push deleted its ref (push); NULL while it
-- lives. And the default branch's tip when it was archived, which a branch archived unmerged shows its changes
-- against; NULL while it lives, and when the repository had no default branch then.
ALTER TABLE branches
    ADD COLUMN archive_cause text CHECK (archive_cause IN ('request', 'push')),
    ADD COLUMN archived_base text;

-- Branches deleted before now take both from the pushes: the cause from the push that deleted the ref at the branch's
-- head, the latest of them made by the time the row was marked (a minute's slack for the server's clock against the
-- database's), and the tip from the last push that moved the default branch by then. A deletion whose push is gone
-- reads as a push.
WITH removals AS (
    SELECT b.id, r.transport, coalesce(r.committed_at, b.archived_at) AS removed_at
    FROM branches b LEFT JOIN LATERAL (
        SELECT p.transport, p.committed_at FROM pushes p, jsonb_array_elements(p.ref_updates) u
        WHERE p.repo_id = b.repo_id AND p.committed_at <= b.archived_at + interval '1 minute'
            AND u ->> 'name' = 'refs/heads/' || b.name AND u ->> 'old' = b.head
            AND u ->> 'new' = '0000000000000000000000000000000000000000'
        ORDER BY p.committed_at DESC LIMIT 1) r ON true
    WHERE b.archived_at IS NOT NULL
)
UPDATE branches b SET
    archive_cause = CASE WHEN r.transport = 'api' THEN 'request' ELSE 'push' END,
    archived_base = (SELECT u ->> 'new' FROM pushes p, jsonb_array_elements(p.ref_updates) u
        WHERE p.repo_id = b.repo_id AND p.committed_at <= r.removed_at AND u ->> 'name' = 'refs/heads/main'
            AND u ->> 'new' <> '0000000000000000000000000000000000000000'
        ORDER BY p.committed_at DESC LIMIT 1)
FROM removals r WHERE r.id = b.id;

ALTER TABLE branches ADD CONSTRAINT branches_archive_cause CHECK ((archived_at IS NULL) = (archive_cause IS NULL));

-- A repository's archived branches, latest archived first, as their list pages through them.
CREATE INDEX branches_archived_recent ON branches (repo_id, archived_at DESC, id DESC) WHERE archived_at IS NOT NULL;

-- +goose Down
-- Rolling back forgets why each branch was archived and where the default branch stood; when and who stay, under
-- their older names.
DROP INDEX branches_archived_recent;
ALTER TABLE branches DROP CONSTRAINT branches_archive_cause;
ALTER TABLE branches DROP COLUMN archived_base, DROP COLUMN archive_cause;
ALTER INDEX branches_archived RENAME TO branches_deleted;
ALTER TABLE branches RENAME CONSTRAINT branches_archived_by_fkey TO branches_deleted_by_fkey;
ALTER TABLE branches RENAME COLUMN archived_by TO deleted_by;
ALTER TABLE branches RENAME COLUMN archived_at TO deleted_at;
