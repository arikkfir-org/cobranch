-- A check of a repository reads the artifacts its owners marked public, which a visitor of the public repository reads
-- with every one of their versions (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.md,
-- "What a check reads"), counts them, and names a finding in one by the artifact. A change to what it reads of them
-- makes the repository's check stale; one to an artifact nobody marked public changes nothing a visitor would read.
-- It reads names too: each ref's, whose findings name the object the ref points at, and each archived branch's, which
-- no ref names any more.
-- +goose Up

ALTER TABLE publication_checks ADD COLUMN artifact_count integer NOT NULL DEFAULT 0;

ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object_kind_check,
    DROP CONSTRAINT publication_findings_object,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'ref', 'repository', 'branch', 'annotation',
        'run', 'log', 'issue', 'label', 'comment', 'review', 'delivery', 'environment', 'organization', 'artifact')),
    ADD CONSTRAINT publication_findings_object CHECK ((object_kind IN ('file', 'commit', 'tag', 'ref')) = (object_sha IS NOT NULL)
        AND (object_sha IS NULL) = (object_id IS NOT NULL));

-- +goose StatementBegin
-- publication_artifact_changed records a change to an artifact marked public, or to one marked public or no longer
-- so, as a change to what a check of its repository reads: its title, its summary, or a version written of it.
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
    ELSIF (OLD.public_access = 'view' OR NEW.public_access = 'view')
        AND (OLD.title, OLD.summary, OLD.public_access) IS DISTINCT FROM (NEW.title, NEW.summary, NEW.public_access) THEN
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

CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE ON artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_artifact_changed();
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT ON artifact_versions DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_artifact_changed();

-- +goose Down
-- Rolling back forgets the findings in artifacts, refs' names and archived branches' names, and how many artifacts each
-- check read.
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
ALTER TABLE publication_checks DROP COLUMN artifact_count;
