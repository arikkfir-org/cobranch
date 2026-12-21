-- Run artifacts count against limits: an organization's, and the installation's
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-artifacts.md, "Limits").
-- +goose Up

-- The installation's limits, in bytes: what each organization may keep, and what all of them may together. NULL takes
-- the built-in default, which caps nothing.
ALTER TABLE installation_settings
    ADD COLUMN run_artifacts_per_organization bigint CHECK (run_artifacts_per_organization >= 0),
    ADD COLUMN run_artifacts_total bigint CHECK (run_artifacts_total >= 0);

-- An organization's own limit; NULL takes the installation's.
ALTER TABLE organization_limits ADD COLUMN max_run_artifacts_bytes bigint CHECK (max_run_artifacts_bytes >= 0);

-- +goose Down
ALTER TABLE organization_limits DROP COLUMN max_run_artifacts_bytes;
ALTER TABLE installation_settings
    DROP COLUMN run_artifacts_per_organization,
    DROP COLUMN run_artifacts_total;
