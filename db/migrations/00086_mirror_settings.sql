-- What the installation allows of mirrors, and its GitHub App
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Connecting GitHub"),
-- beside its other settings, versioned and audited with them. Mirrors are allowed unless an administrator forbids
-- them; mirror_hosts, when it lists any, are the only hosts a mirror's remote may be on; mirrors_per_repository is the
-- most mirrors a repository keeps, NULL for the built-in default. The GitHub App is the one people install on the
-- repositories they mirror to: its ID, its slug and its private key, sealed with the installation's secrets key as
-- identity providers' client secrets are, and kept out of the audit log; all three, or none.
-- +goose Up
ALTER TABLE installation_settings
    ADD COLUMN mirrors text NOT NULL DEFAULT 'allowed' CHECK (mirrors IN ('allowed', 'forbidden')),
    ADD COLUMN mirror_hosts text[] NOT NULL DEFAULT '{}',
    ADD COLUMN mirrors_per_repository bigint CHECK (mirrors_per_repository BETWEEN 1 AND 50),
    ADD COLUMN github_app_id bigint CHECK (github_app_id > 0),
    ADD COLUMN github_app_slug text,
    ADD COLUMN github_app_private_key bytea,
    ADD CONSTRAINT installation_settings_github_app CHECK (
        (github_app_id IS NULL) = (github_app_slug IS NULL) AND (github_app_id IS NULL) = (github_app_private_key IS NULL));

DROP TRIGGER audit ON installation_settings;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON installation_settings
    FOR EACH ROW EXECUTE FUNCTION audit('github_app_private_key');

-- +goose Down
-- Rolling back forgets the GitHub App, with its key, and what an administrator allowed of mirrors.
DROP TRIGGER audit ON installation_settings;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON installation_settings FOR EACH ROW EXECUTE FUNCTION audit();
ALTER TABLE installation_settings
    DROP CONSTRAINT installation_settings_github_app,
    DROP COLUMN github_app_private_key,
    DROP COLUMN github_app_slug,
    DROP COLUMN github_app_id,
    DROP COLUMN mirrors_per_repository,
    DROP COLUMN mirror_hosts,
    DROP COLUMN mirrors;
