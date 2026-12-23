-- Live delivery logs: each change to a delivery's root names the delivery's organization and repository on channel
-- cobranch_changes (00066) as its transaction commits. A delivery's log stream wakes on it. It then reads the roots
-- again, and starts or stops following each root's pod
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.mdx, "Deliveries"). A root has
-- no repository column, so it names both through its delivery, as an environment's objects do (00074).

-- +goose Up

-- +goose StatementBegin
-- notify_delivery_root_changes notifies cobranch_changes with the organization and the repository of the delivery
-- whose root changed. A root deleted with its delivery names nothing: the delivery's own row notified.
CREATE FUNCTION notify_delivery_root_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    org uuid;
    repo uuid;
BEGIN
    SELECT d.org_id, d.repo_id INTO org, repo FROM deliveries d WHERE d.id = COALESCE(NEW.delivery_id, OLD.delivery_id);
    IF org IS NOT NULL THEN
        PERFORM pg_notify('cobranch_changes', org::text);
        PERFORM pg_notify('cobranch_changes', repo::text);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON delivery_roots
    FOR EACH ROW EXECUTE FUNCTION notify_delivery_root_changes();

-- +goose Down

DROP TRIGGER notify_changes ON delivery_roots;
DROP FUNCTION notify_delivery_root_changes();
