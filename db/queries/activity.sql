-- OrganizationActivity lists, newest first, at most lim of what happened in the organization's repositories of
-- repo_ids before the point before_at and before_id name (from the newest without one): its events of pushes, with
-- the refs they moved, the branches they merged into main and the archived branch they restored, of reviews, with
-- the live branch whose head they
-- reviewed, of archived branches deleted for good, with the name and head they had,
-- of repositories created, and of mirrors that found refs someone else wrote or began to fail, with the
-- remote and what the event says of it, a drift how the sync that found it ended; and its deliveries that ended,
-- succeeded or failed, but those that applied a render again, as their environment's target, with their environment's
-- branch, or the tag they delivered. Each with who acted, the app they acted through, if any, and the repository.
-- name: OrganizationActivity :many
SELECT a.id, a.at::timestamptz AS at, a.kind::text AS kind, a.actor_id, coalesce(p.display_name, '')::text AS actor_name, p.username AS actor_username,
    coalesce(p.kind, '')::text AS actor_kind, r.id AS repo_id, r.slug AS repo_slug,
    coalesce(pu.ref_updates, '[]'::jsonb) AS ref_updates, coalesce(pu.merged_heads, '[]'::jsonb) AS merged, a.commits::int AS commits,
    coalesce(a.sha, '')::text AS sha, a.review_state::text AS review_state, coalesce(rb.name, a.deleted_branch, '')::text AS branch,
    a.delivery_number::bigint AS delivery_number, a.delivery_kind::text AS delivery_kind,
    a.delivery_state::text AS delivery_state, env.branch AS environment_branch, a.delivery_tag,
    a.mirror_url::text AS mirror_url, a.mirror_drifted_ref_count::int AS mirror_drifted_ref_count, a.mirror_sync_result::text AS mirror_sync_result,
    a.mirror_reason::text AS mirror_reason,
    coalesce(a.restored_branch_id, '00000000-0000-0000-0000-000000000000'::uuid)::uuid AS restored_branch_id,
    coalesce(a.client_id, '')::text AS client_id, coalesce(a.client_name, '')::text AS client_name
FROM (
    SELECT e.id, e.at, e.kind, e.actor_id,
        CASE WHEN e.kind IN ('review.submitted', 'mirror.drifted', 'mirror.failed') THEN (e.details ->> 'repo')::uuid ELSE e.subject_id END AS repo_id,
        CASE WHEN e.kind = 'repo.pushed' THEN (e.details ->> 'push')::uuid END AS push_id,
        coalesce((e.details ->> 'commits')::int, 0) AS commits,
        CASE WHEN e.kind = 'branch.deleted' THEN e.details ->> 'head' ELSE e.details ->> 'sha' END AS sha,
        coalesce(e.details ->> 'state', '') AS review_state,
        CASE WHEN e.kind = 'branch.deleted' THEN e.details ->> 'branch' END AS deleted_branch,
        0::bigint AS delivery_number, '' AS delivery_kind, '' AS delivery_state, NULL::text AS delivery_tag, NULL::uuid AS environment_id,
        CASE WHEN e.kind LIKE 'mirror.%' THEN coalesce(e.details ->> 'url', '') ELSE '' END AS mirror_url,
        CASE WHEN e.kind = 'mirror.drifted' THEN coalesce((e.details ->> 'refCount')::int, 0) ELSE 0 END AS mirror_drifted_ref_count,
        CASE WHEN e.kind <> 'mirror.drifted' THEN '' WHEN coalesce((e.details ->> 'repaired')::boolean, false) THEN 'synced'
            WHEN coalesce((e.details ->> 'paused')::boolean, false) THEN 'waiting' ELSE 'failed' END AS mirror_sync_result,
        CASE WHEN e.kind = 'mirror.failed' THEN coalesce(e.details ->> 'reason', '') ELSE '' END AS mirror_reason,
        (e.details ->> 'restoredBranchID')::uuid AS restored_branch_id, e.client_id, e.client_name
    FROM events e
    WHERE e.org_id = @org_id AND e.kind IN ('repo.pushed', 'repo.created', 'review.submitted', 'branch.deleted', 'mirror.drifted', 'mirror.failed')
    UNION ALL
    SELECT d.id, d.ended_at, 'delivery.ended', t.target_id, d.repo_id, NULL, 0, d.sha, '', NULL, d.number, d.kind, d.state, d.tag, d.environment_id, '', 0, '', '', NULL,
        NULL, NULL
    FROM deliveries d JOIN environments t ON t.id = d.environment_id
    WHERE d.org_id = @org_id AND d.ended_at IS NOT NULL AND d.kind <> 'resync' AND d.state IN ('succeeded', 'failed')
) a
JOIN repositories r ON r.id = a.repo_id
LEFT JOIN principals p ON p.id = a.actor_id
LEFT JOIN pushes pu ON pu.id = a.push_id
LEFT JOIN environments env ON env.id = a.environment_id
LEFT JOIN LATERAL (SELECT b.name FROM branches b
    WHERE a.kind = 'review.submitted' AND b.repo_id = r.id AND b.head = a.sha AND b.archived_at IS NULL
    ORDER BY b.name = 'main', b.updated_at DESC LIMIT 1) rb ON true
WHERE r.id = ANY (@repo_ids::uuid[])
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (a.at, a.id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY a.at DESC, a.id DESC
LIMIT @lim;
