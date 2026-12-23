-- Making an organization or a repository public waits for a clean publication check that is current: one that read
-- what is there now (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx,
-- "Who asks for one"). A check of an organization reads its own content, and an organization has at most one
-- unfinished check of its own, as a repository has.
-- +goose Up

CREATE INDEX publication_checks_organization ON publication_checks (org_id, created_at DESC, id DESC) WHERE repo_id IS NULL;
CREATE UNIQUE INDEX publication_checks_organization_unfinished ON publication_checks (org_id)
    WHERE repo_id IS NULL AND state IN ('pending', 'scanning');

-- When what a check of a repository, or of an organization's own content (repo_id NULL), reads last changed: a check
-- whose scan began before it is stale. A row is kept only once something was checked, so content nobody checks costs
-- nothing; the triggers below keep it as each change commits. It is Cobranch's bookkeeping, not anyone's data, so it
-- isn't audited.
CREATE TABLE publication_changes (
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid REFERENCES repositories (id) ON DELETE CASCADE,
    changed_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX publication_changes_scope ON publication_changes (org_id, repo_id) NULLS NOT DISTINCT;
-- A change notifies what the check's pages follow, so a report and a Make public dialog show at once that the check
-- they show went stale, which changes no row of the check's own.
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON publication_changes
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

-- +goose StatementBegin
-- publication_changed records that what a check of the repository, or of the organization's own content when repo is
-- NULL, reads changed now, if anything of it was ever checked.
CREATE FUNCTION publication_changed(org uuid, repo uuid) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF org IS NULL THEN
        RETURN;
    END IF;
    IF repo IS NULL THEN
        PERFORM 1 FROM publication_checks c WHERE c.org_id = org AND c.repo_id IS NULL LIMIT 1;
    ELSE
        PERFORM 1 FROM publication_checks c WHERE c.repo_id = repo LIMIT 1;
    END IF;
    IF FOUND THEN
        INSERT INTO publication_changes (org_id, repo_id, changed_at) VALUES (org, repo, clock_timestamp())
        ON CONFLICT (org_id, repo_id) DO UPDATE SET changed_at = excluded.changed_at;
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- publication_row_changed records a change to a row that a check reads, a deleted row's included, by the row's
-- repository, which TG_ARGV[0] says how to find: the row's own repo_id (repo), the row itself (repository), the row's
-- organization (organization), or its run's, environment's, issue's, event's subject's or chat's (run, environment,
-- issue, subject, thread); a chat's, its own repository or its issue's (chat); a label's, every repository whose issues
-- bear it (label). The arguments after it name the columns a check reads: an update that changes none of them changes
-- nothing a check read, as a run's lease or an object's health doesn't. A row that moves to another repository, as an
-- issue can, changes both.
CREATE FUNCTION publication_row_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed jsonb;
    before jsonb;
    org uuid;
    repo uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        changed := to_jsonb(OLD);
    ELSE
        changed := to_jsonb(NEW);
    END IF;
    IF TG_OP = 'UPDATE' THEN
        before := to_jsonb(OLD);
        IF NOT EXISTS (SELECT 1 FROM unnest(TG_ARGV[1:TG_NARGS - 1]) AS col WHERE before -> col IS DISTINCT FROM changed -> col) THEN
            RETURN NULL;
        END IF;
    END IF;
    CASE TG_ARGV[0]
        WHEN 'repo' THEN
            org := changed ->> 'org_id';
            repo := changed ->> 'repo_id';
            IF before ->> 'repo_id' IS DISTINCT FROM changed ->> 'repo_id' AND before ->> 'repo_id' IS NOT NULL THEN
                PERFORM publication_changed((before ->> 'org_id')::uuid, (before ->> 'repo_id')::uuid);
            END IF;
        WHEN 'repository' THEN
            org := changed ->> 'org_id';
            repo := changed ->> 'id';
        WHEN 'organization' THEN
            PERFORM publication_changed((changed ->> 'id')::uuid, NULL);
            RETURN NULL;
        WHEN 'run' THEN
            SELECT r.org_id, r.repo_id INTO org, repo FROM job_runs r WHERE r.id = (changed ->> 'run_id')::uuid;
        WHEN 'environment' THEN
            SELECT e.org_id, e.repo_id INTO org, repo FROM environments e WHERE e.id = (changed ->> 'environment_id')::uuid;
        WHEN 'issue' THEN
            SELECT i.org_id, i.repo_id INTO org, repo FROM issues i WHERE i.id = (changed ->> 'issue_id')::uuid;
        WHEN 'subject' THEN
            SELECT i.org_id, i.repo_id INTO org, repo FROM issues i WHERE i.id = (changed ->> 'subject_id')::uuid;
        WHEN 'thread' THEN
            SELECT t.org_id, coalesce(t.repo_id, i.repo_id) INTO org, repo
            FROM chat_threads t LEFT JOIN issues i ON i.id = t.issue_id
            WHERE t.id = (changed ->> 'thread_id')::uuid AND t.conversation_id IS NULL;
        WHEN 'chat' THEN
            org := changed ->> 'org_id';
            repo := coalesce((changed ->> 'repo_id')::uuid, (SELECT i.repo_id FROM issues i WHERE i.id = (changed ->> 'issue_id')::uuid));
        WHEN 'label' THEN
            PERFORM publication_changed(i.org_id, i.repo_id)
            FROM (SELECT DISTINCT i.org_id, i.repo_id FROM issue_labels l JOIN issues i ON i.id = l.issue_id
                WHERE l.label_id = (changed ->> 'id')::uuid AND i.repo_id IS NOT NULL) i;
            RETURN NULL;
    END CASE;
    -- A row of no repository, such as an issue attached to none, shows in no check of a repository.
    IF repo IS NOT NULL THEN
        PERFORM publication_changed(org, repo);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Each trigger fires as its transaction commits, so a change is timed by when a check could first see it, and the
-- row it writes is locked only while the transaction commits, never for the whole of a long one. A deleted row counts
-- too: what a check read is gone. A row deleted with what it belongs to is counted by that: a step by its run, an
-- object by its environment, an event by its issue, a message by its chat, and nothing of a deleted repository, whose
-- checks go with it.
CREATE CONSTRAINT TRIGGER publication_changed AFTER UPDATE ON organizations DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('organization', 'slug', 'name');
CREATE CONSTRAINT TRIGGER publication_changed AFTER UPDATE ON repositories DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repository', 'slug', 'name', 'description');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON refs DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'sha');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON annotations DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'sha', 'name', 'summary', 'link');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON job_runs DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'trigger', 'definition', 'reason', 'ended_at');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON job_run_steps DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('run', 'name', 'reason');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON issues DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'repo_id', 'title', 'description');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT ON events DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (NEW.kind LIKE 'issue.%') EXECUTE FUNCTION publication_row_changed('subject');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR DELETE ON issue_labels DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('issue');
CREATE CONSTRAINT TRIGGER publication_changed AFTER UPDATE OR DELETE ON labels DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('label', 'name', 'description');
CREATE CONSTRAINT TRIGGER publication_changed AFTER DELETE ON chat_threads DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW WHEN (OLD.conversation_id IS NULL) EXECUTE FUNCTION publication_row_changed('chat');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON chat_messages DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('thread', 'body', 'deleted_at');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON reviews DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'sha', 'body');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON deliveries DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'trigger', 'reason');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON environments DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('repo', 'branch', 'namespace', 'revision', 'deleted_at');
CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON environment_objects DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_row_changed('environment', 'kind', 'namespace', 'name', 'message');

-- +goose StatementBegin
-- publication_secrets_changed records that what every check of the organization reads changed when one of its stored
-- secrets is added, deleted or given another value: a check searches for every stored secret's value, its
-- repositories' included, so a value stored after a scan may already sit in what the scan read.
CREATE FUNCTION publication_secrets_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    org uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        org := OLD.org_id;
    ELSE
        org := NEW.org_id;
    END IF;
    IF TG_OP = 'UPDATE' AND OLD.sealed_value = NEW.sealed_value THEN
        RETURN NULL;
    END IF;
    INSERT INTO publication_changes (org_id, repo_id, changed_at)
    SELECT checked.org_id, checked.repo_id, clock_timestamp() FROM (SELECT DISTINCT c.org_id, c.repo_id FROM publication_checks c WHERE c.org_id = org) checked
    ON CONFLICT (org_id, repo_id) DO UPDATE SET changed_at = excluded.changed_at;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER publication_changed AFTER INSERT OR UPDATE OR DELETE ON secrets DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION publication_secrets_changed();

SELECT isolate_organization('publication_changes');
SELECT close_to_visitors('publication_changes');

-- A finding in an organization's own content names the organization.
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object_kind_check,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'repository', 'annotation', 'run', 'log',
        'issue', 'label', 'comment', 'review', 'delivery', 'environment', 'organization'));

-- +goose Down
-- Rolling back forgets organizations' checks, and when what checks read changed.
DELETE FROM publication_checks WHERE repo_id IS NULL;
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object_kind_check,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'repository', 'annotation', 'run', 'log',
        'issue', 'label', 'comment', 'review', 'delivery', 'environment'));
DROP TRIGGER publication_changed ON secrets;
DROP FUNCTION publication_secrets_changed();
DROP TRIGGER publication_changed ON environment_objects;
DROP TRIGGER publication_changed ON environments;
DROP TRIGGER publication_changed ON deliveries;
DROP TRIGGER publication_changed ON reviews;
DROP TRIGGER publication_changed ON chat_messages;
DROP TRIGGER publication_changed ON chat_threads;
DROP TRIGGER publication_changed ON labels;
DROP TRIGGER publication_changed ON issue_labels;
DROP TRIGGER publication_changed ON events;
DROP TRIGGER publication_changed ON issues;
DROP TRIGGER publication_changed ON job_run_steps;
DROP TRIGGER publication_changed ON job_runs;
DROP TRIGGER publication_changed ON annotations;
DROP TRIGGER publication_changed ON refs;
DROP TRIGGER publication_changed ON repositories;
DROP TRIGGER publication_changed ON organizations;
DROP FUNCTION publication_row_changed();
DROP FUNCTION publication_changed(uuid, uuid);
DROP TABLE publication_changes;
DROP INDEX publication_checks_organization_unfinished;
DROP INDEX publication_checks_organization;
