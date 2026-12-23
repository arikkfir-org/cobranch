-- A Helm root's pod installs its release through the controller's cluster route, never with a credential of the
-- cluster's own: its token names its root, and the route serves the token only while that root, a Helm root, runs
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "The cluster route").
-- +goose Up
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes', 'helm'));
-- root_id is the root whose pod holds the token; null for a token an older version made, which no route serves.
ALTER TABLE delivery_tokens ADD COLUMN root_id uuid REFERENCES delivery_roots (id) ON DELETE CASCADE;
CREATE INDEX delivery_tokens_root ON delivery_tokens (root_id);

-- +goose Down
-- Rolling back forgets which root each token is for; a Helm root that hasn't ended fails, and every Helm root is kept
-- as a Kubernetes root's history.
DROP INDEX delivery_tokens_root;
ALTER TABLE delivery_tokens DROP COLUMN root_id;
UPDATE delivery_roots SET state = 'failed', reason = 'Cobranch was rolled back to a version without Helm releases', ended_at = now(),
    lease_until = NULL
WHERE kind = 'helm' AND state NOT IN ('succeeded', 'failed', 'skipped');
UPDATE delivery_roots SET kind = 'kubernetes' WHERE kind = 'helm';
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_kind_check,
    ADD CONSTRAINT delivery_roots_kind_check CHECK (kind IN ('terraform', 'kubernetes'));
