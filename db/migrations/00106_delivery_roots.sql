-- A delivery runs each of its roots in a pod of its own, the controller starting a root once the roots it depends on
-- succeeded (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx,
-- "Roots as a graph"). A delivery keeps its roots as its claim planned them, each with what it depends on and where
-- it stands; a Kubernetes root keeps the render its pod uploaded, which the controller applies as that root's turn
-- comes. Several pods of one delivery run at once, so a delivery holds a token a pod.

-- +goose Up

-- roots_planned is whether the delivery's claim planned its roots: one a controller of an older version claimed has
-- one pod for all of them, and is followed as that version did.
ALTER TABLE deliveries ADD COLUMN roots_planned boolean NOT NULL DEFAULT false;

-- One root of a delivery: its pod's key, its name among the delivery's roots, what runs it, its place in the order
-- the delivery planned, the names of the roots that must succeed before it starts, and where it stands. A root is
-- skipped when one it depends on didn't succeed. lease_until holds a root that applies for one controller.
CREATE TABLE delivery_roots (
    id uuid PRIMARY KEY,
    delivery_id uuid NOT NULL REFERENCES deliveries (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('terraform', 'kubernetes')),
    position integer NOT NULL CHECK (position >= 0),
    depends_on text[] NOT NULL DEFAULT '{}',
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'running', 'applying', 'succeeded', 'failed', 'skipped')),
    reason text NOT NULL DEFAULT '',
    manifests bytea CHECK (length(manifests) <= 16777216),
    started_at timestamptz,
    ended_at timestamptz,
    lease_until timestamptz,
    UNIQUE (delivery_id, name)
);
CREATE INDEX delivery_roots_org ON delivery_roots (org_id);
-- The roots that still hold a render: few, since a delivery's roots forget theirs once it no longer renders.
CREATE INDEX delivery_roots_rendered ON delivery_roots (delivery_id) WHERE manifests IS NOT NULL;

SELECT isolate_organization('delivery_roots');
SELECT close_to_visitors('delivery_roots');

ALTER TABLE delivery_tokens DROP CONSTRAINT delivery_tokens_pkey;
ALTER TABLE delivery_tokens DROP CONSTRAINT delivery_tokens_token_hash_key;
ALTER TABLE delivery_tokens ADD PRIMARY KEY (token_hash);
CREATE INDEX delivery_tokens_delivery ON delivery_tokens (delivery_id);

-- +goose Down

-- A delivery holds one token again: its newest stays.
DELETE FROM delivery_tokens t USING delivery_tokens newer
WHERE newer.delivery_id = t.delivery_id AND (newer.created_at, newer.token_hash) > (t.created_at, t.token_hash);
DROP INDEX delivery_tokens_delivery;
ALTER TABLE delivery_tokens DROP CONSTRAINT delivery_tokens_pkey;
ALTER TABLE delivery_tokens ADD PRIMARY KEY (delivery_id);
ALTER TABLE delivery_tokens ADD CONSTRAINT delivery_tokens_token_hash_key UNIQUE (token_hash);
DROP TABLE delivery_roots;
ALTER TABLE deliveries DROP COLUMN roots_planned;
