-- A delivery's page lists a Terraform root's outputs
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "How an
-- apply ended"). How the apply ended for each resource is kept with the resource, in resources.

-- +goose Up
-- The root's outputs, each with its name, whether Terraform marks it sensitive and, unless it does, its value as text.
ALTER TABLE delivery_terraform_roots ADD COLUMN outputs jsonb NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE delivery_terraform_roots DROP COLUMN outputs;
