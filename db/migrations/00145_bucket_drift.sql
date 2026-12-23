-- The files an environment published to its bucket are looked at again between deliveries: every object its last
-- delivery of a commit published is compared with its file in the artifact that delivery took, and one that is
-- missing or changed is written again
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.mdx, "Drift").

-- +goose Up
-- buckets_delivery_id is the delivery of a commit whose bucket roots the environment holds, the last to succeed with
-- any: a look reads what it planned and the runs it took its artifacts from, which stay kept for it. Null for an
-- environment that publishes no files. buckets_drift_interval_seconds is how often its target has them looked at,
-- null to leave it to the installation, and buckets_observed_at when they last were.
ALTER TABLE environments
    ADD COLUMN buckets_delivery_id uuid REFERENCES deliveries (id) ON DELETE SET NULL,
    ADD COLUMN buckets_drift_interval_seconds integer CHECK (buckets_drift_interval_seconds > 0),
    ADD COLUMN buckets_observed_at timestamptz;
CREATE INDEX environments_buckets_delivery ON environments (buckets_delivery_id) WHERE buckets_delivery_id IS NOT NULL;

-- +goose Down
-- Rolling back stops the looks: the objects stay where they are, and the next delivery of a commit writes what is
-- missing, as before.
DROP INDEX environments_buckets_delivery;
ALTER TABLE environments DROP COLUMN buckets_observed_at, DROP COLUMN buckets_drift_interval_seconds, DROP COLUMN buckets_delivery_id;
