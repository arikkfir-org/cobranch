-- The mirror worker's claim on a mirror (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx,
-- "A sync"): a worker syncs a due mirror under a lease, so one that dies mid-sync loses nothing, and counts its
-- attempts since the last sync that carried what the repository held, which space its retries.
-- +goose Up

-- lease_until is when the claim of the worker syncing the mirror ends, NULL while none syncs it; attempts counts the
-- syncs that failed since the last that succeeded.
ALTER TABLE mirrors
    ADD COLUMN lease_until timestamptz,
    ADD COLUMN attempts integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE mirrors
    DROP COLUMN attempts,
    DROP COLUMN lease_until;
