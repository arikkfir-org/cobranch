-- Issue views: the views people save of an organization's issues, and the views each person pins
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Saved views").
-- +goose Up

-- A view that someone saved. A personal view belongs to its owner alone. A shared view belongs to the organization.
-- The definition holds the layout, the filter, the grouping, the sort and the properties shown, as the API takes them.
-- The owner may be deleted: a shared view then stays, and a personal one goes.
CREATE TABLE issue_views (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    owner_id uuid REFERENCES principals (id) ON DELETE SET NULL,
    shared boolean NOT NULL DEFAULT false,
    name text NOT NULL,
    definition jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1
);
CREATE INDEX issue_views_owner ON issue_views (org_id, owner_id);

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON issue_views FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER bump_version BEFORE UPDATE ON issue_views FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON issue_views
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

-- +goose StatementBegin
-- drop_ownerless_view deletes a personal view whose owner was deleted. Nobody else may read it.
CREATE FUNCTION drop_ownerless_view() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM issue_views WHERE id = NEW.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER drop_ownerless_view AFTER UPDATE OF owner_id ON issue_views
    FOR EACH ROW WHEN (NEW.owner_id IS NULL AND NOT NEW.shared) EXECUTE FUNCTION drop_ownerless_view();

-- The views each person pinned, which the Console shows under Issues in the sidebar.
CREATE TABLE issue_view_pins (
    principal_id uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    view_id uuid NOT NULL REFERENCES issue_views (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    pinned_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (principal_id, view_id)
);
CREATE INDEX issue_view_pins_view ON issue_view_pins (view_id);

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON issue_view_pins FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON issue_view_pins
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('issue_views');
SELECT isolate_organization('issue_view_pins');
SELECT close_to_visitors('issue_views');
SELECT close_to_visitors('issue_view_pins');

-- +goose Down
-- Rolling back forgets every saved view and every pin. The audit log keeps them.
DROP TABLE issue_view_pins;
DROP TABLE issue_views;
DROP FUNCTION drop_ownerless_view();
