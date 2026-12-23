-- An environment's published images are looked at again between deliveries: every tag its last delivery of a commit
-- published is compared with the digest that delivery recorded for it, and one that is missing or holds another
-- digest is copied again
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx, "Drift").

-- +goose Up
-- images_delivery_id is the delivery of a commit whose image roots the environment holds, the last to succeed with
-- any: a look reads what it planned and the digests its pods reported, so neither is kept twice. Null for an
-- environment that publishes no image. images_drift_interval_seconds is how often its target has them looked at,
-- null to leave it to the installation, images_observed_at when they last were, and images_drifted whether the last
-- look at an environment in dry mode found a tag that lacks its image.
ALTER TABLE environments
    ADD COLUMN images_delivery_id uuid REFERENCES deliveries (id) ON DELETE SET NULL,
    ADD COLUMN images_drift_interval_seconds integer CHECK (images_drift_interval_seconds > 0),
    ADD COLUMN images_observed_at timestamptz,
    ADD COLUMN images_drifted boolean NOT NULL DEFAULT false;
CREATE INDEX environments_images_delivery ON environments (images_delivery_id) WHERE images_delivery_id IS NOT NULL;

-- +goose Down
-- Rolling back stops the looks: the images stay where they are, and the next delivery of a commit copies what is
-- missing, as before.
DROP INDEX environments_images_delivery;
ALTER TABLE environments DROP COLUMN images_drifted, DROP COLUMN images_observed_at, DROP COLUMN images_drift_interval_seconds,
    DROP COLUMN images_delivery_id;
