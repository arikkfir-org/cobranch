-- The Back-office's lists: every organization and every user, newest first by ID (a UUIDv7), a page after a cursor's
-- ID, matching a pattern (ILIKE, its wildcards escaped by the caller).

-- AdminOrganizations lists the live organizations whose slug or name matches the pattern, with their member counts, what
-- they take of what their limits cap (their repositories but those being deleted, their artifacts, their runs' artifacts), their own limits, and whether each is public: Anonymous holds a role there.
-- name: AdminOrganizations :many
SELECT sqlc.embed(o), (SELECT count(*) FROM memberships m WHERE m.org_id = o.id) AS members,
    (SELECT count(*) FROM repositories r WHERE r.org_id = o.id AND r.deleting_at IS NULL) AS repositories,
    (SELECT coalesce(sum(p.size), 0) FROM packs p WHERE p.org_id = o.id AND p.state = 'active'
        AND NOT EXISTS (SELECT 1 FROM repositories d WHERE d.id = p.repo_id AND d.deleting_at IS NOT NULL))::bigint AS git_data,
    (SELECT coalesce(sum(octet_length(v.body)), 0) FROM artifacts f JOIN artifact_versions v ON v.artifact_id = f.id WHERE f.org_id = o.id)::bigint AS artifacts,
    (SELECT coalesce(sum(a.size_bytes), 0) FROM run_artifacts a JOIN job_runs j ON j.id = a.run_id WHERE j.org_id = o.id)::bigint AS run_artifacts,
    l.max_repositories AS own_repositories, l.max_git_data_bytes AS own_git_data, l.max_artifacts_bytes AS own_artifacts, l.max_run_artifacts_bytes AS own_run_artifacts,
    EXISTS (SELECT 1 FROM grants g WHERE g.principal_id = @anonymous_id::uuid AND g.scope = 'organization' AND g.scope_id = o.id)::boolean AS public
FROM organizations o
LEFT JOIN organization_limits l ON l.org_id = o.id
WHERE o.deleting_at IS NULL AND (sqlc.narg(after)::uuid IS NULL OR o.id < sqlc.narg(after)::uuid)
    AND (o.slug ILIKE @pattern OR o.name ILIKE @pattern)
ORDER BY o.id DESC
LIMIT @max_rows;

-- AdminUsers lists the users whose display name or an email matches the pattern, with their emails (and whether each is
-- verified, in the same order), the issuers they sign in with, their latest sign-in (their sign-up, itself a sign-in,
-- without an identity), the roles they hold at the installation, and how many organizations they belong to.
-- name: AdminUsers :many
SELECT p.id, p.display_name, p.username, p.suspended, p.created_at,
    coalesce((SELECT array_agg(e.email ORDER BY e.email) FROM principal_emails e WHERE e.principal_id = p.id), '{}')::text[] AS emails,
    coalesce((SELECT array_agg(e.verified ORDER BY e.email) FROM principal_emails e WHERE e.principal_id = p.id), '{}')::boolean[] AS verified,
    coalesce((SELECT array_agg(DISTINCT i.issuer ORDER BY i.issuer) FROM identities i WHERE i.principal_id = p.id), '{}')::text[] AS issuers,
    coalesce((SELECT max(i.last_sign_in_at) FROM identities i WHERE i.principal_id = p.id), p.created_at)::timestamptz AS last_sign_in_at,
    coalesce((SELECT array_agg(r.name ORDER BY r.name) FROM grants g JOIN roles r ON r.id = g.role_id
        WHERE g.principal_id = p.id AND g.scope = 'installation'), '{}')::text[] AS roles,
    (SELECT count(*) FROM memberships m WHERE m.user_id = p.id) AS organizations
FROM principals p
WHERE p.kind = 'user' AND (sqlc.narg(after)::uuid IS NULL OR p.id < sqlc.narg(after)::uuid)
    AND (p.display_name ILIKE @pattern OR EXISTS (SELECT 1 FROM principal_emails e WHERE e.principal_id = p.id AND e.email ILIKE @pattern))
ORDER BY p.id DESC
LIMIT @max_rows;

-- AdminStartProblems lists what the controller tried and failed to start and tries again, in every organization: the
-- queued runs, the queued deliveries and the waiting roots of deliveries, and the runs, roots and tasks whose pods the
-- cluster hasn't started, oldest first, each with what names it (a run's job, a delivery's target, a root's name, a
-- task's agent), what its members read of the failure, and the error itself. A task that works in no repository names
-- none.
-- name: AdminStartProblems :many
SELECT p.id, p.subject::text AS subject, o.slug AS org_slug, coalesce(repo.slug, '')::text AS repo_slug, p.number::bigint AS number, p.name::text AS name,
    p.reason::text AS reason, p.error::text AS error, p.since::timestamptz AS since, p.attempt_count::integer AS attempt_count,
    coalesce(p.retry_at, p.since)::timestamptz AS retry_at, p.stalled::boolean AS stalled
FROM (
    SELECT r.id, 'run' AS subject, r.org_id, r.repo_id, r.number, j.name, r.reason, r.start_error AS error, r.start_failed_at AS since,
        r.start_attempt_count AS attempt_count, r.lease_until AS retry_at, r.start_stalled_at IS NOT NULL AS stalled
    FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id
    WHERE r.start_failed_at IS NOT NULL
    UNION ALL
    SELECT d.id, 'delivery', d.org_id, d.repo_id, d.number, t.name, d.reason, d.start_error, d.start_failed_at, d.start_attempt_count,
        d.lease_until, d.start_stalled_at IS NOT NULL
    FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
    WHERE d.start_failed_at IS NOT NULL
    UNION ALL
    SELECT r.id, 'root', r.org_id, d.repo_id, d.number, r.name, r.reason, r.start_error, r.start_failed_at, r.start_attempt_count,
        r.start_retry_at, r.start_stalled_at IS NOT NULL
    FROM delivery_roots r JOIN deliveries d ON d.id = r.delivery_id
    WHERE r.start_failed_at IS NOT NULL AND r.ended_at IS NULL AND d.ended_at IS NULL
    UNION ALL
    SELECT t.id, 'task', t.org_id, t.repo_id, t.number, a.name, tp.wait_reason, tp.wait_error, tp.wait_since, 0, tp.wait_fails_at,
        tp.wait_stalled_at IS NOT NULL
    FROM agent_task_pods tp JOIN agent_tasks t ON t.id = tp.task_id JOIN agents a ON a.principal_id = t.agent_id
    WHERE tp.wait_since IS NOT NULL AND t.state IN ('running', 'waiting')
) p JOIN organizations o ON o.id = p.org_id LEFT JOIN repositories repo ON repo.id = p.repo_id
WHERE sqlc.narg(after)::uuid IS NULL OR p.id > sqlc.narg(after)::uuid
ORDER BY p.id
LIMIT @max_rows;
