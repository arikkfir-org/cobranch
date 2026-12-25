-- Epics: an epic is an issue of another kind. It holds the issues of one large piece of work, and its status follows
-- theirs (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/epics.mdx).
-- +goose Up

-- Deleting an epic leaves its issues in none. Who set an epic's status last can be its issues.
ALTER TABLE issues ADD COLUMN kind text NOT NULL DEFAULT 'issue' CONSTRAINT issues_kind_check CHECK (kind IN ('issue', 'epic')),
    ADD COLUMN epic_id uuid CONSTRAINT issues_epic_id_fkey REFERENCES issues (id) ON DELETE SET NULL,
    ADD CONSTRAINT issues_epic_check CHECK (kind = 'issue' OR epic_id IS NULL),
    DROP CONSTRAINT issues_status_origin_check,
    ADD CONSTRAINT issues_status_origin_check CHECK (status_origin IN ('hand', 'branches', 'issues'));
CREATE INDEX issues_epic ON issues (epic_id) WHERE epic_id IS NOT NULL;

-- check_epic refuses an issue whose epic_id names an issue of another organization, or one that is no epic, as the
-- foreign key refuses one that isn't there.
-- +goose StatementBegin
CREATE FUNCTION check_epic() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM issues e WHERE e.id = NEW.epic_id AND e.org_id = NEW.org_id AND e.kind = 'epic') THEN
        RAISE EXCEPTION 'issue % is no epic of organization %', NEW.epic_id, NEW.org_id
            USING ERRCODE = 'foreign_key_violation', CONSTRAINT = 'issues_epic_id_fkey';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER check_epic BEFORE INSERT OR UPDATE OF epic_id ON issues
    FOR EACH ROW WHEN (NEW.epic_id IS NOT NULL) EXECUTE FUNCTION check_epic();

-- issue_values as 00169 has it, with an issue's kind and the number of the epic it is in. An epic that the viewer
-- doesn't read counts as none, as a related issue does.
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

-- issue_sort_key as 00172 has it, with the subject line of the epic an issue is in. It reads the epics of the
-- repositories in issue_repos, or every one when it is NULL. Without it, it reads none.
DROP FUNCTION issue_groups(issues, text, uuid[]);
DROP FUNCTION issue_sort_key(issues, text, uuid[]);
-- +goose StatementBegin
CREATE FUNCTION issue_sort_key(i issues, property text, repos uuid[], issue_repos uuid[] DEFAULT '{}') RETURNS text LANGUAGE plpgsql STABLE AS $$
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

-- issue_groups as 00166 has it, but it reads the epics that issue_repos lets it.
CREATE FUNCTION issue_groups(i issues, property text, repos uuid[], issue_repos uuid[] DEFAULT '{}') RETURNS TABLE (value text, rank text) LANGUAGE sql STABLE AS $$
    SELECT l.id::text, lower(l.name) FROM issue_labels il JOIN labels l ON l.id = il.label_id
    WHERE property = 'labels' AND il.issue_id = i.id
    UNION ALL
    SELECT 'none', NULL WHERE property = 'labels' AND NOT EXISTS (SELECT 1 FROM issue_labels il WHERE il.issue_id = i.id)
    UNION ALL
    SELECT coalesce((issue_values(i, property, repos, issue_repos))[1], 'none'),
           CASE property WHEN 'priority' THEN nullif(i.priority, 0)::text ELSE issue_sort_key(i, property, repos, issue_repos) END
    WHERE property NOT IN ('labels', '')
    UNION ALL
    SELECT '', NULL WHERE property = ''
$$;

-- issue_group_info as 00166 has it, with the epic a group's number names in the organization of org_id: its ID, number,
-- subject line and status, with the organization's issue key.
DROP FUNCTION issue_group_info(text, text);
CREATE FUNCTION issue_group_info(property text, value text, org_id uuid DEFAULT NULL) RETURNS jsonb LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN value IS NULL OR value = 'none' THEN NULL
        WHEN property IN ('assignee', 'creator') THEN
            (SELECT jsonb_build_object('id', p.id, 'display_name', p.display_name, 'username', p.username, 'kind', p.kind)
             FROM principals p WHERE p.id = value::uuid)
        WHEN property = 'labels' THEN
            (SELECT jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) FROM labels l WHERE l.id = value::uuid)
        WHEN property = 'repository' THEN
            (SELECT jsonb_build_object('id', r.id, 'slug', r.slug, 'name', r.name) FROM repositories r WHERE r.id = value::uuid)
        WHEN property = 'epic' THEN
            (SELECT jsonb_build_object('id', e.id, 'number', e.number, 'title', e.title, 'status', e.status, 'key', o.issue_key)
             FROM issues e JOIN organizations o ON o.id = e.org_id WHERE e.org_id = issue_group_info.org_id AND e.number = value::integer)
    END
$$;

-- webhook_issue as 00165 has it, with the issue's kind and its epic. Whoever reads the issue reads the event, so it
-- names the epic only when they read that too: the epic is about the same repository, or the issue is about none.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION webhook_issue(id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
SELECT jsonb_strip_nulls(jsonb_build_object('id', i.id, 'kind', i.kind, 'number', i.number, 'identifier', o.issue_key || '-' || i.number, 'title', i.title, 'status', i.status,
    'statusOrigin', i.status_origin,
    'epic', (SELECT jsonb_build_object('id', e.id, 'number', e.number, 'identifier', o.issue_key || '-' || e.number) FROM issues e
             WHERE e.id = i.epic_id AND (i.repo_id IS NULL OR e.repo_id = i.repo_id))))
FROM issues i JOIN organizations o ON o.id = i.org_id WHERE i.id = webhook_issue.id
$$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back makes an epic an issue, and forgets which issues were in it. A status that an epic's issues set was then
-- set by hand. The activity and the saved views forget the epics too.
DELETE FROM events WHERE kind = 'issue.changed' AND details -> 'changes' @> '[{"field": "epic"}]' AND jsonb_array_length(details -> 'changes') = 1;
UPDATE events e SET details = jsonb_set(e.details, '{changes}', (
    SELECT coalesce(jsonb_agg(c ORDER BY n), '[]') FROM jsonb_array_elements(e.details -> 'changes') WITH ORDINALITY AS x (c, n) WHERE c ->> 'field' <> 'epic'))
WHERE e.kind = 'issue.changed' AND e.details -> 'changes' @> '[{"field": "epic"}]';
UPDATE events e SET details = e.details - 'cause' || '{"statusOrigin": "hand"}'
WHERE e.kind = 'issue.changed' AND e.details ->> 'statusOrigin' = 'issues';
UPDATE issue_views v SET definition = v.definition || jsonb_build_object(
    'groupBy', coalesce(v.definition -> 'groupBy', '[]') - 'epic',
    'sort', coalesce(v.definition -> 'sort', '[]') - 'epic' - '-epic',
    'properties', coalesce(v.definition -> 'properties', '[]') - 'epic' - 'progress',
    'filter', coalesce(v.definition -> 'filter', '{}') || jsonb_build_object('conditions', (
        SELECT coalesce(jsonb_agg(c ORDER BY n), '[]') FROM jsonb_array_elements(coalesce(v.definition -> 'filter' -> 'conditions', '[]')) WITH ORDINALITY AS x (c, n)
        WHERE c ->> 'property' NOT IN ('kind', 'epic'))))
WHERE v.definition::text LIKE '%"epic"%' OR v.definition::text LIKE '%"-epic"%' OR v.definition::text LIKE '%"kind"%' OR v.definition::text LIKE '%"progress"%';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION webhook_issue(id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
SELECT jsonb_build_object('id', i.id, 'number', i.number, 'identifier', o.issue_key || '-' || i.number, 'title', i.title, 'status', i.status,
    'statusOrigin', i.status_origin)
FROM issues i JOIN organizations o ON o.id = i.org_id WHERE i.id = webhook_issue.id
$$;
-- +goose StatementEnd

DROP FUNCTION issue_group_info(text, text, uuid);
CREATE FUNCTION issue_group_info(property text, value text) RETURNS jsonb LANGUAGE sql STABLE AS $$
    SELECT CASE
        WHEN value IS NULL OR value = 'none' THEN NULL
        WHEN property IN ('assignee', 'creator') THEN
            (SELECT jsonb_build_object('id', p.id, 'display_name', p.display_name, 'username', p.username, 'kind', p.kind)
             FROM principals p WHERE p.id = value::uuid)
        WHEN property = 'labels' THEN
            (SELECT jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) FROM labels l WHERE l.id = value::uuid)
        WHEN property = 'repository' THEN
            (SELECT jsonb_build_object('id', r.id, 'slug', r.slug, 'name', r.name) FROM repositories r WHERE r.id = value::uuid)
    END
$$;

DROP FUNCTION issue_groups(issues, text, uuid[], uuid[]);
DROP FUNCTION issue_sort_key(issues, text, uuid[], uuid[]);
-- +goose StatementBegin
CREATE FUNCTION issue_sort_key(i issues, property text, repos uuid[]) RETURNS text LANGUAGE plpgsql STABLE AS $$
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
        WHEN 'created' THEN RETURN to_char(i.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'updated' THEN RETURN to_char(i.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        WHEN 'closed' THEN RETURN to_char(i.closed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US');
        ELSE RETURN NULL;
    END CASE;
END
$$;
-- +goose StatementEnd

CREATE FUNCTION issue_groups(i issues, property text, repos uuid[]) RETURNS TABLE (value text, rank text) LANGUAGE sql STABLE AS $$
    SELECT l.id::text, lower(l.name) FROM issue_labels il JOIN labels l ON l.id = il.label_id
    WHERE property = 'labels' AND il.issue_id = i.id
    UNION ALL
    SELECT 'none', NULL WHERE property = 'labels' AND NOT EXISTS (SELECT 1 FROM issue_labels il WHERE il.issue_id = i.id)
    UNION ALL
    SELECT coalesce((issue_values(i, property, repos, '{}'))[1], 'none'),
           CASE property WHEN 'priority' THEN nullif(i.priority, 0)::text ELSE issue_sort_key(i, property, repos) END
    WHERE property NOT IN ('labels', '')
    UNION ALL
    SELECT '', NULL WHERE property = ''
$$;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN ARRAY[i.number::text];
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

DROP TRIGGER check_epic ON issues;
DROP FUNCTION check_epic();
UPDATE issues SET status_origin = 'hand' WHERE status_origin = 'issues';
-- The update queues the issues' deferred trigger publication_changed. Fire it now, so the next ALTER may run.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE issues DROP CONSTRAINT issues_epic_check, DROP COLUMN epic_id, DROP COLUMN kind,
    DROP CONSTRAINT issues_status_origin_check,
    ADD CONSTRAINT issues_status_origin_check CHECK (status_origin IN ('hand', 'branches'));
