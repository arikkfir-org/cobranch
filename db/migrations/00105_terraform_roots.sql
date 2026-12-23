-- Delivery plans and applies Terraform roots before it renders an environment's Kubernetes ones
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "Terraform
-- roots"). A delivery keeps what its pod runs: the image, the command, the workspace, the commit and its Terraform
-- roots, in order, as its claim planned them. An environment keeps the same of the last delivery that may have applied
-- there, which its drift looks plan again and its teardown destroys, with how often it is planned for drift, as the
-- default branch's /cobranch.yaml says (null leaves it to the installation), and when it last was. An environment of
-- Terraform roots alone has no namespace, so the rule of one environment a namespace leaves those out.

-- +goose Up

ALTER TABLE deliveries ADD COLUMN terraform jsonb;
ALTER TABLE environments
    ADD COLUMN terraform jsonb,
    ADD COLUMN terraform_drift_interval_seconds integer CHECK (terraform_drift_interval_seconds > 0),
    ADD COLUMN terraform_observed_at timestamptz;

DROP INDEX environments_namespace;
CREATE UNIQUE INDEX environments_namespace
    ON environments (COALESCE(cluster_secret_id, '00000000-0000-0000-0000-000000000000'::uuid), namespace)
    WHERE deleted_at IS NULL AND namespace <> '';

-- What a delivery's pod reported of one of its Terraform roots: where it stands, what its plan would add, change and
-- destroy, and each resource it would touch, by address, actions and the names of the attributes that change, never
-- their values. apply_started stays true once the root began to apply or destroy: a delivery that fails after that
-- may have changed part of what the root manages, so nothing tries it again by itself.
CREATE TABLE delivery_terraform_roots (
    delivery_id uuid NOT NULL REFERENCES deliveries (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name text NOT NULL,
    position integer NOT NULL,
    state text NOT NULL CHECK (state IN ('unchanged', 'planned', 'applying', 'applied', 'destroying', 'destroyed', 'failed')),
    apply_started boolean NOT NULL DEFAULT false,
    add_count integer NOT NULL DEFAULT 0 CHECK (add_count >= 0),
    change_count integer NOT NULL DEFAULT 0 CHECK (change_count >= 0),
    destroy_count integer NOT NULL DEFAULT 0 CHECK (destroy_count >= 0),
    resources jsonb NOT NULL DEFAULT '[]',
    reported_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (delivery_id, name)
);
CREATE INDEX delivery_terraform_roots_org ON delivery_terraform_roots (org_id);

SELECT isolate_organization('delivery_terraform_roots');
SELECT close_to_visitors('delivery_terraform_roots');

-- +goose Down

-- The index keeps leaving out environments without a namespace: those this version made of Terraform roots alone
-- stay, and two of them would break the index as it was.
DROP TABLE delivery_terraform_roots;
DROP INDEX environments_namespace;
CREATE UNIQUE INDEX environments_namespace
    ON environments (COALESCE(cluster_secret_id, '00000000-0000-0000-0000-000000000000'::uuid), namespace)
    WHERE deleted_at IS NULL AND namespace <> '';
ALTER TABLE environments DROP COLUMN terraform_observed_at, DROP COLUMN terraform_drift_interval_seconds, DROP COLUMN terraform;
ALTER TABLE deliveries DROP COLUMN terraform;
