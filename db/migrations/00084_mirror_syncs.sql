-- The reconciler and drift (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx,
-- "Push-on-update and the reconciler", "Drift and repair"): a mirror in sync is due again after the reconcile
-- interval, its sync compares what the remote holds with what the last one left there, and each sync that did or
-- found something leaves a row of history.
-- +goose Up

-- remote_refs is what the mirror's last listing of its remote found, a map of ref to SHA: what the last sync left
-- there, against which the next one tells what someone else wrote. NULL until the remote was listed. due_trigger is
-- what made the mirror due: a change to its repository's refs (push), the reconciler (reconcile), a person's Sync now
-- (request), or a change to the mirror itself (change).
ALTER TABLE mirrors
    ADD COLUMN remote_refs jsonb,
    ADD COLUMN due_trigger text NOT NULL DEFAULT 'change' CHECK (due_trigger IN ('push', 'reconcile', 'request', 'change'));

-- Mirrors in sync were due nothing until their repository changed: each is now due its first check within the default
-- interval, spread so that they don't all sync at once.
UPDATE mirrors SET due_at = now() + random() * interval '15 minutes', due_trigger = 'reconcile'
WHERE state = 'active' AND due_at IS NULL;

-- A sync of a mirror that pushed, found drift, failed or was left waiting: what made it due, the generation of its
-- repository it carried, how many refs it created, moved and deleted on the remote, the drift it found there, a list
-- of {ref, expected, found}, and how it ended, with the reason of one that failed or waits. The mirror worker writes
-- the rows, so they aren't audited, and drops a mirror's rows after 30 days.
CREATE TABLE mirror_syncs (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    mirror_id uuid NOT NULL REFERENCES mirrors (id) ON DELETE CASCADE,
    trigger text NOT NULL CHECK (trigger IN ('push', 'reconcile', 'request', 'change')),
    generation bigint NOT NULL,
    started_at timestamptz NOT NULL,
    finished_at timestamptz NOT NULL DEFAULT now(),
    created_count integer NOT NULL DEFAULT 0,
    moved_count integer NOT NULL DEFAULT 0,
    deleted_count integer NOT NULL DEFAULT 0,
    drift jsonb NOT NULL DEFAULT '[]',
    result text NOT NULL CHECK (result IN ('synced', 'failed', 'waiting')),
    reason text
);
CREATE INDEX mirror_syncs_mirror ON mirror_syncs (mirror_id, finished_at DESC, id DESC);

SELECT isolate_organization('mirror_syncs');

-- +goose Down
DROP TABLE mirror_syncs;
UPDATE mirrors SET due_at = NULL WHERE due_trigger = 'reconcile' AND sync = 'in_sync';
ALTER TABLE mirrors
    DROP COLUMN due_trigger,
    DROP COLUMN remote_refs;
