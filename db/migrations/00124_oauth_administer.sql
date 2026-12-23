-- An administrator may let an app run the installation too: a third access beside reading and reading and writing,
-- which reaches every organization, so it is never held to picked ones
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth").
-- +goose Up
ALTER TABLE oauth_authorizations DROP CONSTRAINT oauth_authorizations_access_check,
    ADD CONSTRAINT oauth_authorizations_access_check CHECK (access IN ('read', 'write', 'administer')),
    ADD CONSTRAINT oauth_authorizations_administer_everywhere CHECK (access <> 'administer' OR org_ids IS NULL);
ALTER TABLE oauth_grants DROP CONSTRAINT oauth_grants_access_check,
    ADD CONSTRAINT oauth_grants_access_check CHECK (access IN ('read', 'write', 'administer')),
    ADD CONSTRAINT oauth_grants_administer_everywhere CHECK (access <> 'administer' OR org_ids IS NULL);

-- +goose Down
-- Rolling back ends the access of every app that runs the installation, its tokens with it; the audit log keeps the
-- grants. A code given for one, not yet traded, goes too.
DELETE FROM oauth_grants WHERE access = 'administer';
DELETE FROM oauth_authorizations WHERE access = 'administer';
ALTER TABLE oauth_grants DROP CONSTRAINT oauth_grants_administer_everywhere,
    DROP CONSTRAINT oauth_grants_access_check,
    ADD CONSTRAINT oauth_grants_access_check CHECK (access IN ('read', 'write'));
ALTER TABLE oauth_authorizations DROP CONSTRAINT oauth_authorizations_administer_everywhere,
    DROP CONSTRAINT oauth_authorizations_access_check,
    ADD CONSTRAINT oauth_authorizations_access_check CHECK (access IN ('read', 'write'));
