-- name: TransactionSnapshot :one
-- The transactions running now: the oldest one's ID, below which every event recorded is settled, committed or gone,
-- or the next one's when none is running; their IDs, in order; and the ID the next transaction to begin takes.
SELECT pg_snapshot_xmin(s.snapshot)::text::bigint AS oldest_running_id,
       ARRAY(SELECT x::text::bigint FROM pg_snapshot_xip(s.snapshot) AS x ORDER BY 1)::bigint[] AS running_ids,
       pg_snapshot_xmax(s.snapshot)::text::bigint AS next_id
FROM (SELECT pg_current_snapshot() AS snapshot) AS s;

-- name: RecentEvents :many
-- The organization's events of kinds, of a repository and one of its branches when they're named, recorded after the
-- position (after_transaction_id, after_id) and below horizon, and at since or later when it's named, in the order
-- they were recorded; when unsettled_next_id is set, only those of the transactions unsettled_ids and from
-- unsettled_next_id on.
SELECT e.id, e.event, e.transaction_id
FROM recent_events e
WHERE e.org_id = @org_id
  AND e.kind = ANY (@kinds::text[])
  AND (sqlc.narg(repo_id)::uuid IS NULL OR e.repo_id = sqlc.narg(repo_id)::uuid)
  AND (sqlc.narg(branch)::text IS NULL OR event_names_branch(e.event, sqlc.narg(branch)::text))
  AND (e.transaction_id, e.id) > (@after_transaction_id::bigint, @after_id::uuid)
  AND e.transaction_id < @horizon::bigint
  AND (sqlc.narg(since)::timestamptz IS NULL OR e.recorded_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(unsettled_next_id)::bigint IS NULL OR e.transaction_id >= sqlc.narg(unsettled_next_id)::bigint
       OR e.transaction_id = ANY (@unsettled_ids::bigint[]))
ORDER BY e.transaction_id, e.id
LIMIT @limit_count;

-- name: DeleteRecentEventsBefore :execrows
DELETE FROM recent_events WHERE recorded_at < @before::timestamptz;
