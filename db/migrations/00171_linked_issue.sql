-- A merge can require a linked issue
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx, "Merge requirements").

-- +goose Up
-- linked_issue is whether a merge into the branch needs the incoming branch linked to an issue.
ALTER TABLE merge_requirements ADD COLUMN linked_issue boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE merge_requirements DROP COLUMN linked_issue;
