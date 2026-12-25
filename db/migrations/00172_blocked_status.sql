-- Status Blocked: an issue's work waits for something, whether or not an issue of the organization blocks it. It is
-- open, and comes after In progress. A person or an agent sets it
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Statuses").
-- +goose Up

ALTER TABLE issues DROP CONSTRAINT issues_status_check,
    ADD CONSTRAINT issues_status_check CHECK (status IN ('backlog', 'todo', 'in_progress', 'blocked', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'));

-- issue_sort_key as 00166 has it, with Blocked in the order of the statuses.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_sort_key(i issues, property text, repos uuid[]) RETURNS text LANGUAGE plpgsql STABLE AS $$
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

-- A view that shows which issue blocks each names the property blocked_by, so nobody reads it as the status.
UPDATE issue_views SET definition = jsonb_set(definition, '{properties}', (
    SELECT jsonb_agg(CASE WHEN p = '"blocked"' THEN '"blocked_by"' ELSE p END ORDER BY n)
    FROM jsonb_array_elements(definition -> 'properties') WITH ORDINALITY AS x (p, n)))
WHERE definition -> 'properties' ? 'blocked';

-- +goose Down
-- Rolling back makes a Blocked issue In progress, the open status nearest to it, and its activity says the same. A
-- saved filter that names Blocked stays, and matches no issue.
UPDATE issue_views SET definition = jsonb_set(definition, '{properties}', (
    SELECT jsonb_agg(CASE WHEN p = '"blocked_by"' THEN '"blocked"' ELSE p END ORDER BY n)
    FROM jsonb_array_elements(definition -> 'properties') WITH ORDINALITY AS x (p, n)))
WHERE definition -> 'properties' ? 'blocked_by';
UPDATE events e SET details = jsonb_set(e.details, '{changes}', (
    SELECT jsonb_agg(CASE WHEN c ->> 'field' = 'status' THEN c
        || CASE WHEN c ->> 'from' = 'blocked' THEN '{"from": "in_progress"}' ELSE '{}' END::jsonb
        || CASE WHEN c ->> 'to' = 'blocked' THEN '{"to": "in_progress"}' ELSE '{}' END::jsonb
        ELSE c END ORDER BY x.n)
    FROM jsonb_array_elements(e.details -> 'changes') WITH ORDINALITY AS x (c, n)))
WHERE e.kind = 'issue.changed' AND e.details -> 'changes' @> '[{"field": "status"}]';
UPDATE issues SET status = 'in_progress' WHERE status = 'blocked';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_sort_key(i issues, property text, repos uuid[]) RETURNS text LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
        WHEN 'identifier' THEN RETURN lpad(i.number::text, 10, '0');
        WHEN 'title' THEN RETURN lower(i.title);
        WHEN 'status' THEN RETURN lpad(array_position(ARRAY['backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'], i.status)::text, 2, '0');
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

-- The update queues the issues' deferred trigger publication_changed. Fire it now, so the next ALTER may run.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE issues DROP CONSTRAINT issues_status_check,
    ADD CONSTRAINT issues_status_check CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'));
