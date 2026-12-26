-- Quotas: the limits the installation's settings and an organization's own set, the locks under which a transaction
-- counts what a limit caps, and the usage it counts.

-- LockLimit holds a lock of the subject's, a user or an organization, for the limit named, until the transaction
-- ends: transactions that count what the limit caps there, and may add to it, run one at a time.
-- name: LockLimit :exec
SELECT pg_advisory_xact_lock(hashtext('cobranch.limit.' || sqlc.arg(limit_name)::text), hashtext(sqlc.arg(subject)::uuid::text));

-- InstallationLimits reads the limits the installation's settings set, NULL where they set none.
-- name: InstallationLimits :one
SELECT organizations_per_user, repositories_per_organization, git_data_per_organization, artifacts_per_organization, run_artifacts_per_organization,
    run_artifacts_total
FROM installation_settings;

-- OrganizationLimits reads the organization's own limits, NULL where it takes the installation's; no row for an
-- organization without any.
-- name: OrganizationLimits :one
SELECT max_repositories, max_git_data_bytes, max_artifacts_bytes, max_run_artifacts_bytes FROM organization_limits WHERE org_id = $1;

-- CountRepositories counts the organization's repositories, but those being deleted.
-- name: CountRepositories :one
SELECT count(*) FROM repositories WHERE org_id = $1 AND deleting_at IS NULL;

-- GitData sums the bytes of the organization's repositories' active packs, but those of repositories being deleted.
-- name: GitData :one
SELECT coalesce(sum(p.size), 0)::bigint FROM packs p WHERE p.org_id = $1 AND p.state = 'active'
  AND NOT EXISTS (SELECT 1 FROM repositories d WHERE d.id = p.repo_id AND d.deleting_at IS NOT NULL);

-- PackActive reports whether the repository lists the pack, active: a push that brings it again adds no Git data.
-- name: PackActive :one
SELECT EXISTS (SELECT FROM packs WHERE repo_id = $1 AND name = $2 AND state = 'active');

-- OwnLimits reads the organization's own limits, with their version; no row for an organization without any yet.
-- name: OwnLimits :one
SELECT * FROM organization_limits WHERE org_id = $1;

-- InsertOwnLimits writes an organization's first own limits, by who; no row when another change wrote them first.
-- name: InsertOwnLimits :one
INSERT INTO organization_limits (org_id, max_repositories, max_git_data_bytes, max_artifacts_bytes, max_run_artifacts_bytes, updated_at, updated_by)
VALUES (@org_id, sqlc.narg(max_repositories), sqlc.narg(max_git_data_bytes), sqlc.narg(max_artifacts_bytes),
    sqlc.narg(max_run_artifacts_bytes), @updated_at, @updated_by)
ON CONFLICT (org_id) DO NOTHING
RETURNING *;

-- ChangeOwnLimits writes an organization's own limits, by who, unless their version is no longer the one the change
-- read: then it changes no row.
-- name: ChangeOwnLimits :one
UPDATE organization_limits
SET max_repositories = sqlc.narg(max_repositories), max_git_data_bytes = sqlc.narg(max_git_data_bytes),
    max_artifacts_bytes = sqlc.narg(max_artifacts_bytes), max_run_artifacts_bytes = sqlc.narg(max_run_artifacts_bytes), updated_at = @updated_at, updated_by = @updated_by
WHERE org_id = @org_id AND version = @version
RETURNING *;

-- OrganizationUsage counts the organization's repositories and sums the bytes of their active packs, but those of
-- repositories being deleted, the bytes of every version of its artifacts, and the bytes of the archives its runs
-- registered.
-- name: OrganizationUsage :one
SELECT (SELECT count(*) FROM repositories r WHERE r.org_id = @org_id::uuid AND r.deleting_at IS NULL)::bigint AS repositories,
       (SELECT coalesce(sum(p.size), 0) FROM packs p WHERE p.org_id = @org_id::uuid AND p.state = 'active'
          AND NOT EXISTS (SELECT 1 FROM repositories d WHERE d.id = p.repo_id AND d.deleting_at IS NOT NULL))::bigint AS git_data,
       (SELECT coalesce(sum(octet_length(v.body)), 0) FROM artifacts f JOIN artifact_versions v ON v.artifact_id = f.id WHERE f.org_id = @org_id::uuid)::bigint AS artifacts,
       (SELECT coalesce(sum(a.size_bytes), 0) FROM run_artifacts a JOIN job_runs j ON j.id = a.run_id WHERE j.org_id = @org_id::uuid)::bigint AS run_artifacts;

-- RepositoriesGitData sums the bytes of the active packs of each of ids that is the organization's repository; one
-- without any has no row.
-- name: RepositoriesGitData :many
SELECT repo_id, sum(size)::bigint AS git_data FROM packs
WHERE org_id = @org_id AND repo_id = ANY (@ids::uuid[]) AND state = 'active'
GROUP BY repo_id;

-- RunArtifactsBytes sums the bytes of the archives runs registered, kept or about to be, an organization's runs' or
-- every run's without one, but the one artifact a registration replaces.
-- name: RunArtifactsBytes :one
SELECT coalesce(sum(a.size_bytes), 0)::bigint FROM run_artifacts a JOIN job_runs j ON j.id = a.run_id
WHERE (sqlc.narg(org_id)::uuid IS NULL OR j.org_id = sqlc.narg(org_id)::uuid) AND (a.run_id, a.name) IS DISTINCT FROM (@run_id::uuid, @name::text);

-- ArtifactsBytes sums the bytes of every version of the organization's artifacts.
-- name: ArtifactsBytes :one
SELECT coalesce(sum(octet_length(v.body)), 0)::bigint FROM artifacts a JOIN artifact_versions v ON v.artifact_id = a.id
WHERE a.org_id = @org_id;
