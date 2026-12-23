-- LogFindings lists the repository's log findings, or with a non-zero run number those of its run, the newest first,
-- from before the finding that before_at and before_id name, or from the newest without one, each with its run's number
-- and its secret's name as it is now, or as it was found once the secret is gone.
-- name: LogFindings :many
SELECT f.id, f.org_id, f.repo_id, f.run_id, r.number AS run_number, f.container, f.kind, f.rule, f.secret_id,
    coalesce(s.name, f.secret_name, '')::text AS secret_name, f.line, f.decision, f.reason, f.decided_by, f.decided_at, f.created_at, f.version
FROM log_findings f JOIN job_runs r ON r.id = f.run_id LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.org_id = @org_id AND f.repo_id = @repo_id AND (@run_number::bigint = 0 OR r.number = @run_number)
    AND (sqlc.narg(before_at)::timestamptz IS NULL OR (f.created_at, f.id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY f.created_at DESC, f.id DESC LIMIT @row_limit;

-- LogFinding reads a log finding.
-- name: LogFinding :one
SELECT f.id, f.org_id, f.repo_id, f.run_id, r.number AS run_number, f.container, f.kind, f.rule, f.secret_id,
    coalesce(s.name, f.secret_name, '')::text AS secret_name, f.line, f.decision, f.reason, f.decided_by, f.decided_at, f.created_at, f.version
FROM log_findings f JOIN job_runs r ON r.id = f.run_id LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.id = $1;

-- LogFindingVersion locks a log finding to the end of the transaction and reads its version, with its organization,
-- repository and run, for the event of its decision.
-- name: LogFindingVersion :one
SELECT version, org_id, repo_id, run_id FROM log_findings WHERE id = $1 FOR UPDATE;

-- DecideLogFinding records what a person decided of a log finding and why, or takes the decision back with none.
-- name: DecideLogFinding :exec
UPDATE log_findings SET decision = sqlc.narg(decision)::text, reason = sqlc.narg(reason)::text,
    decided_by = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE @actor_id::uuid END,
    decided_at = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE now() END
WHERE id = @id;

-- InsertLogFindings writes a run's log findings, one for each element of the arrays, in their order, but those it holds
-- already: an empty rule, secret ID or secret name is none.
-- name: InsertLogFindings :exec
INSERT INTO log_findings (org_id, repo_id, run_id, container, kind, rule, secret_id, secret_name, line)
SELECT @org_id::uuid, @repo_id::uuid, @run_id::uuid, unnest(@containers::text[]), unnest(@kinds::text[]), nullif(unnest(@rules::text[]), ''),
    nullif(unnest(@secret_ids::text[]), '')::uuid, nullif(unnest(@secret_names::text[]), ''), unnest(@lines::int[])
ON CONFLICT DO NOTHING;
