-- Files as artifacts: an artifact of kind file has one version, whose bytes are in the object store
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx, "Storing files").
-- +goose Up

ALTER TABLE artifacts
    DROP CONSTRAINT artifacts_kind_check,
    ADD CONSTRAINT artifacts_kind_check CHECK (kind IN ('document', 'diagram', 'report', 'page', 'file'));

-- A version's body is its row's, or an object of the store: object_key names it and object_size is its bytes. size is
-- what the version takes, wherever its body is.
ALTER TABLE artifact_versions
    ADD COLUMN object_key text,
    ADD COLUMN object_size bigint CHECK (object_size >= 1),
    ADD COLUMN size bigint NOT NULL GENERATED ALWAYS AS (coalesce(object_size, octet_length(body))) STORED,
    ADD CONSTRAINT artifact_versions_object CHECK ((object_key IS NULL) = (object_size IS NULL) AND (object_key IS NULL OR body = '')),
    DROP CONSTRAINT artifact_versions_media_type_check,
    ADD CONSTRAINT artifact_versions_media_type_check
        CHECK (object_key IS NOT NULL OR media_type IN ('text/markdown', 'image/svg+xml', 'text/html'));
CREATE UNIQUE INDEX artifact_versions_object_key ON artifact_versions (object_key) WHERE object_key IS NOT NULL;

-- The installation's limit, in bytes, of one file; NULL takes the built-in default.
ALTER TABLE installation_settings ADD COLUMN artifact_file_size bigint CHECK (artifact_file_size >= 0);

-- A check that can't read a file finds it unscanned, for a person to decide.
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_kind_check,
    ADD CONSTRAINT publication_findings_kind_check CHECK (kind IN ('pattern', 'secret', 'unscanned'));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 4
$$;
-- +goose StatementEnd

-- Every check made so far read no file, which a check reads now: each scope that has one changed.
SELECT publication_changed(scope.org_id, scope.repo_id) FROM (SELECT DISTINCT org_id, repo_id FROM publication_checks) scope;

-- +goose Down
-- Rolling back deletes every file, and the findings that name one: maintenance no longer deletes their objects.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 3
$$;
-- +goose StatementEnd
DELETE FROM publication_findings WHERE kind = 'unscanned';
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_kind_check,
    ADD CONSTRAINT publication_findings_kind_check CHECK (kind IN ('pattern', 'secret'));
ALTER TABLE installation_settings DROP COLUMN artifact_file_size;
-- The deletes' deferred checks run now: the tables they are pending on can't change otherwise.
SET CONSTRAINTS ALL IMMEDIATE;
DELETE FROM artifacts WHERE kind = 'file';
DROP INDEX artifact_versions_object_key;
ALTER TABLE artifact_versions
    DROP CONSTRAINT artifact_versions_object,
    DROP CONSTRAINT artifact_versions_media_type_check,
    ADD CONSTRAINT artifact_versions_media_type_check CHECK (media_type IN ('text/markdown', 'image/svg+xml', 'text/html')),
    DROP COLUMN size,
    DROP COLUMN object_size,
    DROP COLUMN object_key;
ALTER TABLE artifacts
    DROP CONSTRAINT artifacts_kind_check,
    ADD CONSTRAINT artifacts_kind_check CHECK (kind IN ('document', 'diagram', 'report', 'page'));
