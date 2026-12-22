-- A merge waits for the incoming branch's review comments to be resolved, unless /cobranch.yaml says otherwise
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.md, "Merge requirements").

-- +goose Up
-- resolved_threads is whether a merge into the branch needs every review comment of the incoming branch resolved.
ALTER TABLE merge_requirements ADD COLUMN resolved_threads boolean NOT NULL DEFAULT true;

-- A branch's open review comments, which its status counts.
CREATE INDEX chat_threads_open_review ON chat_threads (branch_id) WHERE review_id IS NOT NULL AND resolved_at IS NULL;

-- +goose Down
DROP INDEX chat_threads_open_review;
ALTER TABLE merge_requirements DROP COLUMN resolved_threads;
