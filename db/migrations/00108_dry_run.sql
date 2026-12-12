-- An environment in dry mode observes its roots and applies nothing
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.md, "Dry mode").
-- Whether a delivery is dry is settled as it is claimed, from what the default branch's /cobranch.yaml says of its
-- environment then, and holds until it ends; the environment keeps whether its last delivery was, which a teardown
-- reads to destroy nothing of one that never applied.

-- +goose Up

ALTER TABLE deliveries ADD COLUMN dry_run boolean NOT NULL DEFAULT false;
ALTER TABLE environments ADD COLUMN dry_run boolean NOT NULL DEFAULT false;

-- +goose Down

ALTER TABLE environments DROP COLUMN dry_run;
ALTER TABLE deliveries DROP COLUMN dry_run;
