-- name: InsertRepository :exec
INSERT INTO repositories (id, org_id, slug, name, description, object_format, created_by, created_at)
VALUES (@id, @org_id, @slug, @name, @description, @object_format, @created_by, @created_at);

-- ClaimRepositorySlug gives the repository the slug in its organization, taking it from the repository that had it
-- before, whose old slug stops redirecting; repositories' own unique slug refuses one another repository has now.
-- name: ClaimRepositorySlug :exec
INSERT INTO repository_slugs (org_id, slug, repo_id) VALUES ($1, $2, $3)
ON CONFLICT (org_id, slug) DO UPDATE SET repo_id = EXCLUDED.repo_id, created_at = now()
WHERE repository_slugs.repo_id <> EXCLUDED.repo_id;

-- RepositoryBySlug finds one of the organization's repositories by any slug it has had there.
-- name: RepositoryBySlug :one
SELECT sqlc.embed(r) FROM repositories r JOIN repository_slugs s ON s.repo_id = r.id WHERE s.org_id = $1 AND s.slug = $2;

-- name: RepositoryByID :one
SELECT * FROM repositories WHERE id = $1;

-- name: UpdateRepository :execrows
UPDATE repositories SET slug = @slug, name = @name, description = @description
WHERE id = @id AND deleting_at IS NULL;

-- RepositoriesAmong lists those of ids that are the organization's live repositories, by slug.
-- name: RepositoriesAmong :many
SELECT * FROM repositories WHERE org_id = @org_id AND id = ANY (@ids::uuid[]) AND deleting_at IS NULL ORDER BY slug;

-- RepositoryPermissions lists the permissions the principal holds at the repository: those of the roles its grants
-- there give, those of its roles at the repository's organization, and, for an agent the repository's main
-- /cobranch.yaml declares, those it declares there until it is retired, each kept to the repository's own, which
-- repo_permissions lists. A repository being deleted gives nobody anything.
-- name: RepositoryPermissions :many
SELECT DISTINCT p.permission::text AS permission FROM (
    SELECT unnest(r.permissions) AS permission FROM grants g JOIN roles r ON r.id = g.role_id
    WHERE g.principal_id = @principal_id AND g.scope = 'repository' AND g.scope_id = @repo_id::uuid
    UNION ALL
    SELECT unnest(r.permissions) FROM grants g JOIN roles r ON r.id = g.role_id JOIN repositories rp ON rp.org_id = g.scope_id
    WHERE g.principal_id = @principal_id AND g.scope = 'organization' AND rp.id = @repo_id::uuid
    UNION ALL
    SELECT unnest(a.permissions) FROM agents a
    WHERE a.principal_id = @principal_id AND a.repo_id = @repo_id::uuid AND a.retired_at IS NULL
) p WHERE p.permission = ANY (@repo_permissions::text[])
  AND EXISTS (SELECT 1 FROM repositories l WHERE l.id = @repo_id::uuid AND l.deleting_at IS NULL)
ORDER BY 1;

-- RepositoriesWith lists the IDs of the organization's repositories where the principal holds the permission,
-- through a grant on the repository, a role at the organization, or what a repository's agent declares there: every
-- one of them when a role at the organization holds it. A repository being deleted is none of them.
-- name: RepositoriesWith :many
SELECT rp.id FROM repositories rp WHERE rp.org_id = @org_id AND rp.deleting_at IS NULL AND (
    EXISTS (SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
            WHERE g.principal_id = @principal_id AND g.scope = 'organization' AND g.scope_id = rp.org_id
              AND @permission::text = ANY (r.permissions))
    OR EXISTS (SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id
               WHERE g.principal_id = @principal_id AND g.scope = 'repository' AND g.scope_id = rp.id
                 AND @permission::text = ANY (r.permissions))
    OR EXISTS (SELECT 1 FROM agents a
               WHERE a.principal_id = @principal_id AND a.repo_id = rp.id AND a.retired_at IS NULL
                 AND @permission::text = ANY (a.permissions)))
ORDER BY rp.slug;

-- PublicRepositoryPermissions lists what Anonymous's grants on the repository give, which everyone holds there: none
-- while the installation forbids public access or the repository's organization is private, since a repository is
-- public only inside a public organization. Anonymous's grant at the organization never reaches the repository.
-- Anonymous's grants are anonymous_grants(), with a preview's, as PublicOrganizationPermissions reads them.
-- name: PublicRepositoryPermissions :many
SELECT DISTINCT unnest(r.permissions)::text AS permission FROM anonymous_grants() g JOIN roles r ON r.id = g.role_id
JOIN repositories rp ON rp.id = g.scope_id
WHERE g.scope = 'repository' AND g.scope_id = @repo_id::uuid AND rp.deleting_at IS NULL
  AND (SELECT s.public_access FROM installation_settings s) = 'allowed'
  AND EXISTS (SELECT 1 FROM anonymous_grants() o WHERE o.scope = 'organization' AND o.scope_id = rp.org_id)
ORDER BY 1;

-- PublicRepositoriesWith lists the IDs of the organization's repositories where Anonymous's grants give the permission
-- to everyone, as PublicRepositoryPermissions answers at each.
-- name: PublicRepositoriesWith :many
SELECT rp.id FROM repositories rp
WHERE rp.org_id = @org_id::uuid AND rp.deleting_at IS NULL AND (SELECT s.public_access FROM installation_settings s) = 'allowed'
  AND EXISTS (SELECT 1 FROM anonymous_grants() o WHERE o.scope = 'organization' AND o.scope_id = rp.org_id)
  AND EXISTS (SELECT 1 FROM anonymous_grants() g JOIN roles r ON r.id = g.role_id
              WHERE g.scope = 'repository' AND g.scope_id = rp.id
                AND @permission::text = ANY (r.permissions))
ORDER BY rp.slug;

-- RepositoryVisibilities lists the IDs of the organization's repositories that aren't Private, each with whether it is
-- public: Anonymous holds a role on it and at the organization, whatever the installation allows. Any other is
-- Internal, which a user besides its creator and the organization's Owners reads, through a grant on the repository or
-- a role at the organization. Agents and API keys don't count, so an agent that reads every repository leaves
-- them Private.
-- name: RepositoryVisibilities :many
SELECT v.id, v.public FROM (
    SELECT rp.id,
           (EXISTS (SELECT 1 FROM anonymous_grants() a WHERE a.scope = 'repository' AND a.scope_id = rp.id)
            AND EXISTS (SELECT 1 FROM anonymous_grants() a WHERE a.scope = 'organization' AND a.scope_id = rp.org_id))::boolean AS public,
           EXISTS (
               SELECT 1 FROM grants g JOIN roles r ON r.id = g.role_id JOIN principals p ON p.id = g.principal_id AND p.kind = 'user'
               WHERE 'repo.read' = ANY (r.permissions) AND g.principal_id IS DISTINCT FROM rp.created_by
                 AND ((g.scope = 'repository' AND g.scope_id = rp.id) OR (g.scope = 'organization' AND g.scope_id = rp.org_id))
                 AND NOT EXISTS (SELECT 1 FROM grants o WHERE o.principal_id = g.principal_id AND o.role_id = @owner_role_id
                                   AND o.scope = 'organization' AND o.scope_id = rp.org_id)) AS shared
    FROM repositories rp WHERE rp.org_id = @org_id AND rp.deleting_at IS NULL
) v WHERE v.public OR v.shared;

-- RepositoryGrants lists the roles that reach the repository, with who holds them and since when, by display name:
-- each principal's grants on the repository, then its roles at the repository's organization, which reach every
-- repository of it.
-- name: RepositoryGrants :many
SELECT g.principal_id, p.kind, p.display_name, p.username, g.scope, g.created_at, sqlc.embed(r) FROM grants g JOIN roles r ON r.id = g.role_id
JOIN principals p ON p.id = g.principal_id
WHERE (g.scope = 'repository' AND g.scope_id = @repo_id::uuid)
   OR (g.scope = 'organization' AND g.scope_id = (SELECT rp.org_id FROM repositories rp WHERE rp.id = @repo_id::uuid))
ORDER BY p.display_name, g.principal_id, g.scope DESC, r.name;

-- RepositoryRoles lists the roles a repository grants: the built-in repository roles first, in the order migration 2
-- gives them, then the organization's own; never those Anonymous alone holds, which nobody grants.
-- name: RepositoryRoles :many
SELECT * FROM roles WHERE ((scope = 'repository' AND built_in) OR org_id = @org_id::uuid) AND NOT id = ANY (@anonymous_role_ids::uuid[])
ORDER BY built_in DESC, id;

-- Grantee finds a principal that may hold grants in the organization: one of its members, or one of its API keys,
-- and whether it is a repository's agent.
-- name: Grantee :one
SELECT p.id, p.kind, p.display_name, p.username,
    EXISTS (SELECT 1 FROM agents a WHERE a.principal_id = p.id AND a.repo_id IS NOT NULL) AS declared
FROM principals p
WHERE p.id = @principal_id AND (p.org_id = @org_id::uuid
    OR EXISTS (SELECT 1 FROM memberships m WHERE m.org_id = @org_id::uuid AND m.user_id = p.id));

-- DeleteRepositoryGrant takes one role from the principal on the repository.
-- name: DeleteRepositoryGrant :execrows
DELETE FROM grants WHERE principal_id = $1 AND role_id = $2 AND scope = 'repository' AND scope_id = @repo_id::uuid;

-- DeleteRepositoryGrantsAt takes every role the principal holds on the organization's repositories: they go with the
-- membership.
-- name: DeleteRepositoryGrantsAt :execrows
DELETE FROM grants g USING repositories r
WHERE g.principal_id = @principal_id AND g.scope = 'repository' AND g.scope_id = r.id AND r.org_id = @org_id::uuid;

-- RepositoryByPath finds a repository by its organization's slug and its own, each one it has or had, as Git's URLs
-- name them.
-- name: RepositoryByPath :one
SELECT sqlc.embed(r) FROM repositories r
JOIN repository_slugs rs ON rs.repo_id = r.id
JOIN organization_slugs os ON os.org_id = r.org_id
WHERE os.slug = @org_slug AND rs.slug = @repo_slug;

-- RepositorySummaries sums up each of those of ids that are the organization's repositories: its open branches (the
-- live ones but main and those merged already) and how many of them are Ready, when its last push was recorded, and
-- how its main's head stands by its annotations: failing when one failed, running when one is pending or in
-- progress, passing when every one succeeded, none without any.
-- Working says whether one of its job runs or deliveries is running now, on any branch. Its icon is the path of the
-- image its README on main shows, at the commit of main it was found at; '' for both before or without one.
-- name: RepositorySummaries :many
SELECT r.id AS repo_id,
    count(b.id) FILTER (WHERE b.name <> 'main' AND b.status IS DISTINCT FROM 'merged')::integer AS open_branches,
    count(b.id) FILTER (WHERE b.name <> 'main' AND b.status = 'ready')::integer AS ready_branches,
    lp.committed_at AS last_push_at,
    (SELECT CASE WHEN count(a.id) = 0 THEN 'none' WHEN bool_or(a.status = 'failed') THEN 'failing'
            WHEN bool_or(a.status IN ('pending', 'in_progress')) THEN 'running' ELSE 'passing' END
        FROM branches m JOIN annotations a ON a.repo_id = m.repo_id AND a.sha = m.head
        WHERE m.repo_id = r.id AND m.name = 'main' AND m.archived_at IS NULL)::text AS main_status,
    (EXISTS (SELECT 1 FROM job_runs jr WHERE jr.repo_id = r.id AND jr.state = 'running')
        OR EXISTS (SELECT 1 FROM deliveries d WHERE d.repo_id = r.id AND d.state IN ('rendering', 'applying', 'deleting')))::boolean AS working,
    coalesce(i.path, '')::text AS icon_path,
    (CASE WHEN coalesce(i.path, '') = '' THEN '' ELSE i.sha END)::text AS icon_commit
FROM repositories r
LEFT JOIN branches b ON b.repo_id = r.id AND b.archived_at IS NULL AND NOT starts_with(b.name, 'cobranch/')
LEFT JOIN pushes lp ON lp.id = (SELECT p.id FROM pushes p WHERE p.repo_id = r.id ORDER BY p.committed_at DESC LIMIT 1)
LEFT JOIN repository_icons i ON i.repo_id = r.id
WHERE r.org_id = @org_id AND r.id = ANY (@ids::uuid[])
GROUP BY r.id, lp.committed_at, i.path, i.sha;

-- HomePublicRepositories lists at most row_limit of the public repositories of public organizations that were pushed
-- to, without those of without_ids, each with its organization's slug and name and when its last push was recorded:
-- newest push first, then by organization slug and repository slug. With paged, only those after the one
-- after_pushed_at, after_org_slug and after_slug name. It reads across organizations, for the home, and only these
-- columns: nothing a visitor couldn't read by opening each organization in turn.
-- name: HomePublicRepositories :many
SELECT r.id, o.slug AS org_slug, o.name AS org_name, r.slug, r.name, r.description, lp.committed_at AS pushed_at
FROM repositories r
JOIN organizations o ON o.id = r.org_id
JOIN pushes lp ON lp.id = (SELECT p.id FROM pushes p WHERE p.repo_id = r.id ORDER BY p.committed_at DESC, p.id DESC LIMIT 1)
WHERE r.public AND o.public AND o.deleting_at IS NULL AND r.deleting_at IS NULL AND r.id <> ALL (@without_ids::uuid[])
  AND (NOT @paged::boolean
    OR lp.committed_at < @after_pushed_at::timestamptz
    OR (lp.committed_at = @after_pushed_at::timestamptz AND (o.slug, r.slug) > (@after_org_slug::text, @after_slug::text)))
ORDER BY lp.committed_at DESC, o.slug, r.slug
LIMIT @row_limit;
