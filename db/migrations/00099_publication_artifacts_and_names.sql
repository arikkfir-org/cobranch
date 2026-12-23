-- A check of a repository reads the artifacts its owners marked public, which a visitor of the public repository reads
-- with every one of their versions (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx,
-- "What a check reads"), counts them, and names a finding in one by the artifact. A change to what it reads of them
-- makes the repository's check stale; one to an artifact nobody marked public changes nothing a visitor would read.
-- It reads names too: each ref's, whose findings name the object the ref points at, and each archived branch's, which
-- no ref names any more, and whose changes make the check stale as its rows' do. A check records the version of what
-- the worker that scanned it reads, so that one a worker from before scanned, which a rolling upgrade keeps running
-- beside the servers that start checks, reads as having read only part: it records none. The database knows the
-- version too, and fails a check that such a worker finishes, so that no server, an old one in the same rollout
-- included, takes it for complete; and since every check from before read less than checks read now, each is stale.
-- +goose Up

ALTER TABLE publication_checks
    ADD COLUMN artifact_count integer NOT NULL DEFAULT 0,
    ADD COLUMN reader_version integer NOT NULL DEFAULT 0;

ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object_kind_check,
    DROP CONSTRAINT publication_findings_object,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'ref', 'repository', 'branch', 'annotation',
        'run', 'log', 'issue', 'label', 'comment', 'review', 'delivery', 'environment', 'organization', 'artifact')),
    ADD CONSTRAINT publication_findings_object CHECK ((object_kind IN ('file', 'commit', 'tag', 'ref')) = (object_sha IS NOT NULL)
        AND (object_sha IS NULL) = (object_id IS NOT NULL));

-- +goose StatementBegin
-- publication_artifact_changed records a change to an artifact marked public, or to one marked public or no longer
-- so, as a change to what a check of its repository reads: its title, its summary, a version written of it, its
-- deletion, or its move to another repository, which changes the one it left too.
CREATE FUNCTION publication_artifact_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    org uuid;
    repo uuid;
BEGIN
    IF TG_TABLE_NAME = 'artifact_versions' THEN
        SELECT a.org_id, a.repo_id INTO org, repo FROM artifacts a WHERE a.id = NEW.artifact_id AND a.public_access = 'view';
    ELSIF TG_OP = 'INSERT' THEN
        IF NEW.public_access = 'view' THEN
            org := NEW.org_id;
            repo := NEW.repo_id;
        END IF;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.public_access = 'view' THEN
            org := OLD.org_id;
            repo := OLD.repo_id;
        END IF;
    ELSIF (OLD.public_access = 'view' OR NEW.public_access = 'view')
        AND (OLD.repo_id, OLD.title, OLD.summary, OLD.public_access) IS DISTINCT FROM (NEW.repo_id, NEW.title, NEW.summary, NEW.public_access) THEN
        IF OLD.public_access = 'view' AND OLD.repo_id IS NOT NULL AND OLD.repo_id IS DISTINCT FROM NEW.repo_id THEN
            PERFORM publication_changed(OLD.org_id, OLD.repo_id);
        END IF;
        org := NEW.org_id;
        repo := NEW.repo_id;
    END IF;
    IF repo IS NOT NULL THEN
        PERFORM publication_changed(org, repo);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- An artifact's versions are deleted only with it, which counts them.
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_artifact_changed();
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT ON artifact_versions DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_artifact_changed();
-- An archived branch's name, which a check reads, as it is archived, restored or deleted for good. A live branch's name
-- is its ref's, which 00098 follows.
CREATE CONSTRAINT TRIGGER publication_changed AFTER UPDATE ON branches DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.archived_at IS NOT NULL OR NEW.archived_at IS NOT NULL) EXECUTE FUNCTION publication_row_changed('repo', 'name', 'archived_at');
CREATE CONSTRAINT TRIGGER publication_deleted AFTER DELETE ON branches DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.archived_at IS NOT NULL) EXECUTE FUNCTION publication_row_changed('repo');

-- +goose StatementBegin
-- publication_reader_version is the version of what a worker reads of a check's sources, as Cobranch's own
-- publication.ReaderVersion is: a migration that changes what workers read replaces it with the new one.
CREATE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 1
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- publication_check_read_part fails a check that a worker from before what checks read now finishes: it read only part
-- of what would be published, so no server may clear it, nor a mirror publish on it, whichever version each runs.
CREATE FUNCTION publication_check_read_part() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.state := 'failed';
    NEW.reason := 'A worker from before Cobranch''s upgrade scanned this check, which read only part of what would be published: '
        || 'start another once the upgrade is done.';
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER publication_read_part BEFORE UPDATE OF state ON publication_checks
    FOR EACH ROW WHEN (NEW.state = 'done' AND OLD.state <> 'done' AND NEW.reader_version < publication_reader_version())
    EXECUTE FUNCTION publication_check_read_part();

-- Every check made so far read less than a check reads now: each scope that has one changed.
SELECT publication_changed(scope.org_id, scope.repo_id) FROM (SELECT DISTINCT org_id, repo_id FROM publication_checks) scope;

-- +goose Down
-- Rolling back forgets the findings in artifacts, refs' names and archived branches' names, how many artifacts each
-- check read, and the version of what its worker read. Checks stay stale.
DROP TRIGGER publication_read_part ON publication_checks;
DROP FUNCTION publication_check_read_part();
DROP FUNCTION publication_reader_version();
DROP TRIGGER publication_deleted ON branches;
DROP TRIGGER publication_changed ON branches;
DROP TRIGGER publication_changed ON artifact_versions;
DROP TRIGGER publication_changed ON artifacts;
DROP FUNCTION publication_artifact_changed();
DELETE FROM publication_findings WHERE object_kind IN ('artifact', 'ref', 'branch');
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object,
    DROP CONSTRAINT publication_findings_object_kind_check,
    ADD CONSTRAINT publication_findings_object CHECK ((object_kind IN ('file', 'commit', 'tag')) = (object_sha IS NOT NULL)
        AND (object_sha IS NULL) = (object_id IS NOT NULL)),
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'repository', 'annotation', 'run', 'log',
        'issue', 'label', 'comment', 'review', 'delivery', 'environment', 'organization'));
ALTER TABLE publication_checks DROP COLUMN reader_version, DROP COLUMN artifact_count;
