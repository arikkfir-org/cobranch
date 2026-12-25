-- A filter can name issues by their identifiers. The API turns each identifier into its issue's number. So a page can
-- read every issue it links to in one list, and follow that list
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Filters, grouping and
-- sorting"). Only issue_values changes. It now gives an issue's number as its identifier.
-- +goose Up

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

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION issue_values(i issues, property text, repos uuid[], issue_repos uuid[]) RETURNS text[] LANGUAGE plpgsql STABLE AS $$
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
