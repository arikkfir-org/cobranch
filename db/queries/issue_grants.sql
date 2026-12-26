-- IssuePermissions lists the permissions the principal holds on an issue, as issue_permissions finds them: through its
-- grants on the issue, on its repository and at its organization, each kept to permissions, the issues' own.
-- name: IssuePermissions :many
SELECT DISTINCT p.permission::text AS permission FROM issue_permissions(@principal_id::uuid, @issue_id::uuid) p
WHERE p.permission = ANY (@permissions::text[]) ORDER BY 1;

-- IssuesWith lists the IDs of the organization's issues where one of the principals holds the permission through a grant
-- on the issue itself, and every one of them holds it there through any grant.
-- name: IssuesWith :many
SELECT i.id FROM issues i
WHERE i.org_id = @org_id
  AND i.id IN (SELECT g.scope_id FROM grants g JOIN roles r ON r.id = g.role_id
               WHERE g.principal_id = ANY (@principal_ids::uuid[]) AND g.scope = 'issue' AND @permission::text = ANY (r.permissions))
  AND (cardinality(@principal_ids::uuid[]) = 1
       OR NOT EXISTS (SELECT 1 FROM unnest(@principal_ids::uuid[]) p (id)
                      WHERE NOT EXISTS (SELECT 1 FROM issue_permissions(p.id, i.id) ip WHERE ip.permission = @permission::text)))
ORDER BY i.id;

-- IssueGrantees lists the roles principals hold on an issue itself, by display name.
-- name: IssueGrantees :many
SELECT p.id, p.kind, p.display_name, p.username, g.role_id FROM grants g JOIN principals p ON p.id = g.principal_id
WHERE g.scope = 'issue' AND g.scope_id = @issue_id::uuid ORDER BY p.display_name, p.id, g.role_id;

-- LockIssue locks an issue against its deletion until the transaction ends: no row once it is gone. Its other changes
-- go on.
-- name: LockIssue :one
SELECT id FROM issues WHERE id = @id FOR KEY SHARE;

-- DeleteIssueGrantsAt takes every role the principal holds on the organization's issues: they go with the membership.
-- name: DeleteIssueGrantsAt :execrows
DELETE FROM grants g USING issues i
WHERE g.principal_id = @principal_id AND g.scope = 'issue' AND g.scope_id = i.id AND i.org_id = @org_id::uuid;

-- DeleteIssueGrants takes the roles the principal holds on an issue itself.
-- name: DeleteIssueGrants :execrows
DELETE FROM grants WHERE principal_id = @principal_id AND scope = 'issue' AND scope_id = @issue_id::uuid;
