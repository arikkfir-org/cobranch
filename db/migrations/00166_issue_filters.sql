-- Issue filters: the functions that every list of issues runs. They say whether an issue meets a filter, which groups
-- it falls in, and which keys it sorts by. The API passes a filter to them as data, so no query text is built from it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Filters, grouping
-- and sorting").
-- +goose Up

-- issue_values is what an issue holds of a property that a filter compares, as text. It is one value, or any number
-- of them for labels, branches and relations. A property that isn't set holds none: no priority, no estimate, nobody
-- assigned. The viewer reads the repositories in repos. They read the issues of the repositories in issue_repos, or
-- every issue when it is NULL. A repository, a branch or a related issue elsewhere counts as not set, because the API
-- hides it from the viewer. Relations are the IDs of the other issues, whichever way each relation points.
CREATE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE sql STABLE AS $$
    SELECT CASE property
        WHEN 'status' THEN ARRAY[i.status]
        WHEN 'priority' THEN CASE WHEN i.priority > 0 THEN ARRAY[(ARRAY['urgent', 'high', 'medium', 'low'])[i.priority]] ELSE '{}' END
        WHEN 'estimate' THEN CASE WHEN i.estimate IS NOT NULL THEN ARRAY[i.estimate] ELSE '{}' END
        WHEN 'assignee' THEN CASE WHEN i.assignee_id IS NOT NULL THEN ARRAY[i.assignee_id::text] ELSE '{}' END
        WHEN 'creator' THEN CASE WHEN i.created_by IS NOT NULL THEN ARRAY[i.created_by::text] ELSE '{}' END
        WHEN 'repository' THEN CASE WHEN i.repo_id = ANY (repos) THEN ARRAY[i.repo_id::text] ELSE '{}' END
        WHEN 'labels' THEN ARRAY(SELECT il.label_id::text FROM issue_labels il WHERE il.issue_id = i.id)
        WHEN 'branches' THEN ARRAY(SELECT b.id::text FROM branch_issues bl JOIN branches b ON b.id = bl.branch_id
                                   WHERE bl.issue_id = i.id AND NOT bl.unlinked AND b.repo_id = ANY (repos))
        WHEN 'relations' THEN ARRAY(SELECT o.id::text FROM issues o
                                    WHERE o.id IN (SELECT ir.to_issue_id FROM issue_relations ir WHERE ir.from_issue_id = i.id
                                                   UNION ALL SELECT ir.from_issue_id FROM issue_relations ir WHERE ir.to_issue_id = i.id)
                                      AND (issue_repos IS NULL OR o.repo_id = ANY (issue_repos)))
        WHEN 'closed' THEN CASE WHEN i.closed_at IS NOT NULL THEN ARRAY['closed'] ELSE '{}' END
        ELSE '{}'
    END
$$;

-- issue_meets reports whether an issue meets one condition of a filter. The API has already checked the condition.
-- It has also turned "is" into "any of", "is not" into "none of" and "me" into the viewer. The value "none" stands for
-- a property that isn't set. Text is a pattern for the subject line and the description, then an issue number, 0 for
-- none. A condition that can't hold, such as one on when an open issue closed, isn't met.
CREATE FUNCTION issue_meets(i issues, c jsonb, repos uuid[], issue_repos uuid[]) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT coalesce(CASE c ->> 'operator'
        WHEN 'any_of' THEN v.held && v.wanted OR (cardinality(v.held) = 0 AND 'none' = ANY (v.wanted))
        WHEN 'none_of' THEN NOT (v.held && v.wanted OR (cardinality(v.held) = 0 AND 'none' = ANY (v.wanted)))
        WHEN 'is_set' THEN cardinality(v.held) > 0
        WHEN 'is_not_set' THEN cardinality(v.held) = 0
        WHEN 'before' THEN v.at < (c -> 'values' ->> 0)::timestamptz
        WHEN 'after' THEN v.at > (c -> 'values' ->> 0)::timestamptz
        WHEN 'contains' THEN i.title ILIKE (c -> 'values' ->> 0) OR i.description ILIKE (c -> 'values' ->> 0)
            OR i.number = (c -> 'values' ->> 1)::integer
    END, false)
    FROM (SELECT CASE WHEN c ->> 'operator' IN ('any_of', 'none_of', 'is_set', 'is_not_set') THEN issue_values(i, c ->> 'property', repos, issue_repos) END AS held,
                 ARRAY(SELECT jsonb_array_elements_text(c -> 'values')) AS wanted,
                 CASE c ->> 'property' WHEN 'created' THEN i.created_at WHEN 'updated' THEN i.updated_at WHEN 'closed' THEN i.closed_at END AS at) v
$$;

-- issue_matches reports whether an issue matches a filter: it meets every condition, or with match "any" at least one.
-- A filter without conditions matches every issue.
CREATE FUNCTION issue_matches(i issues, filter jsonb, repos uuid[], issue_repos uuid[]) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT CASE WHEN filter ->> 'match' = 'any' THEN coalesce(bool_or(issue_meets(i, c, repos, issue_repos)), true)
                ELSE coalesce(bool_and(issue_meets(i, c, repos, issue_repos)), true) END
    FROM jsonb_array_elements(coalesce(filter -> 'conditions', '[]')) c
$$;

-- issue_sort_key is the key an issue sorts by for a property, as text that sorts in the property's order. Status
-- sorts in workflow order, priority from urgent to low, estimate from XS to XL, people and repositories by name, and
-- times from the earliest. A property that isn't set has no key, and those issues come last. So does an empty
-- property, which sorts nothing.
CREATE FUNCTION issue_sort_key(i issues, property text, repos uuid[]) RETURNS text LANGUAGE sql STABLE AS $$
    SELECT CASE property
        WHEN 'identifier' THEN lpad(i.number::text, 10, '0')
        WHEN 'title' THEN lower(i.title)
        WHEN 'status' THEN lpad(array_position(ARRAY['backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate'],
                                               i.status)::text, 2, '0')
        WHEN 'priority' THEN nullif(i.priority, 0)::text
        WHEN 'estimate' THEN array_position(ARRAY['xs', 's', 'm', 'l', 'xl'], i.estimate)::text
        WHEN 'assignee' THEN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.assignee_id)
        WHEN 'creator' THEN (SELECT lower(p.display_name) FROM principals p WHERE p.id = i.created_by)
        WHEN 'repository' THEN (SELECT lower(r.name) FROM repositories r WHERE r.id = i.repo_id AND r.id = ANY (repos))
        WHEN 'created' THEN to_char(i.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US')
        WHEN 'updated' THEN to_char(i.updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US')
        WHEN 'closed' THEN to_char(i.closed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS.US')
    END
$$;

-- issue_groups lists the groups an issue falls in when a list groups by a property: each group's value and the rank
-- that orders the groups. An issue falls in one group, or in one for each of its labels. A property that isn't set
-- puts it in group "none", which has no rank and comes last. An empty property puts every issue in one group, "".
-- No list groups by relations, so the groups read no other issue.
CREATE FUNCTION issue_groups(i issues, property text, repos uuid[]) RETURNS TABLE (value text, rank text) LANGUAGE sql STABLE AS $$
    SELECT l.id::text, lower(l.name) FROM issue_labels il JOIN labels l ON l.id = il.label_id
    WHERE property = 'labels' AND il.issue_id = i.id
    UNION ALL
    SELECT 'none', NULL WHERE property = 'labels' AND NOT EXISTS (SELECT 1 FROM issue_labels il WHERE il.issue_id = i.id)
    UNION ALL
    SELECT coalesce((issue_values(i, property, repos, '{}'))[1], 'none'), issue_sort_key(i, property, repos) WHERE property NOT IN ('labels', '')
    UNION ALL
    SELECT '', NULL WHERE property = ''
$$;

-- issue_group_info describes a group of people, labels or repositories by what it names: a principal's name and
-- kind, a label's name and colour, or a repository's slug and name. Other groups, and group "none", have none.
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

-- +goose Down
DROP FUNCTION issue_group_info(text, text);
DROP FUNCTION issue_groups(issues, text, uuid[]);
DROP FUNCTION issue_sort_key(issues, text, uuid[]);
DROP FUNCTION issue_matches(issues, jsonb, uuid[], uuid[]);
DROP FUNCTION issue_meets(issues, jsonb, uuid[], uuid[]);
DROP FUNCTION issue_values(issues, text, uuid[], uuid[]);
