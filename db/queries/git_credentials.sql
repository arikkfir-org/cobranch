-- LockGitCredentials holds the Git credentials a principal holds for a repository while the transaction counts and
-- adds one, so that two requests at once don't both pass the cap.
-- name: LockGitCredentials :exec
SELECT pg_advisory_xact_lock(hashtextextended('cobranch.git_credentials:' || sqlc.arg(principal_id)::uuid::text || ':' || sqlc.arg(repo_id)::uuid::text, 0));

-- LiveGitCredentialCount counts the Git credentials a principal holds for a repository that haven't expired at now.
-- name: LiveGitCredentialCount :one
SELECT count(*) FROM git_credentials
WHERE principal_id = @principal_id::uuid AND repo_id = @repo_id::uuid AND expires_at > @now::timestamptz;

-- InsertGitCredential records a Git credential, by its secret's hash.
-- name: InsertGitCredential :exec
INSERT INTO git_credentials (id, org_id, repo_id, principal_id, access, token_hash, hint, parent_kind, parent_hash,
    oauth_grant_id, created_at, expires_at)
VALUES (@id, @org_id, @repo_id, @principal_id, @access, @token_hash, @hint, @parent_kind, sqlc.narg(parent_hash)::bytea,
    sqlc.narg(oauth_grant_id)::uuid, @created_at, @expires_at);

-- GitCredentialByHash finds a Git credential by its secret's hash, expired or not.
-- name: GitCredentialByHash :one
SELECT * FROM git_credentials WHERE token_hash = @token_hash;

-- DeleteExpiredGitCredentials deletes the Git credentials that expired before now.
-- name: DeleteExpiredGitCredentials :execrows
DELETE FROM git_credentials WHERE expires_at < @now::timestamptz;
