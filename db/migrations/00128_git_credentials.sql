-- Git credentials: a short-lived password for one repository's Git over HTTPS, which any caller of the REST API asks for
-- and which acts as that caller, through the credential that made it, held to Git on that repository
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/principals-and-permissions.mdx, "Git
-- credentials"). It ends within the hour, and at once when the credential that made it ends.

-- +goose Up

-- A Git credential, kept hashed: the repository it opens, reading (read) or reading and pushing (write), the principal
-- it acts as, and the credential that made it, which must still act for it to work: a session, a personal token, an
-- API key's secret, a run's, a task's or a delivery's token by that token's hash (parent_hash), or an app's grant
-- (oauth_grant_id), whose access tokens come and go within the hour while the grant lasts. A grant's end takes its Git
-- credentials with it; the other parents' ends make theirs stop acting, until maintenance deletes them once expired.
CREATE TABLE git_credentials (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    principal_id uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    access text NOT NULL CHECK (access IN ('read', 'write')),
    token_hash bytea NOT NULL UNIQUE,
    hint text NOT NULL,
    parent_kind text NOT NULL CHECK (parent_kind IN ('session', 'personal_token', 'api_key', 'run_token', 'task_token',
        'delivery_token', 'oauth')),
    parent_hash bytea,
    oauth_grant_id uuid REFERENCES oauth_grants (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    CHECK ((parent_kind = 'oauth') = (oauth_grant_id IS NOT NULL) AND (parent_kind = 'oauth') = (parent_hash IS NULL)),
    CHECK (expires_at > created_at)
);
-- How many a principal holds for a repository, which a cap bounds, and what maintenance deletes.
CREATE INDEX git_credentials_holder ON git_credentials (principal_id, repo_id, expires_at);
CREATE INDEX git_credentials_expiry ON git_credentials (expires_at);
CREATE INDEX git_credentials_repository ON git_credentials (repo_id);
CREATE INDEX git_credentials_grant ON git_credentials (oauth_grant_id) WHERE oauth_grant_id IS NOT NULL;

-- Making one and its end are audited like the other credentials, without the hashes.
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON git_credentials
    FOR EACH ROW EXECUTE FUNCTION audit('token_hash', 'parent_hash');

SELECT isolate_organization('git_credentials');
SELECT close_to_visitors('git_credentials');

-- +goose Down

DROP TABLE git_credentials;
