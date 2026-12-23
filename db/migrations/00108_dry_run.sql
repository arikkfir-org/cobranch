-- An environment in dry mode observes its roots and applies nothing
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "Dry mode").
-- Whether a delivery is dry is settled as it is claimed, from what the default branch's /cobranch.yaml says of its
-- environment then, and holds until it ends; the environment keeps whether its last delivery was, which a teardown
-- reads to destroy nothing of one that never applied, and what its looks last found of each side: whether its
-- Terraform roots' plans hold changes, and whether its cluster differs from its render.

-- +goose Up

ALTER TABLE deliveries ADD COLUMN dry_run boolean NOT NULL DEFAULT false;
ALTER TABLE environments ADD COLUMN dry_run boolean NOT NULL DEFAULT false,
    ADD COLUMN terraform_drifted boolean NOT NULL DEFAULT false,
    ADD COLUMN kubernetes_drifted boolean NOT NULL DEFAULT false;

-- +goose Down

ALTER TABLE environments DROP COLUMN dry_run, DROP COLUMN terraform_drifted, DROP COLUMN kubernetes_drifted;
ALTER TABLE deliveries DROP COLUMN dry_run;
