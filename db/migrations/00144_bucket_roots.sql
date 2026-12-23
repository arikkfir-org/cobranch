-- A delivery publishes the files a job kept as a run artifact to its environment's bucket, each bucket root in a pod
-- of its own (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.mdx). A
-- delivery keeps what its pods publish: the commit, and each root's artifact, bucket, rules and credentials, as its
-- claim planned them.

-- +goose Up
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes', 'helm', 'image', 'bucket'));
ALTER TABLE deliveries ADD COLUMN buckets jsonb;
-- Whether the last dry delivery found an object its bucket roots would write.
ALTER TABLE environments ADD COLUMN buckets_drifted boolean NOT NULL DEFAULT false;

-- What a delivery's pod reported of one of its bucket roots: where it stands, the artifact it publishes, where to,
-- how many objects it found in each state (counts), and the objects it wrote or would write, the first of them
-- (objects), each by key with what the pod did there.
CREATE TABLE delivery_bucket_roots (
    delivery_id uuid NOT NULL REFERENCES deliveries (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name text NOT NULL,
    position integer NOT NULL,
    state text NOT NULL CHECK (state IN ('publishing', 'published', 'unchanged', 'pending', 'failed')),
    source text NOT NULL,
    destination text NOT NULL,
    counts jsonb NOT NULL DEFAULT '{}',
    objects jsonb NOT NULL DEFAULT '[]',
    reported_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (delivery_id, name)
);
CREATE INDEX delivery_bucket_roots_org ON delivery_bucket_roots (org_id);

SELECT isolate_organization('delivery_bucket_roots');
SELECT close_to_visitors('delivery_bucket_roots');

-- +goose Down
-- Rolling back forgets what bucket roots published; one that hasn't ended fails, and its delivery with it once its
-- controller looks, and every bucket root's row goes, since no older version knows the kind.
DROP TABLE delivery_bucket_roots;
ALTER TABLE environments DROP COLUMN buckets_drifted;
ALTER TABLE deliveries DROP COLUMN buckets;
DELETE FROM delivery_roots WHERE kind = 'bucket';
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes', 'helm', 'image'));
