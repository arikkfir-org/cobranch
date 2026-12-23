-- A merge waits for the incoming branch's review comments to be resolved, unless /cobranch.yaml says otherwise
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx, "Merge requirements").

-- +goose Up
-- resolved_threads is whether a merge into the branch needs every review comment of the incoming branch resolved.
ALTER TABLE merge_requirements ADD COLUMN resolved_threads boolean NOT NULL DEFAULT true;

-- A branch's open review comments, which its status counts.
CREATE INDEX chat_threads_open_review ON chat_threads (branch_id) WHERE review_id IS NOT NULL AND resolved_at IS NULL;

-- A branch that stood Ready with a review's comment open no longer does: stored statuses aren't worked out again until
-- a branch's next change, and the Git servers' sweep queues every Ready branch whose auto-merge is on. Each such branch
-- into main, or into a branch /cobranch.yaml names, is Blocked by the new check, as code.Evaluate would say, and its
-- queued merge is dropped; resolving its last comment makes it Ready again.
WITH held AS (
    UPDATE branches b SET status = 'blocked',
        checks = (CASE WHEN jsonb_typeof(b.checks) = 'array' THEN b.checks ELSE '[]'::jsonb END)
            || jsonb_build_array(jsonb_build_object('kind', 'threads', 'count', t.open_count, 'met', false))
    FROM (SELECT branch_id, count(*)::integer AS open_count FROM chat_threads
          WHERE review_id IS NOT NULL AND resolved_at IS NULL AND branch_id IS NOT NULL GROUP BY branch_id) t
    WHERE b.id = t.branch_id AND b.status = 'ready' AND b.archived_at IS NULL
      AND (b.base = 'main' OR EXISTS (SELECT 1 FROM merge_requirements r WHERE r.repo_id = b.repo_id AND r.branch = b.base))
    RETURNING b.id
)
UPDATE auto_merges a SET queued_head = NULL, claimed_until = NULL FROM held h WHERE a.branch_id = h.id AND a.queued_head IS NOT NULL;

-- +goose Down
DROP INDEX chat_threads_open_review;
ALTER TABLE merge_requirements DROP COLUMN resolved_threads;
