-- Artifacts an organization shares: an artifact of no repository, once shared with the whole organization, is reached by a
-- role held at the organization, as those of its repositories are, so its Owners manage it while its owner is away
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/artifacts.mdx#access).
-- +goose Up
-- +goose StatementBegin
-- artifact_permissions, as 00178 made it, but that a grant at the organization also reaches an artifact of no repository
-- while its organization audience is view or edit.
CREATE OR REPLACE FUNCTION artifact_permissions(principal uuid, artifact uuid) RETURNS TABLE (permission text) LANGUAGE sql STABLE AS $$
    SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id
    WHERE g.principal_id = principal AND g.scope = 'artifact' AND g.scope_id = artifact
    UNION ALL
    SELECT unnest(r.permissions) FROM artifacts a
    JOIN grants g ON g.principal_id = principal
        AND ((g.scope = 'repository' AND g.scope_id = a.repo_id)
            OR (g.scope = 'organization' AND g.scope_id = a.org_id AND (a.repo_id IS NOT NULL OR a.organization_access <> 'none')))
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

-- +goose Down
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
    UNION ALL
    SELECT 'artifacts.read' WHERE EXISTS (
        SELECT 1 FROM issue_artifacts ia
        WHERE ia.artifact_id = artifact AND ia.open_to_readers
          AND EXISTS (SELECT 1 FROM issue_permissions(principal, ia.issue_id) ip WHERE ip.permission = 'issues.read'))
$$;
-- +goose StatementEnd
