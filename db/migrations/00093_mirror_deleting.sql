-- A mirror whose host's adapter applied something to its remote is deleted in two steps
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Security and failure
-- modes"): it turns deleting, syncs no more, and the mirror worker has the adapter undo what it applied, or archive the
-- remote when its repository goes with its organization, before it deletes the row. A GitHub mirror is the one so far.
-- +goose Up
ALTER TABLE mirrors
    DROP CONSTRAINT mirrors_state_check,
    ADD CONSTRAINT mirrors_state_check CHECK (state IN ('waiting', 'active', 'paused', 'deleting'));

-- +goose Down
-- Rolling back deletes the mirrors being deleted, with their principals: their remotes keep what Cobranch applied.
DELETE FROM mirrors WHERE state = 'deleting';
ALTER TABLE mirrors
    DROP CONSTRAINT mirrors_state_check,
    ADD CONSTRAINT mirrors_state_check CHECK (state IN ('waiting', 'active', 'paused'));
