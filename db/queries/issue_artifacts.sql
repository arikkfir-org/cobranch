-- IssueArtifacts lists the artifacts on an issue, the first attached first, each with its newest version's format and
-- size, whether it is open to the issue's readers, and who attached it and when.
-- name: IssueArtifacts :many
SELECT a.id, a.title, a.kind, a.head_version, v.media_type, octet_length(v.body)::bigint AS size, ia.open_to_readers, ia.version, ia.attached_at,
       ia.attached_by, p.display_name AS attacher_name, p.username AS attacher_username
FROM issue_artifacts ia
    JOIN artifacts a ON a.id = ia.artifact_id
    JOIN artifact_versions v ON v.artifact_id = a.id AND v.number = a.head_version
    LEFT JOIN principals p ON p.id = ia.attached_by
WHERE ia.issue_id = @issue_id
ORDER BY ia.attached_at, a.id;

-- IssueArtifactsWith lists the IDs of the artifacts on the issue where the principal holds the permission, as
-- ArtifactPermissions answers it.
-- name: IssueArtifactsWith :many
SELECT ia.artifact_id FROM issue_artifacts ia
WHERE ia.issue_id = @issue_id
  AND EXISTS (SELECT 1 FROM artifact_permissions(@principal_id::uuid, ia.artifact_id) ap WHERE ap.permission = @permission::text);

-- InsertIssueArtifact attaches an artifact to an issue of its organization: no row when either isn't there.
-- name: InsertIssueArtifact :execrows
INSERT INTO issue_artifacts (issue_id, artifact_id, org_id, open_to_readers, attached_by)
SELECT i.id, a.id, i.org_id, @open_to_readers, @actor_id::uuid
FROM issues i JOIN artifacts a ON a.org_id = i.org_id
WHERE i.id = @issue_id AND a.id = @artifact_id;

-- IssueArtifactForUpdate locks an artifact's place on an issue to the end of the transaction.
-- name: IssueArtifactForUpdate :one
SELECT org_id, open_to_readers, version FROM issue_artifacts WHERE issue_id = @issue_id AND artifact_id = @artifact_id FOR UPDATE;

-- name: UpdateIssueArtifact :exec
UPDATE issue_artifacts SET open_to_readers = @open_to_readers WHERE issue_id = @issue_id AND artifact_id = @artifact_id;

-- name: DeleteIssueArtifact :exec
DELETE FROM issue_artifacts WHERE issue_id = @issue_id AND artifact_id = @artifact_id;
