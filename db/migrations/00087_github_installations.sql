-- Mirrors on GitHub, reached through the installation's GitHub App
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Connecting GitHub").
-- The App's OAuth client joins its settings, its secret sealed as its private key is and kept out of the audit log:
-- GitHub sends whoever installs or authorizes the App back with a code that only the client turns into who they are.
-- An installation of the App on a GitHub account is the organization's that linked it, and a GitHub repository the
-- mirror of one repository at a time: without both, one organization could aim a mirror at a GitHub repository another
-- connected, and overwrite it.
-- +goose Up
ALTER TABLE installation_settings
    ADD COLUMN github_app_client_id text,
    ADD COLUMN github_app_client_secret bytea,
    ADD CONSTRAINT installation_settings_github_app_client CHECK (
        (github_app_client_id IS NULL) = (github_app_client_secret IS NULL) AND (github_app_id IS NOT NULL OR github_app_client_id IS NULL));

DROP TRIGGER audit ON installation_settings;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON installation_settings
    FOR EACH ROW EXECUTE FUNCTION audit('github_app_private_key', 'github_app_client_secret');

-- An installation of the App, as GitHub numbers it (id), on the GitHub account it names, which the organization that
-- linked it alone mirrors through: it is linked by the first GitHub mirror added through it, and let go with the last.
CREATE TABLE github_installations (
    id bigint PRIMARY KEY CHECK (id > 0),
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    account_id bigint NOT NULL,
    account_login text NOT NULL,
    account_type text NOT NULL CHECK (account_type IN ('User', 'Organization')),
    linked_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    linked_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX github_installations_org ON github_installations (org_id);
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON github_installations FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON github_installations
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');
SELECT isolate_organization('github_installations');

-- A GitHub mirror names the installation it pushes through and its repository, as GitHub numbers it, which a rename
-- keeps and which no other mirror names.
ALTER TABLE mirrors DROP CONSTRAINT mirrors_host_check;
ALTER TABLE mirrors ADD CONSTRAINT mirrors_host_check CHECK (host IN ('git', 'github'));
ALTER TABLE mirrors
    ADD COLUMN github_installation_id bigint REFERENCES github_installations (id),
    ADD COLUMN github_repository_id bigint,
    ADD CONSTRAINT mirrors_github CHECK (
        (host = 'github') = (github_installation_id IS NOT NULL) AND (host = 'github') = (github_repository_id IS NOT NULL));
CREATE UNIQUE INDEX mirrors_github_repository ON mirrors (github_repository_id) WHERE github_repository_id IS NOT NULL;
CREATE INDEX mirrors_github_installation ON mirrors (github_installation_id) WHERE github_installation_id IS NOT NULL;

-- +goose StatementBegin
-- release_github_installation lets an installation go with the last mirror that pushes through it, however it goes,
-- so that another organization may link it then.
CREATE FUNCTION release_github_installation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM github_installations g
    WHERE g.id = OLD.github_installation_id AND NOT EXISTS (SELECT 1 FROM mirrors m WHERE m.github_installation_id = g.id);
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER release_github_installation AFTER DELETE ON mirrors
    FOR EACH ROW WHEN (OLD.github_installation_id IS NOT NULL) EXECUTE FUNCTION release_github_installation();

-- +goose Down
-- Rolling back forgets every GitHub mirror, with its principal, and the installations they pushed through; their
-- repositories on GitHub keep what they hold. The App forgets its OAuth client.
DELETE FROM mirrors WHERE host = 'github';
DROP TRIGGER release_github_installation ON mirrors;
DROP FUNCTION release_github_installation();
DROP INDEX mirrors_github_installation;
DROP INDEX mirrors_github_repository;
ALTER TABLE mirrors DROP CONSTRAINT mirrors_github, DROP COLUMN github_repository_id, DROP COLUMN github_installation_id;
ALTER TABLE mirrors DROP CONSTRAINT mirrors_host_check;
ALTER TABLE mirrors ADD CONSTRAINT mirrors_host_check CHECK (host IN ('git'));
DROP TABLE github_installations;
DROP TRIGGER audit ON installation_settings;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON installation_settings
    FOR EACH ROW EXECUTE FUNCTION audit('github_app_private_key');
ALTER TABLE installation_settings
    DROP CONSTRAINT installation_settings_github_app_client,
    DROP COLUMN github_app_client_secret,
    DROP COLUMN github_app_client_id;
