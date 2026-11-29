-- LockCheckedRepository locks the organization's repository to the end of the transaction, so two checks started at
-- once are made one after the other: no row when the repository isn't the organization's.
-- name: LockCheckedRepository :one
SELECT id FROM repositories WHERE id = @repo_id AND org_id = @org_id FOR NO KEY UPDATE;

-- UnfinishedPublicationCheck finds the repository's check that is pending or being scanned, which a repository has
-- one of at most.
-- name: UnfinishedPublicationCheck :one
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.truncated, c.created_by, c.created_at, c.started_at, c.finished_at, c.version,
    0::bigint AS finding_count, 0::bigint AS open_finding_count
FROM publication_checks c WHERE c.repo_id = @repo_id AND c.state IN ('pending', 'scanning');

-- InsertPublicationCheck writes a check, pending and due at once.
-- name: InsertPublicationCheck :one
INSERT INTO publication_checks (id, org_id, repo_id, sources, created_by)
VALUES (@id, @org_id, @repo_id, @sources, @actor_id::uuid)
RETURNING id, org_id, repo_id, state, reason, sources, refs, file_count, skipped_file_count, commit_count, tag_count,
    searched_secret_count, unsearched_secret_count, truncated, created_by, created_at, started_at, finished_at, version,
    0::bigint AS finding_count, 0::bigint AS open_finding_count;

-- PublicationCheck reads a check with how many findings it has, and how many of them nobody decided.
-- name: PublicationCheck :one
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.truncated, c.created_by, c.created_at, c.started_at, c.finished_at, c.version,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id) AS finding_count,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id AND f.decision IS NULL) AS open_finding_count
FROM publication_checks c WHERE c.id = $1;

-- PublicationChecks lists a repository's checks, the newest first, from before the check that before_at and before_id
-- name, or from the newest without one, each with how many findings it has and how many nobody decided.
-- name: PublicationChecks :many
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.truncated, c.created_by, c.created_at, c.started_at, c.finished_at, c.version,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id) AS finding_count,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id AND f.decision IS NULL) AS open_finding_count
FROM publication_checks c
WHERE c.org_id = @org_id AND c.repo_id = @repo_id
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (c.created_at, c.id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY c.created_at DESC, c.id DESC LIMIT @row_limit;

-- PublicationFindings lists a check's findings in the order it found them, each with its secret's name as it is now,
-- or as the check found it once the secret is gone.
-- name: PublicationFindings :many
SELECT f.id, f.check_id, f.kind, f.rule, f.secret_id, coalesce(s.name, f.secret_name, '')::text AS secret_name, f.object_kind, f.object_sha,
    f.commit_sha, f.path, f.line, f.occurrence_count, f.decision, f.decided_by, f.decided_at, f.version
FROM publication_findings f LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.check_id = $1 ORDER BY f.id;

-- PublicationFinding reads a finding.
-- name: PublicationFinding :one
SELECT f.id, f.check_id, f.kind, f.rule, f.secret_id, coalesce(s.name, f.secret_name, '')::text AS secret_name, f.object_kind, f.object_sha,
    f.commit_sha, f.path, f.line, f.occurrence_count, f.decision, f.decided_by, f.decided_at, f.version
FROM publication_findings f LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.id = $1;

-- PublicationFindingVersion locks a finding to the end of the transaction and reads its version, with its check and
-- organization, for the event of its decision.
-- name: PublicationFindingVersion :one
SELECT f.version, f.check_id, c.org_id, c.repo_id FROM publication_findings f JOIN publication_checks c ON c.id = f.check_id
WHERE f.id = $1 FOR UPDATE OF f;

-- DecidePublicationFinding records what a person decided of a finding, or takes the decision back with none.
-- name: DecidePublicationFinding :exec
UPDATE publication_findings SET decision = sqlc.narg(decision)::text,
    decided_by = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE @actor_id::uuid END,
    decided_at = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE now() END
WHERE id = @id;

-- ClaimPublicationCheck claims the check that has been due longest and that no worker holds, for lease_seconds: a
-- pending one, or one a worker that stopped was scanning, whose scan counts as a failed attempt. Checks other workers
-- are claiming are skipped.
-- name: ClaimPublicationCheck :one
UPDATE publication_checks SET state = 'scanning', lease_until = now() + make_interval(secs => @lease_seconds::float8), started_at = now(),
    attempts = attempts + CASE WHEN state = 'scanning' THEN 1 ELSE 0 END
WHERE id = (
    SELECT c.id FROM publication_checks c
    WHERE c.state IN ('pending', 'scanning') AND c.due_at <= now() AND (c.lease_until IS NULL OR c.lease_until < now())
    ORDER BY c.due_at, c.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING id, org_id, repo_id, state, reason, sources, refs, file_count, skipped_file_count, commit_count, tag_count,
    searched_secret_count, unsearched_secret_count, truncated, created_by, created_at, started_at, finished_at, version,
    attempts, lease_until;

-- FinishPublicationCheck records how a scan ended, if the worker still holds the check under the lease it claimed: a
-- check done or failed is due nothing more, and one whose attempt failed is pending again until due_at.
-- name: FinishPublicationCheck :execrows
UPDATE publication_checks SET state = @state, reason = sqlc.narg(reason), lease_until = NULL,
    due_at = sqlc.narg(due_at)::timestamptz,
    attempts = CASE WHEN @state::text = 'done' THEN attempts ELSE attempts + 1 END,
    finished_at = CASE WHEN @state::text IN ('done', 'failed') THEN now() ELSE NULL END,
    refs = coalesce(sqlc.narg(refs)::jsonb, refs),
    file_count = @file_count, skipped_file_count = @skipped_file_count, commit_count = @commit_count, tag_count = @tag_count,
    searched_secret_count = @searched_secret_count, unsearched_secret_count = @unsearched_secret_count, truncated = @truncated
WHERE id = @id AND lease_until = @lease_until;

-- InsertPublicationFindings writes a check's findings, one for each element of the arrays, in their order: an empty
-- rule, secret ID, secret name, commit, path or line is none.
-- name: InsertPublicationFindings :exec
INSERT INTO publication_findings (id, org_id, check_id, kind, rule, secret_id, secret_name, object_kind, object_sha, commit_sha, path, line,
    occurrence_count)
SELECT unnest(@ids::uuid[]), @org_id::uuid, @check_id::uuid, unnest(@kinds::text[]), nullif(unnest(@rules::text[]), ''),
    nullif(unnest(@secret_ids::text[]), '')::uuid, nullif(unnest(@secret_names::text[]), ''), unnest(@object_kinds::text[]),
    unnest(@object_shas::text[]), nullif(unnest(@commit_shas::text[]), ''), nullif(unnest(@paths::text[]), ''),
    nullif(unnest(@lines::int[]), 0), unnest(@occurrence_counts::int[]);
