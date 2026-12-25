-- IssueByID finds an issue by its ID, as IssueByNumber answers it.
-- name: IssueByID :one
SELECT sqlc.embed(i), o.slug AS org_slug, o.issue_key, a.display_name AS assignee_name, a.username AS assignee_username, a.kind AS assignee_kind,
       c.display_name AS creator_name, c.username AS creator_username, r.slug AS repo_slug, r.name AS repo_name,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) ORDER BY lower(l.name), l.id), '[]')
        FROM issue_labels il JOIN labels l ON l.id = il.label_id WHERE il.issue_id = i.id)::jsonb AS labels,
       (SELECT jsonb_build_object('repo', b.repo_id, 'slug', br.slug, 'name', b.name) FROM branch_issues bl
        JOIN branches b ON b.id = bl.branch_id JOIN repositories br ON br.id = b.repo_id
        WHERE bl.issue_id = i.id AND b.archived_at IS NULL ORDER BY bl.linked_at DESC, b.name LIMIT 1)::jsonb AS branch,
       ARRAY(SELECT coalesce(b.repo_id, '00000000-0000-0000-0000-000000000000') FROM issue_relations ir JOIN issues b ON b.id = ir.from_issue_id
             WHERE ir.to_issue_id = i.id AND ir.kind = 'blocks' AND b.closed_at IS NULL ORDER BY b.id)::uuid[] AS blocker_repo_ids
FROM issues i
    JOIN organizations o ON o.id = i.org_id
    LEFT JOIN principals a ON a.id = i.assignee_id
    LEFT JOIN principals c ON c.id = i.created_by
    LEFT JOIN repositories r ON r.id = i.repo_id
WHERE i.id = $1;

-- IssueBranches lists the branches linked to an issue, the live ones first, by repository and name, with their
-- repositories, their status as requests to merge and how they were linked.
-- name: IssueBranches :many
SELECT b.repo_id, r.slug AS repo_slug, r.name AS repo_name, b.name, b.head, b.status, b.archived_at, l.link_method, l.linked_at
FROM branch_issues l
    JOIN branches b ON b.id = l.branch_id
    JOIN repositories r ON r.id = b.repo_id
WHERE l.issue_id = $1
ORDER BY b.archived_at IS NOT NULL, r.slug, b.name, b.created_at DESC;

-- LinkedLiveBranch finds a live branch of an organization's repository by name, with its repository and its link, if
-- any.
-- name: LinkedLiveBranch :one
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name, l.issue_id, l.link_method
FROM branches b
    JOIN repositories r ON r.id = b.repo_id
    LEFT JOIN branch_issues l ON l.branch_id = b.id
WHERE b.org_id = $1 AND b.repo_id = $2 AND b.name = $3 AND b.archived_at IS NULL;

-- LinkedArchivedBranch finds an archived branch of an organization's repository by its ID, with its repository and its
-- link, if any, as LinkedLiveBranch finds a live one.
-- name: LinkedArchivedBranch :one
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name, l.issue_id, l.link_method
FROM branches b
    JOIN repositories r ON r.id = b.repo_id
    LEFT JOIN branch_issues l ON l.branch_id = b.id
WHERE b.org_id = $1 AND b.repo_id = $2 AND b.id = $3 AND b.archived_at IS NOT NULL;

-- LockBranchLink locks a live branch, so its link changes one change at a time, and reads the issue it works on, if
-- any: no row once it was deleted. A link's insert waits for the lock, since its key refers to the branch.
-- name: LockBranchLink :one
SELECT l.issue_id FROM branches b LEFT JOIN branch_issues l ON l.branch_id = b.id
WHERE b.id = $1 AND b.archived_at IS NULL
FOR UPDATE OF b;

-- SetBranchIssue links a branch to an issue, or unlinks it for none, in place of any link it had.
-- name: SetBranchIssue :exec
INSERT INTO branch_issues (branch_id, org_id, issue_id, link_method) VALUES (@branch_id, @org_id, sqlc.narg(issue_id), @link_method)
ON CONFLICT (branch_id) DO UPDATE SET issue_id = excluded.issue_id, link_method = excluded.link_method, linked_at = now();

-- LinkBranchByName links a branch that has no link to an issue its name names: no row when it has one meanwhile.
-- name: LinkBranchByName :execrows
INSERT INTO branch_issues (branch_id, org_id, issue_id, link_method) VALUES ($1, $2, $3, 'name') ON CONFLICT (branch_id) DO NOTHING;

-- UnlinkedPushBranches lists the live branches of a push's repository that have no link and that the push created,
-- moved or merged, with their repositories and their organization's issue key.
-- name: UnlinkedPushBranches :many
WITH pushed AS (
    SELECT substr(u ->> 'name', length('refs/heads/') + 1) AS name
    FROM pushes p, jsonb_array_elements(p.ref_updates) u
    WHERE p.id = @push_id AND starts_with(u ->> 'name', 'refs/heads/')
    UNION
    SELECT m ->> 'branch' FROM pushes p, jsonb_array_elements(p.merged_heads) m WHERE p.id = @push_id
)
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name, o.issue_key
FROM branches b
    JOIN pushed ON pushed.name = b.name
    JOIN repositories r ON r.id = b.repo_id
    JOIN organizations o ON o.id = b.org_id
WHERE b.repo_id = @repo_id AND b.archived_at IS NULL AND NOT starts_with(b.name, 'cobranch/')
  AND NOT EXISTS (SELECT 1 FROM branch_issues l WHERE l.branch_id = b.id)
ORDER BY b.name;

-- UnlinkedBranchesNaming lists an organization's live branches that have no link and whose name holds the text, in
-- any case, with their repositories, oldest first.
-- name: UnlinkedBranchesNaming :many
SELECT b.id, b.org_id, b.name, r.id AS repo_id, r.slug AS repo_slug, r.name AS repo_name
FROM branches b JOIN repositories r ON r.id = b.repo_id
WHERE b.org_id = @org_id AND b.archived_at IS NULL AND strpos(lower(b.name), lower(@text::text)) > 0
  AND NOT EXISTS (SELECT 1 FROM branch_issues l WHERE l.branch_id = b.id)
ORDER BY b.created_at, b.id;

-- MergedIssues lists the issues linked to the branches of a repository a push merged, with those branches' names:
-- the merges the push worker recorded. It finds a branch by the ID the push kept, deleted since or not, and one the
-- push kept no ID of by its name, while it is live.
-- name: MergedIssues :many
SELECT l.issue_id::uuid AS issue_id, i.org_id, b.name
FROM branches b
    JOIN branch_issues l ON l.branch_id = b.id
    JOIN issues i ON i.id = l.issue_id
WHERE b.repo_id = @repo_id AND (b.id = ANY (@ids::uuid[]) OR (b.name = ANY (@names::text[]) AND b.archived_at IS NULL))
ORDER BY b.name;

-- MoveIssue moves an issue to a status from one of the statuses it may leave, as its branches do, and stamps when it
-- closed: no row when it is in none of them now.
-- name: MoveIssue :one
WITH old AS (SELECT o.id, o.status FROM issues o WHERE o.id = @id AND o.status = ANY (@from_statuses::text[]) FOR UPDATE)
UPDATE issues i SET status = @status::text, updated_at = now(),
    closed_at = CASE WHEN @status::text IN ('delivered', 'canceled') THEN now() END
FROM old WHERE i.id = old.id
RETURNING old.status AS old_status;
