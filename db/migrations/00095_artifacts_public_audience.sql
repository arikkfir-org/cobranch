-- +goose Up
-- An artifact attached to no repository has no public audience, as it has no repository audience: everyone reaches an
-- artifact only through its public repository (docs/cobranch/designs/public-access.mdx).
ALTER TABLE artifacts ADD CONSTRAINT artifacts_public_access CHECK (repo_id IS NOT NULL OR public_access = 'none');

-- +goose Down
ALTER TABLE artifacts DROP CONSTRAINT artifacts_public_access;
