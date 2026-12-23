-- ClaimQueueCandidate claims, until claimed_until, the open candidate that has been due longest and that nobody holds,
-- or whose claim lapsed, skipping any another transaction claims and any of an organization or a repository being
-- deleted, whose work ends at once. It answers the candidate, how many times it was woken, and the database's time,
-- which its timeout is measured by.
-- name: ClaimQueueCandidate :one
UPDATE merge_queue_candidates c SET claimed_until = @claimed_until::timestamptz
WHERE c.id = (SELECT x.id FROM merge_queue_candidates x
        JOIN organizations o ON o.id = x.org_id JOIN repositories r ON r.id = x.repo_id
        WHERE x.ended_at IS NULL AND x.due_at <= now() AND (x.claimed_until IS NULL OR x.claimed_until < now())
          AND o.deleting_at IS NULL AND r.deleting_at IS NULL
        ORDER BY x.due_at, x.id LIMIT 1 FOR UPDATE OF x SKIP LOCKED)
RETURNING c.id, c.org_id, c.repo_id, c.number, c.branch_id, c.branch, c.principal_id, c.auto_merge_version, c.head, c.base, c.sha,
    c.created_at, c.timeout_at, c.wake_count, now()::timestamptz AS checked_at;

-- ReleaseQueueCandidate frees an open candidate's claim. It is due again at its timeout, unless something woke it
-- since it was claimed, at wake_count: it is due now then.
-- name: ReleaseQueueCandidate :exec
UPDATE merge_queue_candidates SET claimed_until = NULL, due_at = CASE WHEN wake_count = @wake_count THEN timeout_at ELSE due_at END
WHERE id = @id AND ended_at IS NULL;

-- QueueHolder reads who a candidate is for: their kind, name, whether they are suspended, and the first email they
-- hold verified, which its commits write.
-- name: QueueHolder :one
SELECT p.kind, p.display_name, p.username, p.suspended,
    coalesce((SELECT e.email FROM principal_emails e WHERE e.principal_id = p.id AND e.verified ORDER BY e.created_at, e.email LIMIT 1), '')::text AS email
FROM principals p WHERE p.id = @id;

-- QueueSettings reads what the repository's queue goes by: the annotations main requires, and main's tip, NULL
-- without main.
-- name: QueueSettings :one
SELECT coalesce(m.annotations, '{}')::text[] AS annotations, f.sha AS main_tip
FROM repositories r
LEFT JOIN merge_requirements m ON m.repo_id = r.id AND m.branch = 'main'
LEFT JOIN refs f ON f.repo_id = r.id AND f.name = 'refs/heads/main'
WHERE r.id = @repo_id;

-- CandidateBusy reports whether anything still runs on the repository's commit sha: a push of it that has yet to be
-- processed, which queues its runs and deliveries, a run that hasn't ended, or a delivery that hasn't. The push that
-- lands the commit, landing_push_id, doesn't count.
-- name: CandidateBusy :one
SELECT (EXISTS (SELECT 1 FROM pushes p WHERE p.repo_id = @repo_id AND p.processed_at IS NULL AND p.id <> @landing_push_id
            AND p.ref_updates @> jsonb_build_array(jsonb_build_object('new', @sha::text)))
    OR EXISTS (SELECT 1 FROM job_runs r WHERE r.repo_id = @repo_id AND r.sha = @sha AND r.state IN ('waiting', 'queued', 'running'))
    OR EXISTS (SELECT 1 FROM deliveries d WHERE d.repo_id = @repo_id AND d.sha = @sha
            AND d.state IN ('waiting', 'queued', 'rendering', 'applying')))::boolean AS busy;

-- MergeQueue lists the repository's queued auto-merges, first first: each branch, the head it was queued at, when,
-- and who holds its auto-merge, at which version.
-- name: MergeQueue :many
SELECT a.branch_id, b.name, a.queued_head::text AS queued_head, a.queued_at::timestamptz AS queued_at, a.version, a.principal_id,
    p.display_name AS holder_name, p.username AS holder_username
FROM auto_merges a JOIN branches b ON b.id = a.branch_id JOIN principals p ON p.id = a.principal_id
WHERE a.repo_id = @repo_id AND a.queued_head IS NOT NULL
ORDER BY a.queued_at, a.branch_id;

-- ClaimQueueFront claims, until claimed_until, the first branch in the queue of a repository that tests no candidate,
-- while it stands Ready at the head it was queued at and nobody holds it, or its claim lapsed. It skips any another
-- transaction claims, and any of an organization or a repository being deleted. It answers the branch, who holds its
-- auto-merge, how long the candidate may take, which is default_timeout_seconds unless main's /cobranch.yaml sets it,
-- and the number the candidate takes.
-- name: ClaimQueueFront :one
UPDATE auto_merges a SET claimed_until = @claimed_until::timestamptz
FROM branches b, principals p
WHERE a.branch_id = (SELECT c.branch_id FROM auto_merges c
        JOIN organizations o ON o.id = c.org_id JOIN repositories r ON r.id = c.repo_id
        JOIN branches s ON s.id = c.branch_id
        WHERE c.queued_head IS NOT NULL AND (c.claimed_until IS NULL OR c.claimed_until < now()) AND o.deleting_at IS NULL AND r.deleting_at IS NULL
          AND s.head = c.queued_head AND s.status = 'ready' AND s.archived_at IS NULL
          AND NOT EXISTS (SELECT 1 FROM auto_merges e WHERE e.repo_id = c.repo_id AND e.queued_head IS NOT NULL
                AND (e.queued_at, e.branch_id) < (c.queued_at, c.branch_id))
          AND NOT EXISTS (SELECT 1 FROM merge_queue_candidates x WHERE x.repo_id = c.repo_id AND x.ended_at IS NULL)
        ORDER BY c.claimed_until NULLS FIRST, c.queued_at, c.branch_id LIMIT 1 FOR UPDATE OF c SKIP LOCKED)
    AND b.id = a.branch_id AND p.id = a.principal_id
RETURNING a.branch_id, a.org_id, a.repo_id, b.name AS branch_name, a.principal_id, p.kind AS principal_kind, p.display_name AS principal_name,
    p.username AS principal_username, p.suspended AS principal_suspended,
    coalesce((SELECT e.email FROM principal_emails e WHERE e.principal_id = a.principal_id AND e.verified ORDER BY e.created_at, e.email LIMIT 1), '')::text AS principal_email,
    a.queued_head::text AS queued_head, a.version,
    coalesce((SELECT m.merge_queue_timeout_seconds FROM merge_requirements m WHERE m.repo_id = a.repo_id AND m.branch = 'main'),
        @default_timeout_seconds::integer)::integer AS timeout_seconds,
    (SELECT coalesce(max(x.number), 0) + 1 FROM merge_queue_candidates x WHERE x.repo_id = a.repo_id)::bigint AS number;

-- ReleaseQueueFront frees the claim on a branch at the front of the queue while its auto-merge is at version.
-- name: ReleaseQueueFront :exec
UPDATE auto_merges SET claimed_until = NULL WHERE branch_id = @branch_id AND version = @version;

-- InsertQueueCandidate records the candidate a push of the merge queue's builds, under test from now, for at most
-- timeout_seconds, and due at once, so that a Git server looks at it.
-- name: InsertQueueCandidate :exec
INSERT INTO merge_queue_candidates (id, org_id, repo_id, number, branch_id, branch, principal_id, auto_merge_version, head, base, sha,
    timeout_at, due_at)
VALUES (@id, @org_id, @repo_id, @number, @branch_id, @branch, @principal_id, @auto_merge_version, @head, @base, @sha,
    now() + make_interval(secs => @timeout_seconds::integer), now());

-- EndQueueCandidate ends the repository's open candidate of number, at sha, with outcome and why, and answers the
-- queued branch, its head and the auto-merge's version the candidate holds: none when no such candidate is open.
-- name: EndQueueCandidate :one
UPDATE merge_queue_candidates SET ended_at = now(), outcome = @outcome::text, message = @message::text, claimed_until = NULL
WHERE repo_id = @repo_id AND number = @number AND sha = @sha AND ended_at IS NULL
RETURNING branch_id, branch, auto_merge_version, head;

-- LandQueueCommit records that push_id brought the repository's commit sha to the branch branch_id: the push that lands
-- a candidate brings its commit to main, which a hidden branch held until then.
-- name: LandQueueCommit :exec
UPDATE commits SET first_push_id = @push_id, first_branch_id = sqlc.narg(branch_id) WHERE repo_id = @repo_id AND sha = @sha;

-- OpenQueueCandidate reads the repository's open candidate, if it has one.
-- name: OpenQueueCandidate :one
SELECT id, number, branch_id, branch, principal_id, head, base, sha, created_at, timeout_at
FROM merge_queue_candidates WHERE repo_id = @repo_id AND ended_at IS NULL;

-- QueueCandidates reads the repository's candidates numbered numbers, open or ended: the branch each tested, its head,
-- and main's tip the candidate merged it into.
-- name: QueueCandidates :many
SELECT number, branch, head, base FROM merge_queue_candidates WHERE repo_id = @repo_id AND number = ANY (@numbers::bigint[]);

-- NotifyAutoMergesOf wakes the Git servers that listen, once the transaction commits, when any of branches ids has its
-- auto-merge on: a branch that stood Ready again may be the next to merge, or the first of a merge queue.
-- name: NotifyAutoMergesOf :exec
SELECT pg_notify('cobranch_auto_merges', '') FROM auto_merges WHERE branch_id = ANY (@ids::uuid[]) LIMIT 1;
