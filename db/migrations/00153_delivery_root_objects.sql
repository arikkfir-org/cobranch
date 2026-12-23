-- A delivery's page says what a Kubernetes or Helm root's apply did to each object
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "What an apply did"): the
-- environment's inventory holds what it holds now, and nothing of an object a delivery pruned.

-- +goose Up
-- The objects the root's apply touched, each with its group, version, kind, namespace, name and action: created,
-- configured, unchanged or pruned.
ALTER TABLE delivery_roots ADD COLUMN objects jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE delivery_roots DROP COLUMN objects;
