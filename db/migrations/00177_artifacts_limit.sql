-- Artifacts count against a limit of the organization's
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx, "Limits").
-- +goose Up

-- The installation's limit, in bytes, of what each organization's artifacts take; NULL takes the built-in default.
ALTER TABLE installation_settings
    ADD COLUMN artifacts_per_organization bigint CHECK (artifacts_per_organization >= 0);

-- An organization's own limit; NULL takes the installation's.
ALTER TABLE organization_limits ADD COLUMN max_artifacts_bytes bigint CHECK (max_artifacts_bytes >= 0);

-- +goose Down
ALTER TABLE organization_limits DROP COLUMN max_artifacts_bytes;
ALTER TABLE installation_settings DROP COLUMN artifacts_per_organization;
