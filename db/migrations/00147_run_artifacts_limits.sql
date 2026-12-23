-- Run artifacts count against limits: an organization's, and the installation's
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-artifacts.mdx, "Limits").
-- +goose Up

-- The installation's limits, in bytes: what each organization may keep, and what all of them may together. NULL takes
-- the built-in default, which caps nothing.
ALTER TABLE installation_settings
    ADD COLUMN run_artifacts_per_organization bigint CHECK (run_artifacts_per_organization >= 0),
    ADD COLUMN run_artifacts_total bigint CHECK (run_artifacts_total >= 0);

-- An organization's own limit; NULL takes the installation's.
ALTER TABLE organization_limits ADD COLUMN max_run_artifacts_bytes bigint CHECK (max_run_artifacts_bytes >= 0);

-- +goose StatementBegin
-- notify_run_artifact_changes notifies cobranch_changes with the organization of the artifact's run, whose usage the
-- artifact changes. The table has no org_id of its own; an artifact deleted with its run names nobody.
CREATE FUNCTION notify_run_artifact_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    org uuid;
BEGIN
    SELECT j.org_id INTO org FROM job_runs j WHERE j.id = COALESCE(NEW.run_id, OLD.run_id);
    IF org IS NOT NULL THEN
        PERFORM pg_notify('cobranch_changes', org::text);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON run_artifacts
    FOR EACH ROW EXECUTE FUNCTION notify_run_artifact_changes();

-- +goose Down
DROP TRIGGER notify_changes ON run_artifacts;
DROP FUNCTION notify_run_artifact_changes();
ALTER TABLE organization_limits DROP COLUMN max_run_artifacts_bytes;
ALTER TABLE installation_settings
    DROP COLUMN run_artifacts_per_organization,
    DROP COLUMN run_artifacts_total;
