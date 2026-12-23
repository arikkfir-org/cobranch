-- Branch descriptions: what a branch changes and why, in Markdown, as a pull request's description says it, which
-- people who may push to the repository and its agents write and everyone who reads the branch reads
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx, "Description").
-- +goose Up

-- A branch's description, '' for none, and its version, which a change names to replace the description it read and
-- which counts the changes. It lives on the branch's row, so an archived branch keeps it, a restored one brings it
-- back, and a branch pushed again under the name starts without one. Its page follows the row (00071).
ALTER TABLE branches ADD COLUMN description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 65536);
ALTER TABLE branches ADD COLUMN description_version bigint NOT NULL DEFAULT 0;

-- Pushes write branches, which carry no trigger audit() for them (00092); a description is what a person writes, so its
-- changes are audited, with who made them.
CREATE TRIGGER audit_description AFTER UPDATE OF description ON branches
    FOR EACH ROW WHEN (OLD.description IS DISTINCT FROM NEW.description) EXECUTE FUNCTION audit();

-- A visitor reads a public repository's branches, their descriptions with them: a change to one makes the
-- repository's publication checks stale, and checks read the descriptions from now on.
CREATE CONSTRAINT TRIGGER publication_description_changed AFTER UPDATE OF description ON branches DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.description IS DISTINCT FROM NEW.description) EXECUTE FUNCTION publication_row_changed('repo', 'description');

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 2
$$;
-- +goose StatementEnd

-- Every check made so far read no descriptions, which a check reads now: each scope that has one changed.
SELECT publication_changed(scope.org_id, scope.repo_id) FROM (SELECT DISTINCT org_id, repo_id FROM publication_checks) scope;

-- +goose Down
-- Rolling back forgets every branch's description; the audit log keeps them.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 1
$$;
-- +goose StatementEnd
DROP TRIGGER publication_description_changed ON branches;
DROP TRIGGER audit_description ON branches;
ALTER TABLE branches DROP COLUMN description_version;
ALTER TABLE branches DROP COLUMN description;
