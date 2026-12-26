-- Artifacts on issues: an issue holds artifacts, and each of its links says whether whoever reads the issue may read the
-- artifact too (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx). It is worked out at
-- each read: who loses the issue, or an issue that loses the artifact, ends the access at once.
-- +goose Up

-- An artifact on an issue of its organization. open_to_readers lets the issue's readers read it, through this issue alone.
-- Deleting the issue or the artifact deletes the row. Its version is its ETag.
CREATE TABLE issue_artifacts (
    issue_id uuid NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    artifact_id uuid NOT NULL REFERENCES artifacts (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    open_to_readers boolean NOT NULL,
    attached_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    attached_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (issue_id, artifact_id)
);
CREATE INDEX issue_artifacts_artifact ON issue_artifacts (artifact_id);
CREATE INDEX issue_artifacts_org ON issue_artifacts (org_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON issue_artifacts FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON issue_artifacts FOR EACH ROW EXECUTE FUNCTION audit();
-- The issue's page follows its artifacts, and the lists of artifacts follow what an issue opens.
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON issue_artifacts
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('issue_artifacts');

-- +goose StatementBegin
-- issue_permissions lists the permissions principal holds on issue, once for each grant that gives it: those of its
-- grants at the issue's organization, and on the repository the issue is about now, if any.
CREATE FUNCTION issue_permissions(principal uuid, issue uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM issues i
    JOIN grants g ON g.principal_id = principal
        AND ((g.scope = 'organization' AND g.scope_id = i.org_id) OR (g.scope = 'repository' AND g.scope_id = i.repo_id))
    JOIN roles r ON r.id = g.role_id
    WHERE i.id = issue
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- artifact_permissions, as 00055 made it, and artifacts.read besides for a principal who holds issues.read on an issue
-- the artifact is open on.
CREATE OR REPLACE FUNCTION artifact_permissions(principal uuid, artifact uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id
    WHERE g.principal_id = principal AND g.scope = 'artifact' AND g.scope_id = artifact
    UNION ALL
    SELECT unnest(r.permissions) FROM artifacts a
    JOIN grants g ON g.principal_id = principal AND a.repo_id IS NOT NULL
        AND ((g.scope = 'repository' AND g.scope_id = a.repo_id) OR (g.scope = 'organization' AND g.scope_id = a.org_id))
    JOIN roles r ON r.id = g.role_id
    WHERE a.id = artifact
    UNION ALL
    SELECT o.permission FROM artifacts a
    CROSS JOIN LATERAL (
        SELECT unnest('{artifacts.list,artifacts.read}'::text[]) AS permission WHERE a.owner_id = principal
        UNION ALL
        SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id
        WHERE g.principal_id = principal AND g.scope = 'user' AND g.scope_id = a.owner_id
    ) o
    WHERE a.id = artifact AND o.permission IN ('artifacts.list', 'artifacts.read') AND EXISTS (
        SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
        WHERE g.principal_id = principal AND g.scope = 'organization' AND g.scope_id = a.org_id AND 'org.read' = ANY (r.permissions))
    UNION ALL
    SELECT unnest(CASE x.access WHEN 'edit' THEN '{artifacts.read,artifacts.write}'::text[] ELSE '{artifacts.read}'::text[] END)
    FROM (
        SELECT a.repository_access AS access FROM artifacts a
        WHERE a.id = artifact AND a.repo_id IS NOT NULL AND a.repository_access <> 'none' AND EXISTS (
            SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
            WHERE g.principal_id = principal AND 'repo.read' = ANY (r.permissions)
              AND ((g.scope = 'repository' AND g.scope_id = a.repo_id) OR (g.scope = 'organization' AND g.scope_id = a.org_id)))
        UNION ALL
        SELECT a.organization_access FROM artifacts a
        WHERE a.id = artifact AND a.organization_access <> 'none' AND EXISTS (
            SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
            WHERE g.principal_id = principal AND g.scope = 'organization' AND g.scope_id = a.org_id AND 'org.read' = ANY (r.permissions))
    ) x
    UNION ALL
    SELECT 'artifacts.read' WHERE EXISTS (
        SELECT 1 FROM issue_artifacts ia
        WHERE ia.artifact_id = artifact AND ia.open_to_readers
          AND EXISTS (SELECT 1 FROM issue_permissions(principal, ia.issue_id) ip WHERE ip.permission = 'issues.read'))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- visitors_issue_artifacts lists the artifacts of the pinned organization open on the issues a visitor reads. It runs as
-- the owner of the tables, since the policies of artifacts and issue_artifacts would otherwise read each other.
CREATE FUNCTION visitors_issue_artifacts() RETURNS SETOF uuid LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT ia.artifact_id FROM issue_artifacts ia JOIN issues i ON i.id = ia.issue_id JOIN repositories rp ON rp.id = i.repo_id
    WHERE ia.org_id = current_org() AND ia.open_to_readers AND (rp.public OR rp.id IN (SELECT previewed_repositories()))
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION visitors_issue_artifacts() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION visitors_issue_artifacts() TO cobranch_public, cobranch_tenant;

-- A visitor reads the artifacts marked public, and those open on the issues they read. Of an issue's artifacts they see
-- only those they read, and no event of another.
ALTER POLICY public ON artifacts USING (org_id = (SELECT current_org())
    AND ((repo_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories())) AND public_access = 'view')
        OR id IN (SELECT visitors_issue_artifacts())));
SELECT open_to_visitors('issue_artifacts',
    'org_id = (SELECT current_org()) AND issue_id IN (SELECT id FROM issues) AND artifact_id IN (SELECT id FROM artifacts)');
ALTER POLICY public ON events USING (org_id = (SELECT current_org()) AND (
    (kind LIKE 'issue.%' AND subject_id IN (SELECT id FROM issues)
        AND (kind NOT LIKE 'issue.artifact\_%' OR (subject_id, (details ->> 'artifactID')::uuid) IN (SELECT issue_id, artifact_id FROM issue_artifacts)))
    OR (kind LIKE 'chat.%' AND (subject_id IN (SELECT id FROM branches) OR subject_id IN (SELECT id FROM issues)))));

-- What happens to an issue's artifacts is issue.changed for webhooks, with actions artifact_added, artifact_opened,
-- artifact_closed and artifact_removed.
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked',
        'issue.relation_added', 'issue.relation_removed', 'issue.imported',
        'issue.artifact_added', 'issue.artifact_opened', 'issue.artifact_closed', 'issue.artifact_removed'))
    EXECUTE FUNCTION queue_event_webhooks();

-- A check of a repository reads the artifacts open on its issues as it reads those marked public: attaching one open,
-- opening it, closing it or taking an open one off makes the check stale, as does a change to one that is open.
CREATE CONSTRAINT TRIGGER publication_added AFTER INSERT ON issue_artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (NEW.open_to_readers) EXECUTE FUNCTION publication_row_changed('issue', 'open_to_readers');
CREATE CONSTRAINT TRIGGER publication_changed AFTER UPDATE ON issue_artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('issue', 'open_to_readers');
CREATE CONSTRAINT TRIGGER publication_removed AFTER DELETE ON issue_artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.open_to_readers) EXECUTE FUNCTION publication_row_changed('issue', 'open_to_readers');

-- +goose StatementBegin
-- publication_open_artifact_changed records a change to an artifact as a change to what a check reads of each
-- repository on whose issues it is open: its title, its summary, or a version written of it.
CREATE FUNCTION publication_open_artifact_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed_id uuid;
BEGIN
    IF TG_TABLE_NAME = 'artifact_versions' THEN
        changed_id := NEW.artifact_id;
    ELSE
        changed_id := NEW.id;
    END IF;
    PERFORM publication_changed(i.org_id, i.repo_id)
    FROM (SELECT DISTINCT i.org_id, i.repo_id FROM issue_artifacts ia JOIN issues i ON i.id = ia.issue_id
        WHERE ia.artifact_id = changed_id AND ia.open_to_readers AND i.repo_id IS NOT NULL) i;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER publication_open_changed AFTER UPDATE ON artifacts DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN ((OLD.title, OLD.summary) IS DISTINCT FROM (NEW.title, NEW.summary)) EXECUTE FUNCTION publication_open_artifact_changed();
CREATE CONSTRAINT TRIGGER publication_open_changed AFTER INSERT ON artifact_versions DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_open_artifact_changed();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 3
$$;
-- +goose StatementEnd

-- Every check made so far read no artifact open on an issue, which a check reads now: each scope that has one changed.
SELECT publication_changed(scope.org_id, scope.repo_id) FROM (SELECT DISTINCT org_id, repo_id FROM publication_checks) scope;

-- +goose Down
-- Rolling back takes every artifact off its issues, and the issues' activity forgets their events: the audit log keeps
-- both. The artifacts stay their owners'.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publication_reader_version() RETURNS integer LANGUAGE sql IMMUTABLE AS $$
SELECT 2
$$;
-- +goose StatementEnd
DROP TRIGGER publication_open_changed ON artifact_versions;
DROP TRIGGER publication_open_changed ON artifacts;
DROP FUNCTION publication_open_artifact_changed();
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked',
        'issue.relation_added', 'issue.relation_removed', 'issue.imported'))
    EXECUTE FUNCTION queue_event_webhooks();
ALTER POLICY public ON events USING (org_id = (SELECT current_org()) AND (
    (kind LIKE 'issue.%' AND subject_id IN (SELECT id FROM issues))
    OR (kind LIKE 'chat.%' AND (subject_id IN (SELECT id FROM branches) OR subject_id IN (SELECT id FROM issues)))));
DELETE FROM events WHERE kind LIKE 'issue.artifact\_%';
ALTER POLICY public ON artifacts USING (org_id = (SELECT current_org())
    AND repo_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories())) AND public_access = 'view');
DROP FUNCTION visitors_issue_artifacts();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION artifact_permissions(principal uuid, artifact uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id
    WHERE g.principal_id = principal AND g.scope = 'artifact' AND g.scope_id = artifact
    UNION ALL
    SELECT unnest(r.permissions) FROM artifacts a
    JOIN grants g ON g.principal_id = principal AND a.repo_id IS NOT NULL
        AND ((g.scope = 'repository' AND g.scope_id = a.repo_id) OR (g.scope = 'organization' AND g.scope_id = a.org_id))
    JOIN roles r ON r.id = g.role_id
    WHERE a.id = artifact
    UNION ALL
    SELECT o.permission FROM artifacts a
    CROSS JOIN LATERAL (
        SELECT unnest('{artifacts.list,artifacts.read}'::text[]) AS permission WHERE a.owner_id = principal
        UNION ALL
        SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id
        WHERE g.principal_id = principal AND g.scope = 'user' AND g.scope_id = a.owner_id
    ) o
    WHERE a.id = artifact AND o.permission IN ('artifacts.list', 'artifacts.read') AND EXISTS (
        SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
        WHERE g.principal_id = principal AND g.scope = 'organization' AND g.scope_id = a.org_id AND 'org.read' = ANY (r.permissions))
    UNION ALL
    SELECT unnest(CASE x.access WHEN 'edit' THEN '{artifacts.read,artifacts.write}'::text[] ELSE '{artifacts.read}'::text[] END)
    FROM (
        SELECT a.repository_access AS access FROM artifacts a
        WHERE a.id = artifact AND a.repo_id IS NOT NULL AND a.repository_access <> 'none' AND EXISTS (
            SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
            WHERE g.principal_id = principal AND 'repo.read' = ANY (r.permissions)
              AND ((g.scope = 'repository' AND g.scope_id = a.repo_id) OR (g.scope = 'organization' AND g.scope_id = a.org_id)))
        UNION ALL
        SELECT a.organization_access FROM artifacts a
        WHERE a.id = artifact AND a.organization_access <> 'none' AND EXISTS (
            SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
            WHERE g.principal_id = principal AND g.scope = 'organization' AND g.scope_id = a.org_id AND 'org.read' = ANY (r.permissions))
    ) x
$$;
-- +goose StatementEnd
DROP FUNCTION issue_permissions(uuid, uuid);
DROP TABLE issue_artifacts;
