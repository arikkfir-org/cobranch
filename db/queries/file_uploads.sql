-- InsertFileUpload records an upload password, by its hash.
-- name: InsertFileUpload :exec
INSERT INTO file_uploads (id, org_id, issue_id, requested_by, file_name, open_to_readers, password_hash, parent_kind,
    parent_hash, oauth_grant_id, created_at, expires_at)
VALUES (@id, @org_id, @issue_id, @requested_by, @file_name, @open_to_readers, @password_hash, @parent_kind,
    sqlc.narg(parent_hash)::bytea, sqlc.narg(oauth_grant_id)::uuid, @created_at, @expires_at);

-- FileUploadByHash finds an upload password by its hash, expired or not, with its issue's number and its organization's
-- slug.
-- name: FileUploadByHash :one
SELECT sqlc.embed(file_uploads), issues.number, organizations.slug
FROM file_uploads
JOIN issues ON issues.id = file_uploads.issue_id
JOIN organizations ON organizations.id = file_uploads.org_id
WHERE file_uploads.password_hash = @password_hash;

-- DeleteFileUpload deletes an upload password, which its one upload does as it starts.
-- name: DeleteFileUpload :execrows
DELETE FROM file_uploads WHERE id = @id;

-- DeleteExpiredFileUploads deletes the upload passwords that expired before now.
-- name: DeleteExpiredFileUploads :execrows
DELETE FROM file_uploads WHERE expires_at < @now::timestamptz;
