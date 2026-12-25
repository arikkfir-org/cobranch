-- IssueByID finds an issue by its ID, as IssueByNumber answers it.
-- name: IssueByID :one
SELECT sqlc.embed(i), o.slug AS org_slug, o.issue_key, a.display_name AS assignee_name, a.username AS assignee_username, a.kind AS assignee_kind,
       c.display_name AS creator_name, c.username AS creator_username, r.slug AS repo_slug, r.name AS repo_name,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) ORDER BY lower(l.name), l.id), '[]')
        FROM issue_labels il JOIN labels l ON l.id = il.label_id WHERE il.issue_id = i.id)::jsonb AS labels,
       (SELECT jsonb_build_object('repo', b.repo_id, 'slug', br.slug, 'name', b.name) FROM branch_issues bl
        JOIN branches b ON b.id = bl.branch_id JOIN repositories br ON br.id = b.repo_id
        WHERE bl.issue_id = i.id AND NOT bl.unlinked AND b.archived_at IS NULL ORDER BY bl.linked_at DESC, b.name LIMIT 1)::jsonb AS branch,
       ARRAY(SELECT coalesce(b.repo_id, '00000000-0000-0000-0000-000000000000') FROM issue_relations ir JOIN issues b ON b.id = ir.from_issue_id
             WHERE ir.to_issue_id = i.id AND ir.kind = 'blocks' AND b.closed_at IS NULL ORDER BY b.id)::uuid[] AS blocker_repo_ids
FROM issues i
    JOIN organizations o ON o.id = i.org_id
    LEFT JOIN principals a ON a.id = i.assignee_id
    LEFT JOIN principals c ON c.id = i.created_by
    LEFT JOIN repositories r ON r.id = i.repo_id
WHERE i.id = $1;

-- IssueBranches lists the branches linked to an issue, the live ones first, by repository and name, with their
-- repositories, their status as requests to merge and their links.
-- name: IssueBranches :many
SELECT b.repo_id, r.slug AS repo_slug, r.name AS repo_name, b.name, b.head, b.status, b.archived_at, l.verb, l.link_origin, l.verb_origin,
       l.linked_at
FROM branch_issues l
    JOIN branches b ON b.id = l.branch_id
    JOIN repositories r ON r.id = b.repo_id
WHERE l.issue_id = $1 AND NOT l.unlinked
ORDER BY b.archived_at IS NOT NULL, r.slug, b.name, b.created_at DESC;

-- LinkedLiveBranch finds a live branch of an organization's repository by name, with its repository.
-- name: LinkedLiveBranch :one
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name
FROM branches b
    JOIN repositories r ON r.id = b.repo_id
WHERE b.org_id = $1 AND b.repo_id = $2 AND b.name = $3 AND b.archived_at IS NULL;

-- LinkedArchivedBranch finds an archived branch of an organization's repository by its ID, with its repository, as
-- LinkedLiveBranch finds a live one.
-- name: LinkedArchivedBranch :one
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name
FROM branches b
    JOIN repositories r ON r.id = b.repo_id
WHERE b.org_id = $1 AND b.repo_id = $2 AND b.id = $3 AND b.archived_at IS NOT NULL;

-- BranchLinks lists a branch's links to issues, with the issues a person unlinked it from, oldest first.
-- name: BranchLinks :many
SELECT issue_id, verb, link_origin, verb_origin, unlinked, issue_key FROM branch_issues WHERE branch_id = $1 ORDER BY linked_at, issue_id;

-- LockBranchText locks a live branch, so its links change one change at a time, and reads its text: its name, its
-- description and its organization's issue key. No row once it was deleted. A link's insert waits for the lock, since
-- its key refers to the branch.
-- name: LockBranchText :one
SELECT b.id, b.org_id, b.name, b.description, r.id AS repo_id, r.slug AS repo_slug, o.issue_key
FROM branches b
    JOIN repositories r ON r.id = b.repo_id
    JOIN organizations o ON o.id = b.org_id
WHERE b.id = $1 AND b.archived_at IS NULL
FOR UPDATE OF b;

-- IssueIDs finds the IDs of an organization's issues by their numbers.
-- name: IssueIDs :many
SELECT id, number FROM issues WHERE org_id = @org_id AND number = ANY (@numbers::int[]);

-- PutBranchLink links a branch to an issue, or records with unlinked that a person unlinked it, in place of the row it
-- had for the issue. A link made again after an unlink is new.
-- name: PutBranchLink :exec
INSERT INTO branch_issues (branch_id, org_id, issue_id, verb, link_origin, verb_origin, unlinked, issue_key)
VALUES (@branch_id, @org_id, @issue_id, @verb, @link_origin, @verb_origin, @unlinked, @issue_key)
ON CONFLICT (branch_id, issue_id) DO UPDATE SET verb = excluded.verb, link_origin = excluded.link_origin, verb_origin = excluded.verb_origin,
    unlinked = excluded.unlinked, issue_key = excluded.issue_key,
    linked_at = CASE WHEN branch_issues.unlinked AND NOT excluded.unlinked THEN now() ELSE branch_issues.linked_at END;

-- DeleteBranchLink deletes a branch's link to an issue.
-- name: DeleteBranchLink :exec
DELETE FROM branch_issues WHERE branch_id = $1 AND issue_id = $2;

-- PushedBranches lists the live branches of a push's repository that the push created, moved or merged, leaving out
-- the branches only Cobranch writes. They come by ID, the order in which every link change locks branches, so two
-- transactions never deadlock on the branches. They still can on the issues they start (ENG-665).
-- name: PushedBranches :many
WITH pushed AS (
    SELECT substr(u ->> 'name', length('refs/heads/') + 1) AS name
    FROM pushes p, jsonb_array_elements(p.ref_updates) u
    WHERE p.id = @push_id AND starts_with(u ->> 'name', 'refs/heads/')
    UNION
    SELECT m ->> 'branch' FROM pushes p, jsonb_array_elements(p.merged_heads) m WHERE p.id = @push_id
)
SELECT b.id
FROM branches b
    JOIN pushed ON pushed.name = b.name
WHERE b.repo_id = @repo_id AND b.archived_at IS NULL AND NOT starts_with(b.name, 'cobranch/')
ORDER BY b.id;

-- BranchesHolding lists an organization's live branches whose name or description holds the text, in any case, by ID,
-- as PushedBranches lists them.
-- name: BranchesHolding :many
SELECT b.id
FROM branches b
WHERE b.org_id = @org_id AND b.archived_at IS NULL
  AND (strpos(lower(b.name), lower(@text::text)) > 0 OR strpos(lower(b.description), lower(@text::text)) > 0)
ORDER BY b.id;

-- MergedIssues lists the issues that the branches of a repository a push merged fix, with those branches' names: the
-- merges the push worker recorded. It finds a branch by the ID the push kept, deleted since or not, and one the push
-- kept no ID of by its name, while it is live. A branch that is only part of an issue finishes none.
-- name: MergedIssues :many
SELECT l.issue_id::uuid AS issue_id, i.org_id, b.name
FROM branches b
    JOIN branch_issues l ON l.branch_id = b.id
    JOIN issues i ON i.id = l.issue_id
WHERE b.repo_id = @repo_id AND (b.id = ANY (@ids::uuid[]) OR (b.name = ANY (@names::text[]) AND b.archived_at IS NULL))
  AND l.verb = 'fixes' AND NOT l.unlinked
ORDER BY b.name;
-- MoveIssue moves an issue to a status from one of the statuses it may leave, as its branches do, and stamps when it
-- closed: no row when it is in none of them now.
-- name: MoveIssue :one
WITH old AS (SELECT o.id, o.status FROM issues o WHERE o.id = @id AND o.status = ANY (@from_statuses::text[]) FOR UPDATE)
UPDATE issues i SET status = @status::text, updated_at = now(),
    closed_at = CASE WHEN @status::text IN ('delivered', 'canceled') THEN now() END
FROM old WHERE i.id = old.id
RETURNING old.status AS old_status;
