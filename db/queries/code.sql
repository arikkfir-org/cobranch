-- LiveBranches lists a repository's live branches, by name, but the hidden ones under cobranch/: what people browse
-- of its code, as pushes recorded it,
-- each with its status as a request to merge into its base, the last merge recorded of it, what a merge into it needs,
-- when /cobranch.yaml names it, and the jobs its head's file lets members start by hand. The latest review task of each
-- agent reviewing its head is ReviewTasksAt's, which a visitor doesn't read.
-- name: LiveBranches :many
SELECT b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.updated_at, b.base, b.ahead, b.behind, b.merges, b.status, b.checks,
    r.annotations AS required_annotations, r.linear_history, r.approvals AS required_approvals, r.reviewers AS required_reviewers, r.merge_queue_timeout_seconds AS required_merge_queue_timeout_seconds, r.resolved_threads AS required_resolved_threads, r.linked_issue AS required_linked_issue, b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at,
    coalesce(f.error, '')::text AS settings_error,
    (SELECT coalesce(array_agg(j ->> 'name' ORDER BY j ->> 'name'), '{}') FROM jsonb_array_elements(coalesce(f.settings -> 'jobs', '[]'::jsonb)) j
     WHERE (j -> 'on' -> 'manual') IS NOT NULL)::text[] AS manual_jobs
FROM branches b LEFT JOIN merge_requirements r ON r.repo_id = b.repo_id AND r.branch = b.name
LEFT JOIN principals m ON m.id = b.merged_by
LEFT JOIN settings_files f ON f.repo_id = b.repo_id AND f.blob = b.settings_blob
WHERE b.repo_id = $1 AND b.archived_at IS NULL AND NOT starts_with(b.name, 'cobranch/')
ORDER BY b.name;

-- name: LiveBranch :one
SELECT b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.updated_at, b.base, b.ahead, b.behind, b.merges, b.status, b.checks,
    r.annotations AS required_annotations, r.linear_history, r.approvals AS required_approvals, r.reviewers AS required_reviewers, r.merge_queue_timeout_seconds AS required_merge_queue_timeout_seconds, r.resolved_threads AS required_resolved_threads, r.linked_issue AS required_linked_issue, b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at,
    coalesce(f.error, '')::text AS settings_error,
    (SELECT coalesce(array_agg(j ->> 'name' ORDER BY j ->> 'name'), '{}') FROM jsonb_array_elements(coalesce(f.settings -> 'jobs', '[]'::jsonb)) j
     WHERE (j -> 'on' -> 'manual') IS NOT NULL)::text[] AS manual_jobs
FROM branches b LEFT JOIN merge_requirements r ON r.repo_id = b.repo_id AND r.branch = b.name
LEFT JOIN principals m ON m.id = b.merged_by
LEFT JOIN settings_files f ON f.repo_id = b.repo_id AND f.blob = b.settings_blob
WHERE b.repo_id = $1 AND b.name = $2 AND b.archived_at IS NULL AND NOT starts_with(b.name, 'cobranch/');

-- OpenBranchesIn lists, latest moved first, at most lim of the live branches of the repositories of ids that stand
-- Blocked, Ready or Processing as requests to merge into main, each as LiveBranches reads it, with its repository's
-- slug: what may need someone across an organization.
-- name: OpenBranchesIn :many
SELECT b.repo_id, rp.slug AS repo_slug, b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.updated_at, b.base, b.ahead, b.behind, b.merges, b.status, b.checks,
    r.annotations AS required_annotations, r.linear_history, r.approvals AS required_approvals, r.reviewers AS required_reviewers, r.merge_queue_timeout_seconds AS required_merge_queue_timeout_seconds, r.resolved_threads AS required_resolved_threads, r.linked_issue AS required_linked_issue, b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at,
    coalesce(f.error, '')::text AS settings_error,
    (SELECT coalesce(array_agg(j ->> 'name' ORDER BY j ->> 'name'), '{}') FROM jsonb_array_elements(coalesce(f.settings -> 'jobs', '[]'::jsonb)) j
     WHERE (j -> 'on' -> 'manual') IS NOT NULL)::text[] AS manual_jobs
FROM branches b JOIN repositories rp ON rp.id = b.repo_id
LEFT JOIN merge_requirements r ON r.repo_id = b.repo_id AND r.branch = b.name
LEFT JOIN principals m ON m.id = b.merged_by
LEFT JOIN settings_files f ON f.repo_id = b.repo_id AND f.blob = b.settings_blob
WHERE b.repo_id = ANY (@repo_ids::uuid[]) AND b.archived_at IS NULL AND b.name <> 'main' AND NOT starts_with(b.name, 'cobranch/')
  AND (b.status IS NULL OR b.status IN ('blocked', 'ready', 'processing'))
ORDER BY b.updated_at DESC, b.id
LIMIT @lim;

-- ArchivedBranchNamed reads the repository's branch of a name archived last, with the display names of the principals
-- who merged and archived it; none while a branch of that name is live.
-- name: ArchivedBranchNamed :one
SELECT b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.archived_at, b.archived_by, d.display_name AS archived_by_name, d.username AS archived_by_username,
    b.archive_cause, b.archived_base, b.ahead,
    b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at
FROM branches b
LEFT JOIN principals d ON d.id = b.archived_by
LEFT JOIN principals m ON m.id = b.merged_by
WHERE b.repo_id = @repo_id AND b.name = @name AND b.archived_at IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM branches l WHERE l.repo_id = @repo_id AND l.name = @name AND l.archived_at IS NULL)
ORDER BY b.archived_at DESC
LIMIT 1;

-- ArchivedBranch reads one of the repository's archived branches by its ID, as ArchivedBranchNamed reads one.
-- name: ArchivedBranch :one
SELECT b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.archived_at, b.archived_by, d.display_name AS archived_by_name, d.username AS archived_by_username,
    b.archive_cause, b.archived_base, b.ahead,
    b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at
FROM branches b
LEFT JOIN principals d ON d.id = b.archived_by
LEFT JOIN principals m ON m.id = b.merged_by
WHERE b.repo_id = @repo_id AND b.id = @id AND b.archived_at IS NOT NULL;

-- NumberedBranch finds the repository's branch of a number, live or archived: its ID, its name and whether it is
-- archived, which say how the rest of it is read.
-- name: NumberedBranch :one
SELECT b.id, b.name, (b.archived_at IS NOT NULL)::boolean AS archived
FROM branches b
WHERE b.repo_id = @repo_id AND b.number = @number::integer;

-- BranchesNumbered finds the branches, live or archived, that a text of an organization's repository cites by their
-- numbers: each number that a branch of the repository has, with the branch's name.
-- name: BranchesNumbered :many
SELECT b.number::integer AS number, b.name
FROM branches b
JOIN repositories r ON r.id = b.repo_id
WHERE r.org_id = @org_id AND r.slug = @repo_slug AND r.deleting_at IS NULL AND b.number = ANY (@numbers::integer[]);

-- ArchivedBranches lists at most @lim of the repository's archived branches, latest archived first, before the one
-- archived at @before_at with ID @before_id when @before_at is set, each as ArchivedBranchNamed reads one. It keeps
-- those whose name holds @name_part, ignoring case; that @person_id archived, merged or wrote the head commit of; that
-- work on the organization's issue numbered @issue_number; that merged at their head, or didn't, for @merged; and that
-- were archived from @since on and before @until. A filter left out keeps every branch.
-- name: ArchivedBranches :many
SELECT b.id, coalesce(b.number, 0)::integer AS number, b.name, b.head, b.created_at, b.archived_at, b.archived_by, d.display_name AS archived_by_name, d.username AS archived_by_username,
    b.archive_cause, b.archived_base, b.ahead,
    b.merged_head, b.merged_base, b.merged_by, m.display_name AS merged_by_name, m.username AS merged_by_username, b.merged_at
FROM branches b
LEFT JOIN principals d ON d.id = b.archived_by
LEFT JOIN principals m ON m.id = b.merged_by
WHERE b.repo_id = @repo_id AND b.archived_at IS NOT NULL
    AND (@name_part::text = '' OR strpos(lower(b.name), lower(@name_part::text)) > 0)
    AND (sqlc.narg(person_id)::uuid IS NULL OR b.archived_by = sqlc.narg(person_id)::uuid OR b.merged_by = sqlc.narg(person_id)::uuid
        OR EXISTS (SELECT 1 FROM commits c WHERE c.repo_id = b.repo_id AND c.sha = b.head AND c.author_id = sqlc.narg(person_id)::uuid))
    AND (sqlc.narg(issue_number)::bigint IS NULL OR EXISTS (SELECT 1 FROM branch_issues l JOIN issues i ON i.id = l.issue_id
        WHERE l.branch_id = b.id AND NOT l.unlinked AND i.number = sqlc.narg(issue_number)::bigint))
    AND (sqlc.narg(merged)::boolean IS NULL OR (b.merged_head IS NOT DISTINCT FROM b.head) = sqlc.narg(merged)::boolean)
    AND (sqlc.narg(since)::timestamptz IS NULL OR b.archived_at >= sqlc.narg(since)::timestamptz)
    AND (sqlc.narg(until)::timestamptz IS NULL OR b.archived_at < sqlc.narg(until)::timestamptz)
    AND (sqlc.narg(before_at)::timestamptz IS NULL OR (b.archived_at, b.id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY b.archived_at DESC, b.id DESC
LIMIT @lim;

-- ArchivedBranchCount counts the repository's archived branches.
-- name: ArchivedBranchCount :one
SELECT count(*) FROM branches b WHERE b.repo_id = @repo_id AND b.archived_at IS NOT NULL;

-- ArchivedBranchForUpdate locks one of the repository's archived branches by its ID until the transaction ends, so
-- that nothing restores it, or opens a thread or a task on it, meanwhile, and answers its organization, its name, its
-- head and whether it merged at its head.
-- name: ArchivedBranchForUpdate :one
SELECT b.org_id, b.name, b.head, (b.merged_head IS NOT DISTINCT FROM b.head)::boolean AS merged
FROM branches b
WHERE b.repo_id = @repo_id AND b.id = @id AND b.archived_at IS NOT NULL
FOR UPDATE;

-- DeleteArchivedBranch deletes an archived branch's row for good, and with it what hangs from it: its chat's threads
-- and messages, its issue link and the Viewed marks on it. Its tasks stay, naming no branch, and so do the commits it
-- brought, naming none.
-- name: DeleteArchivedBranch :execrows
DELETE FROM branches WHERE id = @id AND archived_at IS NOT NULL;

-- CommitsAt finds those of a repository's commits that shas name, with the display names of the principals behind
-- their authors and committers, and the name of the branch that brought each and when it was archived.
-- name: CommitsAt :many
SELECT sqlc.embed(c), a.display_name AS author_display_name, a.username AS author_username, m.display_name AS committer_display_name,
    m.username AS committer_username,
    fb.name AS first_branch_name, fb.archived_at AS first_branch_archived_at
FROM commits c
LEFT JOIN principals a ON a.id = c.author_id
LEFT JOIN principals m ON m.id = c.committer_id
LEFT JOIN branches fb ON fb.id = c.first_branch_id
WHERE c.repo_id = @repo_id AND c.sha = ANY (@shas::text[]);

-- FirstParents walks a repository's history from a commit along each commit's first parent, as git log
-- --first-parent does, for at most max commits whose message holds message_query, ignoring case (every commit's does when it
-- is empty), nearest first, with the display names of the principals behind their authors and committers, and the name
-- of the branch that brought each and when it was archived. The walk stops once it found max of them.
-- name: FirstParents :many
WITH RECURSIVE line (sha, next, depth, matched, found) AS (
    SELECT s.sha, s.parents[1], 1, m.matched, m.matched::int
    FROM commits s CROSS JOIN LATERAL (SELECT strpos(lower(s.message), lower(@message_query::text)) > 0 AS matched) m
    WHERE s.repo_id = @repo_id AND s.sha = @sha
    UNION ALL
    SELECT p.sha, p.parents[1], line.depth + 1, m.matched, line.found + m.matched::int
    FROM line JOIN commits p ON p.repo_id = @repo_id AND p.sha = line.next
    CROSS JOIN LATERAL (SELECT strpos(lower(p.message), lower(@message_query::text)) > 0 AS matched) m
    WHERE line.found < @max::int
)
SELECT sqlc.embed(c), a.display_name AS author_display_name, a.username AS author_username, m.display_name AS committer_display_name,
    m.username AS committer_username,
    fb.name AS first_branch_name, fb.archived_at AS first_branch_archived_at
FROM line
JOIN commits c ON c.repo_id = @repo_id AND c.sha = line.sha
LEFT JOIN principals a ON a.id = c.author_id
LEFT JOIN principals m ON m.id = c.committer_id
LEFT JOIN branches fb ON fb.id = c.first_branch_id
WHERE line.matched
ORDER BY line.depth;

-- CountFirstParents counts the commits of a repository's history from a commit along each commit's first parent whose
-- message holds message_query, ignoring case (every commit's does when it is empty), as git rev-list --first-parent --count
-- -i -F --grep does.
-- name: CountFirstParents :one
WITH RECURSIVE line (sha, next, message) AS (
    SELECT s.sha, s.parents[1], s.message FROM commits s WHERE s.repo_id = @repo_id AND s.sha = @sha
    UNION ALL
    SELECT p.sha, p.parents[1], p.message
    FROM line JOIN commits p ON p.repo_id = @repo_id AND p.sha = line.next
)
SELECT count(*)::int FROM line WHERE strpos(lower(line.message), lower(@message_query::text)) > 0;

-- PushOf finds one of a repository's pushes, with its pusher's display name and the branches it moved, without
-- refs/heads/, in the order it moved them; a branch it deleted isn't one.
-- name: PushOf :one
SELECT p.id, p.pusher_id, u.display_name AS pusher_display_name, u.username AS pusher_username, p.transport, p.committed_at,
    ARRAY(
        SELECT substr(r.u ->> 'name', length('refs/heads/') + 1)
        FROM jsonb_array_elements(p.ref_updates) WITH ORDINALITY AS r (u, n)
        WHERE starts_with(r.u ->> 'name', 'refs/heads/') AND r.u ->> 'new' <> '0000000000000000000000000000000000000000'
        ORDER BY r.n
    )::text[] AS branches
FROM pushes p LEFT JOIN principals u ON u.id = p.pusher_id
WHERE p.repo_id = $1 AND p.id = $2;

-- Tags lists a repository's tags, by name, each with the object its ref names: a commit, or an annotated tag.
-- name: Tags :many
SELECT substr(name, length('refs/tags/') + 1)::text AS name, sha FROM refs
WHERE repo_id = $1 AND starts_with(name, 'refs/tags/')
ORDER BY name COLLATE "C";

-- Slugs finds a repository's slug and its organization's, which its rendered Markdown's links name.
-- name: Slugs :one
SELECT o.slug AS org_slug, r.slug AS repo_slug, o.id AS org_id FROM repositories r JOIN organizations o ON o.id = r.org_id WHERE r.id = $1;
