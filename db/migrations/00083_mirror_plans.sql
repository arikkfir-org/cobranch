-- A mirror's first sync onto a remote that already holds history waits for a person
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Rollout"): the mirror
-- worker leaves the mirror waiting, with the plan it would carry out, and syncs only once someone confirms that plan.
-- +goose Up

-- plan is what the first sync would do on the remote, as the worker last found it: a list of {ref, old, new}. plan_id
-- names what of the remote that plan overwrites, and confirmed_plan_id the plan someone confirmed, which the next sync
-- carries out if the remote still holds the same.
ALTER TABLE mirrors
    DROP CONSTRAINT mirrors_state_check,
    ADD CONSTRAINT mirrors_state_check CHECK (state IN ('waiting', 'active', 'paused')),
    ADD COLUMN plan jsonb,
    ADD COLUMN plan_id text,
    ADD COLUMN confirmed_plan_id text;

-- +goose Down
UPDATE mirrors SET state = 'paused', due_at = NULL WHERE state = 'waiting';
ALTER TABLE mirrors
    DROP COLUMN confirmed_plan_id,
    DROP COLUMN plan_id,
    DROP COLUMN plan,
    DROP CONSTRAINT mirrors_state_check,
    ADD CONSTRAINT mirrors_state_check CHECK (state IN ('active', 'paused'));
