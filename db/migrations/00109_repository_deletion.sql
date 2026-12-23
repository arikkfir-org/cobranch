-- Deleting a repository: someone who manages it marks it Deleting, which frees its slugs and ends everything of it at
-- once, and maintenance purges its rows once its environments' teardowns end, as an organization's are
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.mdx, "Deleting a repository").
-- +goose Up

-- When it became Deleting, and who made it so; NULL for a live repository. deleted_by stays NULL once they are gone.
ALTER TABLE repositories ADD COLUMN deleting_at timestamptz;
ALTER TABLE repositories ADD COLUMN deleted_by uuid REFERENCES principals (id) ON DELETE SET NULL;
ALTER TABLE repositories ADD CONSTRAINT repositories_deleted_by CHECK (deleting_at IS NOT NULL OR deleted_by IS NULL);
CREATE INDEX repositories_deleting ON repositories (deleting_at) WHERE deleting_at IS NOT NULL;

-- A slug is unique among an organization's live repositories: one being deleted leaves its slug to a new one at once.
ALTER TABLE repositories DROP CONSTRAINT repositories_org_id_slug_key;
CREATE UNIQUE INDEX repositories_live_slug ON repositories (org_id, slug) WHERE deleting_at IS NULL;

-- +goose Down
-- Rolling back purges the repositories being deleted at once, which their environments' teardowns may not have
-- finished; the audit log keeps who deleted them. Their jobs', agents', targets' and mirrors' principals stay behind,
-- with nothing left to act on.
DELETE FROM repositories WHERE deleting_at IS NOT NULL;
DROP INDEX repositories_live_slug;
ALTER TABLE repositories ADD CONSTRAINT repositories_org_id_slug_key UNIQUE (org_id, slug);
DROP INDEX repositories_deleting;
ALTER TABLE repositories DROP CONSTRAINT repositories_deleted_by;
ALTER TABLE repositories DROP COLUMN deleted_by;
ALTER TABLE repositories DROP COLUMN deleting_at;
