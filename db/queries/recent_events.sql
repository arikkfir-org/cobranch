-- name: EventHorizon :one
-- The oldest transaction still running's ID: every event recorded below it is settled, committed or gone.
SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint AS horizon;

-- name: RecentEvents :many
-- The organization's events of kinds, of a repository and one of its branches when they're named, recorded after the
-- position (after_transaction_id, after_id) and below horizon, in the order they were recorded.
SELECT e.id, e.event, e.transaction_id
FROM recent_events e
WHERE e.org_id = @org_id
  AND e.kind = ANY (@kinds::text[])
  AND (sqlc.narg(repo_id)::uuid IS NULL OR e.repo_id = sqlc.narg(repo_id)::uuid)
  AND (sqlc.narg(branch)::text IS NULL OR event_names_branch(e.event, sqlc.narg(branch)::text))
  AND (e.transaction_id, e.id) > (@after_transaction_id::bigint, @after_id::uuid)
  AND e.transaction_id < @horizon::bigint
ORDER BY e.transaction_id, e.id
LIMIT @limit_count;

-- name: DeleteRecentEventsBefore :execrows
DELETE FROM recent_events WHERE recorded_at < @before::timestamptz;
