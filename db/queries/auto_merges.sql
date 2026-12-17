-- AutoMergeBranch finds the repository's live branch of a name as turning its auto-merge on or off weighs it, locked
-- until the transaction ends: its head and status, and its auto-merge, if on.
-- name: AutoMergeBranch :one
SELECT b.id, b.org_id, b.head, b.status, a.principal_id, a.version
FROM branches b
LEFT JOIN auto_merges a ON a.branch_id = b.id
WHERE b.repo_id = @repo_id AND b.name = @name AND b.archived_at IS NULL
FOR UPDATE OF b;

-- AutoMergeNamed finds the repository's live branch of a name with its auto-merge, if on, and who holds it.
-- name: AutoMergeNamed :one
SELECT b.id, a.principal_id, p.display_name AS holder_name, p.username AS holder_username, a.method, a.version, a.created_at
FROM branches b
LEFT JOIN auto_merges a ON a.branch_id = b.id
LEFT JOIN principals p ON p.id = a.principal_id
WHERE b.repo_id = @repo_id AND b.name = @name AND b.archived_at IS NULL;

-- AutoMergesOf reads the auto-merges of the branches ids names, on or ended, with who holds them and who stopped them,
-- by name: a branch with neither is absent.
-- name: AutoMergesOf :many
SELECT b.id AS branch_id, a.principal_id, h.display_name AS holder_name, h.username AS holder_username, a.method, a.version, a.created_at, b.auto_merge_ended,
    e.display_name AS ended_by_name, e.username AS ended_by_username
FROM branches b
LEFT JOIN auto_merges a ON a.branch_id = b.id
LEFT JOIN principals h ON h.id = a.principal_id
LEFT JOIN principals e ON e.id = (b.auto_merge_ended ->> 'by')::uuid
WHERE b.id = ANY (@ids::uuid[]) AND (a.branch_id IS NOT NULL OR b.auto_merge_ended IS NOT NULL);

-- InsertAutoMerge turns a branch's auto-merge on for its holder, queued at the branch's head when it is Ready there
-- already.
-- name: InsertAutoMerge :one
INSERT INTO auto_merges (branch_id, org_id, repo_id, principal_id, method, queued_head)
VALUES (@branch_id, @org_id, @repo_id, @principal_id, sqlc.narg(method), sqlc.narg(queued_head))
RETURNING version, created_at;

-- ChangeAutoMerge makes a branch's auto-merge its holder's, by method, while it is at version: since now when the
-- holder is another, and queued at the branch's head when it is Ready there and isn't queued yet. It frees any claim,
-- whose merge, of the version before, the push that records it refuses. None when it is at another version.
-- name: ChangeAutoMerge :one
UPDATE auto_merges SET principal_id = @principal_id, method = sqlc.narg(method), version = nextval('auto_merge_versions'),
    created_at = CASE WHEN principal_id = @principal_id THEN created_at ELSE now() END,
    queued_head = coalesce(queued_head, sqlc.narg(queued_head)), claimed_until = NULL
WHERE branch_id = @branch_id AND version = @version
RETURNING version, created_at;

-- DeleteAutoMerge turns a branch's auto-merge off while it is at version, or for @any_version whatever it is at, and
-- answers who held it and by which method: none when it is at another, or off.
-- name: DeleteAutoMerge :one
DELETE FROM auto_merges WHERE branch_id = @branch_id AND (@any_version::boolean OR version = @version)
RETURNING principal_id, method;

-- LockWaitingAutoMerge locks the auto-merge of the repository's live branch of a name while it is on at version, queued
-- at head, until the transaction ends, and answers whether its holder is suspended: the push that makes its merge
-- records only then, for a holder who isn't, and a deletion of its organization, which ends its auto-merges, waits for
-- it. None otherwise. None either while the branch is no longer at head or doesn't stand Ready: a push to the branch
-- moves its head before its status is counted again, which then drops the queued merge.
-- name: LockWaitingAutoMerge :one
SELECT p.suspended FROM auto_merges a JOIN branches b ON b.id = a.branch_id JOIN principals p ON p.id = a.principal_id
WHERE b.repo_id = @repo_id AND b.name = @name AND b.archived_at IS NULL AND a.version = @version AND a.queued_head = @head::text
  AND b.head = @head::text AND b.status = 'ready'
FOR UPDATE OF a;

-- DeleteOrganizationAutoMerges ends the auto-merges of an organization being deleted, whose work ends at once: no
-- merge it queued, or that a Git server builds, lands after.
-- name: DeleteOrganizationAutoMerges :exec
DELETE FROM auto_merges WHERE org_id = @org_id;

-- SetAutoMergeEnded says why and when a branch's auto-merge last went off, NULL once it is turned on again.
-- name: SetAutoMergeEnded :exec
UPDATE branches SET auto_merge_ended = sqlc.narg(ended) WHERE id = @branch_id;

-- QueueAutoMerges queues the merges of those of branches ids whose auto-merge is on, each at its head of heads, the
-- head the transaction found Ready, unless it is queued there already, and frees any claim of an earlier head. It
-- lists the branches it queued.
-- name: QueueAutoMerges :many
UPDATE auto_merges a SET queued_head = q.head, claimed_until = NULL
FROM (SELECT unnest(@ids::uuid[]) AS id, unnest(@heads::text[]) AS head) q
WHERE a.branch_id = q.id AND a.queued_head IS DISTINCT FROM q.head
RETURNING a.branch_id;

-- UnqueueAutoMerges drops the queued merges of those of branches ids that have one: the branch no longer stands
-- Ready at that head, and its auto-merge waits for the next change.
-- name: UnqueueAutoMerges :exec
UPDATE auto_merges SET queued_head = NULL, claimed_until = NULL WHERE branch_id = ANY (@ids::uuid[]) AND queued_head IS NOT NULL;

-- RequeueAutoMerges queues the merges of the live branches that stand Ready with auto-merge on and nothing queued, at
-- their heads: those whose queued merge was dropped while the branch or main moved, and that no change queued since.
-- It counts them.
-- name: RequeueAutoMerges :execrows
UPDATE auto_merges a SET queued_head = b.head, claimed_until = NULL
FROM branches b
WHERE b.id = a.branch_id AND a.queued_head IS NULL AND b.status = 'ready' AND b.archived_at IS NULL;

-- NotifyAutoMerges wakes the Git servers that listen, once the transaction that queued a merge commits.
-- name: NotifyAutoMerges :exec
SELECT pg_notify('cobranch_auto_merges', '');

-- ListenAutoMerges has the connection hear NotifyAutoMerges' notifications.
-- name: ListenAutoMerges :exec
LISTEN cobranch_auto_merges;

-- ClaimAutoMerge claims, until claimed_until, the queued merge that waited longest and that nobody holds, or whose
-- claim lapsed, skipping any another transaction claims, any of an organization or a repository being deleted, whose
-- work ends at once, and any of a repository whose main requires the merge queue, which merges them itself: with the branch it merges, and who holds the auto-merge, their kind, whether they are suspended
-- and the first email they hold verified, which its commit writes.
-- name: ClaimAutoMerge :one
UPDATE auto_merges a SET claimed_until = @claimed_until::timestamptz
FROM branches b, principals p
WHERE a.branch_id = (SELECT c.branch_id FROM auto_merges c
        JOIN organizations o ON o.id = c.org_id JOIN repositories r ON r.id = c.repo_id
        WHERE c.queued_head IS NOT NULL AND (c.claimed_until IS NULL OR c.claimed_until < now()) AND o.deleting_at IS NULL AND r.deleting_at IS NULL
          AND NOT EXISTS (SELECT 1 FROM merge_requirements q WHERE q.repo_id = c.repo_id AND q.branch = 'main' AND q.merge_queue_timeout_seconds IS NOT NULL)
        ORDER BY c.claimed_until NULLS FIRST, c.branch_id LIMIT 1 FOR UPDATE OF c SKIP LOCKED)
    AND b.id = a.branch_id AND p.id = a.principal_id
RETURNING a.branch_id, a.org_id, a.repo_id, b.name AS branch_name, a.principal_id, p.kind AS principal_kind, p.display_name AS principal_name, p.username AS principal_username,
    p.suspended AS principal_suspended,
    coalesce((SELECT e.email FROM principal_emails e WHERE e.principal_id = a.principal_id AND e.verified ORDER BY e.created_at, e.email LIMIT 1), '')::text AS principal_email,
    a.method, a.queued_head::text AS queued_head, a.version;

-- DropAutoMerge drops a claimed merge, queued at queued_head while its auto-merge is at version: the branch or main
-- moved, or the branch stands Ready there no more, and its auto-merge waits for the next change to queue it again.
-- name: DropAutoMerge :exec
UPDATE auto_merges SET queued_head = NULL, claimed_until = NULL
WHERE branch_id = @branch_id AND version = @version AND queued_head = @queued_head::text;
