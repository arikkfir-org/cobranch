-- Sharing one issue: Issue reader and Issue editor are roles held on one issue alone, beside what its repository and its
-- organization give (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-access.mdx).
-- +goose Up

-- An issue is a scope of its own, whose roles no repository and no organization grants.
ALTER TABLE roles DROP CONSTRAINT roles_scope_check;
ALTER TABLE roles ADD CONSTRAINT roles_scope_check CHECK (scope IN ('installation', 'organization', 'repository', 'issue'));
ALTER TABLE grants DROP CONSTRAINT grants_scope_check;
ALTER TABLE grants ADD CONSTRAINT grants_scope_check CHECK (scope IN ('installation', 'organization', 'repository', 'secret', 'artifact', 'user', 'issue'));
INSERT INTO roles (id, scope, name, description, permissions, built_in) VALUES
    ('00000000-0000-7000-8000-000000000401', 'issue', 'Issue reader', 'Reads one issue, its comments and its open files.', '{issues.read}', true),
    ('00000000-0000-7000-8000-000000000402', 'issue', 'Issue editor', 'Reads and changes one issue, and comments on it.', '{issues.read,issues.write}', true)
ON CONFLICT (id) DO NOTHING;

-- +goose StatementBegin
-- delete_issue_grants takes the grants on an issue with it, also when its repository or its organization goes.
CREATE FUNCTION delete_issue_grants() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM grants WHERE scope = 'issue' AND scope_id = OLD.id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER delete_grants AFTER DELETE ON issues FOR EACH ROW EXECUTE FUNCTION delete_issue_grants();

-- +goose StatementBegin
-- issue_permissions as 00178 has it, with the grants on the issue itself.
CREATE OR REPLACE FUNCTION issue_permissions(principal uuid, issue uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM issues i
    JOIN grants g ON g.principal_id = principal
        AND ((g.scope = 'organization' AND g.scope_id = i.org_id) OR (g.scope = 'repository' AND g.scope_id = i.repo_id)
            OR (g.scope = 'issue' AND g.scope_id = i.id))
    JOIN roles r ON r.id = g.role_id
    WHERE i.id = issue
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- notify_grant_changes as 00068 has it, with a grant on an issue: it names the issue, whose chat checks its readers
-- again, and its organization.
CREATE OR REPLACE FUNCTION notify_grant_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    g grants;
    org uuid;
BEGIN
    FOREACH g IN ARRAY ARRAY[OLD, NEW] LOOP
        CONTINUE WHEN g IS NULL OR g.scope_id IS NULL;
        org := NULL;
        CASE g.scope
            WHEN 'organization' THEN
                org := g.scope_id;
            WHEN 'repository' THEN
                PERFORM pg_notify('cobranch_changes', g.scope_id::text);
                SELECT r.org_id INTO org FROM repositories r WHERE r.id = g.scope_id;
            WHEN 'secret' THEN
                SELECT s.org_id INTO org FROM secrets s WHERE s.id = g.scope_id;
            WHEN 'artifact' THEN
                SELECT a.org_id INTO org FROM artifacts a WHERE a.id = g.scope_id;
            WHEN 'issue' THEN
                PERFORM pg_notify('cobranch_changes', g.scope_id::text);
                SELECT i.org_id INTO org FROM issues i WHERE i.id = g.scope_id;
            ELSE
                NULL;
        END CASE;
        IF org IS NOT NULL THEN
            PERFORM pg_notify('cobranch_changes', org::text);
        END IF;
    END LOOP;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- issue_values and issue_sort_key as 00174 has them, but issue_repos also holds the single issues the viewer reads,
-- beside the repositories whose issues they read. An ID is one or the other, so one array holds both, and the functions
-- keep the signature that the release before this one calls while it still runs.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN ARRAY[i.number::text];
        WHEN 'kind' THEN RETURN ARRAY[i.kind];
        WHEN 'epic' THEN RETURN ARRAY(SELECT e.number::text FROM issues e WHERE e.id = i.epic_id AND (issue_repos IS NULL OR e.repo_id = ANY (issue_repos) OR e.id = ANY (issue_repos)));
        WHEN 'status' THEN RETURN ARRAY[i.status];
        WHEN 'priority' THEN RETURN CASE WHEN i.priority > 0 THEN ARRAY[(ARRAY['urgent', 'high', 'medium', 'low'])[i.priority]] ELSE '{}' END;
        WHEN 'estimate' THEN RETURN CASE WHEN i.estimate IS NOT NULL THEN ARRAY[i.estimate] ELSE '{}' END;
        WHEN 'assignee' THEN RETURN CASE WHEN i.assignee_id IS NOT NULL THEN ARRAY[i.assignee_id::text] ELSE '{}' END;
        WHEN 'creator' THEN RETURN CASE WHEN i.created_by IS NOT NULL THEN ARRAY[i.created_by::text] ELSE '{}' END;
        WHEN 'repository' THEN RETURN CASE WHEN i.repo_id = ANY (repos) THEN ARRAY[i.repo_id::text] ELSE '{}' END;
        WHEN 'labels' THEN RETURN ARRAY(SELECT il.label_id::text FROM issue_labels il WHERE il.issue_id = i.id);
        WHEN 'branches' THEN RETURN ARRAY(SELECT b.id::text FROM branch_issues bl JOIN branches b ON b.id = bl.branch_id
                                          WHERE bl.issue_id = i.id AND NOT bl.unlinked AND b.repo_id = ANY (repos));
        WHEN 'relations' THEN RETURN ARRAY(SELECT o.id::text FROM issues o
                                           WHERE o.id IN (SELECT ir.to_issue_id FROM issue_relations ir WHERE ir.from_issue_id = i.id
                                                          UNION ALL SELECT ir.from_issue_id FROM issue_relations ir WHERE ir.to_issue_id = i.id)
                                             AND (issue_repos IS NULL OR o.repo_id = ANY (issue_repos) OR o.id = ANY (issue_repos)));
        WHEN 'closed' THEN RETURN CASE WHEN i.closed_at IS NOT NULL THEN ARRAY['closed'] ELSE '{}' END;
        ELSE RETURN '{}';
    END CASE;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_sort_key(i issues, property text, repos uuid[], issue_repos uuid[] DEFAULT '{}') RETURNS text LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN lpad(i.number::text, 10, '0');
        WHEN 'title' THEN RETURN lower(i.title);
        WHEN 'status' THEN RETURN lpad(array_position(ARRAY['backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'], i.status)::text, 2, '0');
        WHEN 'priority' THEN RETURN nullif(5 - i.priority, 5)::text;
        WHEN 'estimate' THEN RETURN array_position(ARRAY['xs', 's', 'm', 'l', 'xl'], i.estimate)::text;
        WHEN 'assignee' THEN RETURN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.assignee_id);
        WHEN 'creator' THEN RETURN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.created_by);
        WHEN 'repository' THEN RETURN (SELECT lower(r.name) FROM repositories r WHERE r.id = i.repo_id AND r.id = ANY (repos));
        WHEN 'epic' THEN RETURN (SELECT lower(e.title) FROM issues e WHERE e.id = i.epic_id AND (issue_repos IS NULL OR e.repo_id = ANY (issue_repos) OR e.id = ANY (issue_repos)));
        WHEN 'created' THEN RETURN to_char(i.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'updated' THEN RETURN to_char(i.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'closed' THEN RETURN to_char(i.closed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        ELSE RETURN NULL;
    END CASE;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back takes back every issue that was shared: the audit log keeps who held them.
DELETE FROM grants WHERE scope = 'issue';
DELETE FROM roles WHERE scope = 'issue';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_sort_key(i issues, property text, repos uuid[], issue_repos uuid[] DEFAULT '{}') RETURNS text LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN lpad(i.number::text, 10, '0');
        WHEN 'title' THEN RETURN lower(i.title);
        WHEN 'status' THEN RETURN lpad(array_position(ARRAY['backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'], i.status)::text, 2, '0');
        WHEN 'priority' THEN RETURN nullif(5 - i.priority, 5)::text;
        WHEN 'estimate' THEN RETURN array_position(ARRAY['xs', 's', 'm', 'l', 'xl'], i.estimate)::text;
        WHEN 'assignee' THEN RETURN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.assignee_id);
        WHEN 'creator' THEN RETURN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.created_by);
        WHEN 'repository' THEN RETURN (SELECT lower(r.name) FROM repositories r WHERE r.id = i.repo_id AND r.id = ANY (repos));
        WHEN 'epic' THEN RETURN (SELECT lower(e.title) FROM issues e WHERE e.id = i.epic_id AND (issue_repos IS NULL OR e.repo_id = ANY (issue_repos)));
        WHEN 'created' THEN RETURN to_char(i.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'updated' THEN RETURN to_char(i.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'closed' THEN RETURN to_char(i.closed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        ELSE RETURN NULL;
    END CASE;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN ARRAY[i.number::text];
        WHEN 'kind' THEN RETURN ARRAY[i.kind];
        WHEN 'epic' THEN RETURN ARRAY(SELECT e.number::text FROM issues e WHERE e.id = i.epic_id AND (issue_repos IS NULL OR e.repo_id = ANY (issue_repos)));
        WHEN 'status' THEN RETURN ARRAY[i.status];
        WHEN 'priority' THEN RETURN CASE WHEN i.priority > 0 THEN ARRAY[(ARRAY['urgent', 'high', 'medium', 'low'])[i.priority]] ELSE '{}' END;
        WHEN 'estimate' THEN RETURN CASE WHEN i.estimate IS NOT NULL THEN ARRAY[i.estimate] ELSE '{}' END;
        WHEN 'assignee' THEN RETURN CASE WHEN i.assignee_id IS NOT NULL THEN ARRAY[i.assignee_id::text] ELSE '{}' END;
        WHEN 'creator' THEN RETURN CASE WHEN i.created_by IS NOT NULL THEN ARRAY[i.created_by::text] ELSE '{}' END;
        WHEN 'repository' THEN RETURN CASE WHEN i.repo_id = ANY (repos) THEN ARRAY[i.repo_id::text] ELSE '{}' END;
        WHEN 'labels' THEN RETURN ARRAY(SELECT il.label_id::text FROM issue_labels il WHERE il.issue_id = i.id);
        WHEN 'branches' THEN RETURN ARRAY(SELECT b.id::text FROM branch_issues bl JOIN branches b ON b.id = bl.branch_id
                                          WHERE bl.issue_id = i.id AND NOT bl.unlinked AND b.repo_id = ANY (repos));
        WHEN 'relations' THEN RETURN ARRAY(SELECT o.id::text FROM issues o
                                           WHERE o.id IN (SELECT ir.to_issue_id FROM issue_relations ir WHERE ir.from_issue_id = i.id
                                                          UNION ALL SELECT ir.from_issue_id FROM issue_relations ir WHERE ir.to_issue_id = i.id)
                                             AND (issue_repos IS NULL OR o.repo_id = ANY (issue_repos)));
        WHEN 'closed' THEN RETURN CASE WHEN i.closed_at IS NOT NULL THEN ARRAY['closed'] ELSE '{}' END;
        ELSE RETURN '{}';
    END CASE;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_grant_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    g grants;
    org uuid;
BEGIN
    FOREACH g IN ARRAY ARRAY[OLD, NEW] LOOP
        CONTINUE WHEN g IS NULL OR g.scope_id IS NULL;
        org := NULL;
        CASE g.scope
            WHEN 'organization' THEN
                org := g.scope_id;
            WHEN 'repository' THEN
                PERFORM pg_notify('cobranch_changes', g.scope_id::text);
                SELECT r.org_id INTO org FROM repositories r WHERE r.id = g.scope_id;
            WHEN 'secret' THEN
                SELECT s.org_id INTO org FROM secrets s WHERE s.id = g.scope_id;
            WHEN 'artifact' THEN
                SELECT a.org_id INTO org FROM artifacts a WHERE a.id = g.scope_id;
            ELSE
                NULL;
        END CASE;
        IF org IS NOT NULL THEN
            PERFORM pg_notify('cobranch_changes', org::text);
        END IF;
    END LOOP;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_permissions(principal uuid, issue uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM issues i
    JOIN grants g ON g.principal_id = principal
        AND ((g.scope = 'organization' AND g.scope_id = i.org_id) OR (g.scope = 'repository' AND g.scope_id = i.repo_id))
    JOIN roles r ON r.id = g.role_id
    WHERE i.id = issue
$$;
-- +goose StatementEnd

DROP TRIGGER delete_grants ON issues;
DROP FUNCTION delete_issue_grants();
ALTER TABLE grants DROP CONSTRAINT grants_scope_check;
ALTER TABLE grants ADD CONSTRAINT grants_scope_check CHECK (scope IN ('installation', 'organization', 'repository', 'secret', 'artifact', 'user'));
ALTER TABLE roles DROP CONSTRAINT roles_scope_check;
ALTER TABLE roles ADD CONSTRAINT roles_scope_check CHECK (scope IN ('installation', 'organization', 'repository'));
