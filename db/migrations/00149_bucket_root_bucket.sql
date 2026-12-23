-- An environment may name several buckets, and each bucket root says which it publishes to
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.mdx, "Several buckets").

-- +goose Up
-- bucket is the name of the bucket a root published to, among its environment's; empty where the environment names
-- one bucket alone.
ALTER TABLE delivery_bucket_roots ADD COLUMN bucket text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE delivery_bucket_roots DROP COLUMN bucket;
