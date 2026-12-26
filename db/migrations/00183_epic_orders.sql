-- The order of an epic's issues, which people set by hand
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/epics.mdx, "An epic's page works as Issues
-- does").
-- +goose Up

-- One order for each epic, from the first time someone placed one of its issues. issue_ids holds the epic's issues as
-- they were then: one that joined since isn't in it, and comes last. One that left is ignored.
CREATE TABLE epic_orders (
    epic_id uuid PRIMARY KEY REFERENCES issues (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    issue_ids uuid[] NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1
);
CREATE INDEX epic_orders_org ON epic_orders (org_id);

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON epic_orders FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER bump_version BEFORE UPDATE ON epic_orders FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON epic_orders
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('epic_orders');
-- A visitor reads the order of an epic they read. issue_ids names the epic's private issues too, so never answer it to
-- anyone as it is: only sort by it the issues they read.
SELECT open_to_visitors('epic_orders', 'org_id = (SELECT current_org()) AND epic_id IN (SELECT id FROM issues)');

-- +goose Down
-- Rolling back forgets every order: the audit log keeps them.
DROP TABLE epic_orders;
