-- A person changes what a personal token may do without making a new one
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/principals-and-permissions.mdx, "API keys
-- and personal tokens").

-- +goose Up

-- version counts the changes of what a credential may do, and is its ETag: its mere use, which last_used_at records,
-- leaves it, so a token in use can still be changed from the version its user read.
ALTER TABLE credentials ADD COLUMN version bigint NOT NULL DEFAULT 1;
CREATE TRIGGER bump_version BEFORE UPDATE OF permissions ON credentials FOR EACH ROW EXECUTE FUNCTION bump_version();
DROP TRIGGER audit ON credentials;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OF revoked_at, permissions OR DELETE ON credentials
    FOR EACH ROW EXECUTE FUNCTION audit('token_hash');

-- +goose Down
DROP TRIGGER audit ON credentials;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OF revoked_at OR DELETE ON credentials
    FOR EACH ROW EXECUTE FUNCTION audit('token_hash');
DROP TRIGGER bump_version ON credentials;
ALTER TABLE credentials DROP COLUMN version;
