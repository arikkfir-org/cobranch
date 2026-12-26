-- Upload passwords: one adds one file to one issue, as whoever asked for it and through the credential they asked with,
-- so that an agent whose tools carry only text sends the file itself
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx, "Agents and scripts").

-- +goose Up

-- An upload password, kept hashed: the issue and the name of the file it adds, whether the issue's readers may open it,
-- whom it acts as, and the credential that made it, which must still act for it to work, as git_credentials names its
-- own (00128). An upload deletes its row as it starts, so a password is good once, and maintenance those that expired.
CREATE TABLE file_uploads (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    issue_id uuid NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    requested_by uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    file_name text NOT NULL,
    open_to_readers boolean NOT NULL,
    password_hash bytea NOT NULL UNIQUE,
    parent_kind text NOT NULL CHECK (parent_kind IN ('session', 'personal_token', 'api_key', 'run_token', 'task_token',
        'delivery_token', 'oauth')),
    parent_hash bytea,
    oauth_grant_id uuid REFERENCES oauth_grants (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    CHECK ((parent_kind = 'oauth') = (oauth_grant_id IS NOT NULL) AND (parent_kind = 'oauth') = (parent_hash IS NULL)),
    CHECK (expires_at > created_at)
);
-- What maintenance deletes, and what the end of an issue or of an app's grant takes with it.
CREATE INDEX file_uploads_expiry ON file_uploads (expires_at);
CREATE INDEX file_uploads_issue ON file_uploads (issue_id);
CREATE INDEX file_uploads_grant ON file_uploads (oauth_grant_id) WHERE oauth_grant_id IS NOT NULL;

-- Making one and its use are audited like the other credentials, without the hashes.
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON file_uploads
    FOR EACH ROW EXECUTE FUNCTION audit('password_hash', 'parent_hash');

SELECT isolate_organization('file_uploads');
SELECT close_to_visitors('file_uploads');

-- +goose Down

DROP TABLE file_uploads;
