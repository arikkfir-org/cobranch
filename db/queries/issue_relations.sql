-- IssueRelations lists the relations of an issue, oldest first. Each row has the relation's kind as the table keeps it,
-- whether the issue is its from side, who added it and when, and the other issue: its number, title, status and
-- repository, with its organization's issue key.
-- name: IssueRelations :many
SELECT ir.kind, ir.from_issue_id = @issue_id AS outgoing, ir.created_at, ir.created_by, p.display_name AS creator_name, p.username AS creator_username,
       o.id AS other_id, o.number AS other_number, o.title AS other_title, o.status AS other_status, o.repo_id AS other_repo_id, org.issue_key
FROM issue_relations ir
    JOIN issues o ON o.id = CASE WHEN ir.from_issue_id = @issue_id THEN ir.to_issue_id ELSE ir.from_issue_id END
    JOIN organizations org ON org.id = o.org_id
    LEFT JOIN principals p ON p.id = ir.created_by
WHERE ir.from_issue_id = @issue_id OR ir.to_issue_id = @issue_id
ORDER BY ir.created_at, o.number;

-- name: InsertIssueRelation :exec
INSERT INTO issue_relations (from_issue_id, to_issue_id, org_id, kind, created_by)
VALUES (@from_issue_id, @to_issue_id, @org_id, @kind, sqlc.narg(created_by));

-- DeleteIssueRelation deletes a relation, and counts the rows it deleted: none when the issues don't relate so.
-- name: DeleteIssueRelation :execrows
DELETE FROM issue_relations WHERE from_issue_id = @from_issue_id AND to_issue_id = @to_issue_id AND kind = @kind;

-- LockIssues locks issues, and the epics they are in, until the transaction ends. It locks the epics last, and each
-- kind in the order of their IDs, as a change of an issue locks its epic after it. So two transactions that lock the
-- same issues never wait for each other.
-- name: LockIssues :exec
SELECT i.id FROM issues i
WHERE i.id = ANY (@issue_ids::uuid[]) OR i.id IN (SELECT o.epic_id FROM issues o WHERE o.id = ANY (@issue_ids::uuid[]))
ORDER BY i.kind = 'epic', i.id
FOR UPDATE;

-- IssueRepositories finds the repository of each of the issues that are still there: none for an issue about none.
-- name: IssueRepositories :many
SELECT id, repo_id FROM issues WHERE id = ANY (@issue_ids::uuid[]);
