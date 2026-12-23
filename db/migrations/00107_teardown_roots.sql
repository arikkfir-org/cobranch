-- A teardown takes an environment's roots apart in the reverse of the order they deliver in: what depends on a root
-- goes before the root does (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx,
-- "Roots as a graph"). So an environment's inventory says which root applied each object, and a teardown keeps its
-- roots in delivery_roots as a delivery does: in the order it takes them apart, one at a time, a Terraform root in a
-- pod that destroys it and a Kubernetes root by deleting its objects. They name no dependencies: their order holds
-- them.

-- +goose Up

-- root is the name of the root whose apply last held the object; empty for one applied before roots applied apart.
ALTER TABLE environment_objects ADD COLUMN root text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE environment_objects DROP COLUMN root;
