-- A delivery copies the images its image roots name to its environment's registry, each root in a pod of its own
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/image-delivery.mdx). A delivery keeps what
-- its pods copy: the commit, and each root's source, destinations and credentials, as its claim planned them.

-- +goose Up
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes', 'helm', 'image'));
ALTER TABLE deliveries ADD COLUMN images jsonb;

-- What a delivery's pod reported of one of its image roots: where it stands, the source it copies with the digest
-- the source's registry answered for it, and each destination, by reference, with the digest it holds now and what
-- the pod did there. A dry delivery's root is pending when a destination lacks the source's digest.
CREATE TABLE delivery_image_roots (
    delivery_id uuid NOT NULL REFERENCES deliveries (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name text NOT NULL,
    position integer NOT NULL,
    state text NOT NULL CHECK (state IN ('copying', 'published', 'unchanged', 'pending', 'failed')),
    source text NOT NULL,
    source_digest text NOT NULL DEFAULT '',
    destinations jsonb NOT NULL DEFAULT '[]',
    reported_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (delivery_id, name)
);
CREATE INDEX delivery_image_roots_org ON delivery_image_roots (org_id);

SELECT isolate_organization('delivery_image_roots');
SELECT close_to_visitors('delivery_image_roots');

-- +goose Down
-- Rolling back forgets what image roots copied; one that hasn't ended fails, and its delivery with it once its
-- controller looks, and every image root's row goes, since no older version knows the kind.
DROP TABLE delivery_image_roots;
ALTER TABLE deliveries DROP COLUMN images;
DELETE FROM delivery_roots WHERE kind = 'image';
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes', 'helm'));
