-- Delivery reconciles an environment as an operator does: it compares what the environment's cluster holds with its
-- last render every drift interval, applies the render again when they differ, tries a failed delivery again with a
-- growing delay, and gives up after the installation's retries, in error, until a new commit or a member's Sync now
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "The state
-- machine"). An environment keeps what that takes: error beside Synced and Out of sync, how many of its deliveries
-- failed in a row and why the last did, when the next try is due, when it was last compared, and how often its target
-- has it compared, as the default branch's /cobranch.yaml says (null leaves it to the installation). A delivery says
-- when drift or a retry queued it.

-- +goose Up

ALTER TABLE environments DROP CONSTRAINT environments_sync_check;
ALTER TABLE environments ADD CONSTRAINT environments_sync_status_check CHECK (sync_status IN ('synced', 'out_of_sync', 'error'));
ALTER TABLE environments
    ADD COLUMN failure_count integer NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    ADD COLUMN failure_reason text NOT NULL DEFAULT '',
    ADD COLUMN retry_at timestamptz,
    ADD COLUMN observed_at timestamptz,
    ADD COLUMN drift_interval_seconds integer CHECK (drift_interval_seconds > 0);

ALTER TABLE deliveries DROP CONSTRAINT deliveries_trigger_check;
ALTER TABLE deliveries ADD CONSTRAINT deliveries_trigger_check CHECK (trigger IN ('push', 'redeliver', 'resume', 'schedule', 'drift', 'retry'));

-- +goose Down

UPDATE deliveries SET trigger = 'schedule' WHERE trigger IN ('drift', 'retry');
ALTER TABLE deliveries DROP CONSTRAINT deliveries_trigger_check;
ALTER TABLE deliveries ADD CONSTRAINT deliveries_trigger_check CHECK (trigger IN ('push', 'redeliver', 'resume', 'schedule'));

ALTER TABLE environments
    DROP COLUMN drift_interval_seconds,
    DROP COLUMN observed_at,
    DROP COLUMN retry_at,
    DROP COLUMN failure_reason,
    DROP COLUMN failure_count;
UPDATE environments SET sync_status = 'out_of_sync' WHERE sync_status = 'error';
ALTER TABLE environments DROP CONSTRAINT environments_sync_status_check;
ALTER TABLE environments ADD CONSTRAINT environments_sync_check CHECK (sync_status IN ('synced', 'out_of_sync'));
