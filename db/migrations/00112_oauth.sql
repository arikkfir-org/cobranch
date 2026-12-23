-- OAuth sign-in: apps such as Claude act as a person who allowed them, held to what the person allowed: reading only or
-- reading and writing, in every organization of theirs or only those they picked
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in with OAuth").
-- +goose Up

-- An authorization an app asked for: a request waiting for the person's answer on the consent page, for ten minutes,
-- and once they allow it the code the app trades for its tokens, good once and for a minute. The consent page's address
-- carries the request's token, the redirect the code; both are kept hashed. The app is the URL of its client document,
-- with the name the document gives it. Transient rows, which the maintenance job deletes once they expire: not audited.
CREATE TABLE oauth_authorizations (
    request_hash bytea PRIMARY KEY,
    client_id text NOT NULL,
    client_name text NOT NULL,
    redirect_uri text NOT NULL,
    state text NOT NULL,
    code_challenge text NOT NULL,
    resource text NOT NULL,
    expires_at timestamptz NOT NULL,
    -- Who allowed it and what they allowed, once they did: org_ids null for every organization of theirs.
    principal_id uuid REFERENCES principals (id) ON DELETE CASCADE,
    access text CHECK (access IN ('read', 'write')),
    org_ids uuid[],
    code_hash bytea UNIQUE,
    -- The grant the code made once traded: trading it again ends that grant.
    grant_id uuid,
    CHECK ((principal_id IS NULL) = (code_hash IS NULL) AND (principal_id IS NULL) = (access IS NULL))
);
CREATE INDEX oauth_authorizations_expiry ON oauth_authorizations (expires_at);

-- What a person let an app do as them: the app, where it sends the person back, reading or reading and writing, and
-- where, org_ids null for every organization of theirs, those they join later too. A grant lasts until the person
-- ends it, the app revokes it, a refresh token of it is used twice, or its last token expires.
CREATE TABLE oauth_grants (
    id uuid PRIMARY KEY,
    principal_id uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    client_id text NOT NULL,
    client_name text NOT NULL,
    redirect_uri text NOT NULL,
    access text NOT NULL CHECK (access IN ('read', 'write')),
    org_ids uuid[],
    resource text NOT NULL,
    created_at timestamptz NOT NULL,
    last_used_at timestamptz
);
CREATE INDEX oauth_grants_principal ON oauth_grants (principal_id, created_at);
-- A grant is what a person manages: its making and its end are audited; its mere use (last_used_at) is no change
-- worth a row.
CREATE TRIGGER audit AFTER INSERT OR DELETE ON oauth_grants FOR EACH ROW EXECUTE FUNCTION audit();

-- A grant's tokens, hashed: access tokens for an hour, refresh tokens until used once, which replaces them. A used
-- refresh token stays until it expires, so a second use is told from an unknown token and ends the grant. Transient
-- rows the grant's audit covers: not audited.
CREATE TABLE oauth_tokens (
    token_hash bytea PRIMARY KEY,
    grant_id uuid NOT NULL REFERENCES oauth_grants (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('access', 'refresh')),
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);
CREATE INDEX oauth_tokens_grant ON oauth_tokens (grant_id);
CREATE INDEX oauth_tokens_expiry ON oauth_tokens (expires_at);

-- A person's apps and their tokens are never a visitor's.
SELECT close_to_visitors('oauth_authorizations');
SELECT close_to_visitors('oauth_grants');
SELECT close_to_visitors('oauth_tokens');

-- The consent page takes the Console's path /authorize, so the slug authorize names no organization any longer. A live
-- organization that had it moves to authorize-organization, or the first of authorize-organization-2, -3 and on that is
-- free. Its old slug stays among its slugs, so its API and Git URLs still lead to it.
-- +goose StatementBegin
DO $$
DECLARE
    o record;
    candidate text;
    n int;
BEGIN
    FOR o IN SELECT id, slug FROM organizations WHERE slug = 'authorize' AND deleting_at IS NULL LOOP
        candidate := o.slug || '-organization';
        n := 1;
        WHILE EXISTS (SELECT 1 FROM organization_slugs WHERE slug = candidate)
            OR EXISTS (SELECT 1 FROM organizations WHERE slug = candidate) LOOP
            n := n + 1;
            candidate := o.slug || '-organization-' || n;
        END LOOP;
        UPDATE organizations SET slug = candidate WHERE id = o.id;
        INSERT INTO organization_slugs (slug, org_id) VALUES (candidate, o.id);
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back ends every app's access; the audit log keeps the grants. A moved organization keeps its new slug, and
-- its old one still leads to it.
DROP TABLE oauth_tokens;
DROP TABLE oauth_grants;
DROP TABLE oauth_authorizations;
