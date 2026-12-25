-- Issue filters: the functions that every list of issues runs. They say whether an issue meets a filter, which groups
-- it falls in, and which keys it sorts by. The API passes a filter to them as data, so no query text is built from it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Filters, grouping
-- and sorting").
--
-- A list calls them for every issue of the organization, so each call must be cheap. issue_groups is SQL, which
-- PostgreSQL inlines into the list's query. The others are PL/pgSQL. PostgreSQL can't inline them as SQL, because
-- they read other tables or loop over a filter's conditions. As SQL, each call would set up a query of its own, and a
-- list of 10,000 issues would take seconds. A PL/pgSQL call costs microseconds.
-- +goose Up

-- issue_values is what an issue holds of a property that a filter compares, as text. It is one value, or any number
-- of them for labels, branches and relations. A property that isn't set holds none: no priority, no estimate, nobody
-- assigned. The viewer reads the repositories in repos. They read the issues of the repositories in issue_repos, or
-- every issue when it is NULL. A repository, a branch or a related issue elsewhere counts as not set, because the API
-- hides it from the viewer. Relations are the IDs of the other issues, whichever way each relation points.
-- +goose StatementBegin
CREATE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE plpgsql STABLE AS $$
BEGIN
    CASE property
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

-- issue_meets reports whether an issue meets one condition of a filter. The API has already checked the condition.
-- It has also turned "is" into "any of", "is not" into "none of" and "me" into the viewer. The value "none" stands for
-- a property that isn't set. Text is a pattern for the subject line and the description, then an issue number, 0 for
-- none. A condition that can't hold, such as one on when an open issue closed, isn't met.
-- +goose StatementBegin
CREATE FUNCTION issue_meets(i issues, c jsonb, repos uuid[], issue_repos uuid[]) RETURNS boolean LANGUAGE plpgsql STABLE AS $$
DECLARE
    held text[];
    at timestamptz;
BEGIN
    CASE c ->> 'operator'
        WHEN 'any_of', 'none_of', 'is_set', 'is_not_set' THEN
            held := issue_values(i, c ->> 'property', repos, issue_repos);
            CASE c ->> 'operator'
                WHEN 'is_set' THEN RETURN cardinality(held) > 0;
                WHEN 'is_not_set' THEN RETURN cardinality(held) = 0;
                WHEN 'any_of' THEN RETURN coalesce(c -> 'values' ?| held OR (cardinality(held) = 0 AND c -> 'values' ? 'none'), false);
                ELSE RETURN NOT coalesce(c -> 'values' ?| held OR (cardinality(held) = 0 AND c -> 'values' ? 'none'), false);
            END CASE;
        WHEN 'before', 'after' THEN
            at := CASE c ->> 'property' WHEN 'created' THEN i.created_at WHEN 'updated' THEN i.updated_at WHEN 'closed' THEN i.closed_at END;
            IF c ->> 'operator' = 'before' THEN
                RETURN coalesce(at < (c -> 'values' ->> 0)::timestamptz, false);
            END IF;
            RETURN coalesce(at > (c -> 'values' ->> 0)::timestamptz, false);
        WHEN 'contains' THEN
            RETURN coalesce(i.title ILIKE (c -> 'values' ->> 0) OR i.description ILIKE (c -> 'values' ->> 0)
                            OR i.number = (c -> 'values' ->> 1)::integer, false);
        ELSE RETURN false;
    END CASE;
END
$$;
-- +goose StatementEnd

-- issue_matches reports whether an issue matches a filter: it meets every condition, or with match "any" at least one.
-- A filter without conditions matches every issue.
-- +goose StatementBegin
CREATE FUNCTION issue_matches(i issues, filter jsonb, repos uuid[], issue_repos uuid[]) RETURNS boolean LANGUAGE plpgsql STABLE AS $$
DECLARE
    conditions jsonb := coalesce(filter -> 'conditions', '[]');
    anyMatch boolean := coalesce(filter ->> 'match' = 'any', false);
BEGIN
    FOR n IN 0 .. jsonb_array_length(conditions) - 1 LOOP
        IF issue_meets(i, conditions -> n, repos, issue_repos) = anyMatch THEN
            RETURN anyMatch;
        END IF;
    END LOOP;
    RETURN jsonb_array_length(conditions) = 0 OR NOT anyMatch;
END
$$;
-- +goose StatementEnd

-- issue_sort_key is the key an issue sorts by for a property, as text that sorts in the property's order. Status
-- sorts in workflow order, priority from low to urgent, estimate from XS to XL, people and repositories by name, and
-- times from the earliest. A property that isn't set has no key, and those issues come last. So does an empty
-- property, which sorts nothing.
-- +goose StatementBegin
CREATE FUNCTION issue_sort_key(i issues, property text, repos uuid[]) RETURNS text LANGUAGE plpgsql STABLE AS $$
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

-- issue_groups lists the groups an issue falls in when a list groups by a property: each group's value and the rank
-- that orders the groups. An issue falls in one group, or in one for each of its labels. A property that isn't set
-- puts it in group "none", which has no rank and comes last. An empty property puts every issue in one group, "".
-- The groups come in the order of issue_sort_key, but those of priorities come from urgent to low.
-- No list groups by relations, so the groups read no other issue.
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
