-- name: InsertOAuthRequest :exec
INSERT INTO oauth_authorizations (request_hash, client_id, client_name, redirect_uri, state, code_challenge, resource, expires_at)
VALUES (@request_hash, @client_id, @client_name, @redirect_uri, @state, @code_challenge, @resource, @expires_at);

-- OAuthRequest reads an authorization that still waits for its person's answer.
-- name: OAuthRequest :one
SELECT * FROM oauth_authorizations WHERE request_hash = @request_hash AND code_hash IS NULL;

-- AllowOAuthRequest records a person's yes to an authorization that still waits for one, with its code.
-- name: AllowOAuthRequest :execrows
UPDATE oauth_authorizations
SET principal_id = @principal_id, access = @access, org_ids = sqlc.narg(org_ids)::uuid[], code_hash = @code_hash,
    expires_at = @expires_at
WHERE request_hash = @request_hash AND code_hash IS NULL;

-- name: DeleteOAuthRequest :execrows
DELETE FROM oauth_authorizations WHERE request_hash = @request_hash AND code_hash IS NULL;

-- name: OAuthCode :one
SELECT * FROM oauth_authorizations WHERE code_hash = @code_hash;

-- TradeOAuthCode marks a code traded for grant_id, once: a code traded already changes nothing.
-- name: TradeOAuthCode :execrows
UPDATE oauth_authorizations SET grant_id = @grant_id WHERE code_hash = @code_hash AND grant_id IS NULL;

-- name: OAuthCodeGrant :one
SELECT grant_id FROM oauth_authorizations WHERE code_hash = @code_hash;

-- name: InsertOAuthGrant :exec
INSERT INTO oauth_grants (id, principal_id, client_id, client_name, redirect_uri, access, org_ids, resource, created_at)
VALUES (@id, @principal_id, @client_id, @client_name, @redirect_uri, @access, sqlc.narg(org_ids)::uuid[], @resource,
    @created_at);

-- name: InsertOAuthToken :exec
INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at) VALUES (@token_hash, @grant_id, @kind, @expires_at);

-- OAuthToken reads a token with its grant and the grant's person.
-- name: OAuthToken :one
SELECT sqlc.embed(oauth_tokens), sqlc.embed(oauth_grants), sqlc.embed(principals)
FROM oauth_tokens
JOIN oauth_grants ON oauth_grants.id = oauth_tokens.grant_id
JOIN principals ON principals.id = oauth_grants.principal_id
WHERE oauth_tokens.token_hash = @token_hash;

-- OAuthGrantByID finds an app's grant, with its person, while it lasts.
-- name: OAuthGrantByID :one
SELECT sqlc.embed(oauth_grants), sqlc.embed(principals)
FROM oauth_grants JOIN principals ON principals.id = oauth_grants.principal_id
WHERE oauth_grants.id = @id;

-- UseOAuthRefreshToken marks a refresh token used, once: one used already changes nothing.
-- name: UseOAuthRefreshToken :execrows
UPDATE oauth_tokens SET used_at = @used_at WHERE token_hash = @token_hash AND kind = 'refresh' AND used_at IS NULL;

-- name: DeleteOAuthGrant :execrows
DELETE FROM oauth_grants WHERE id = @id AND principal_id = @principal_id;

-- name: TouchOAuthGrant :exec
UPDATE oauth_grants SET last_used_at = @used_at::timestamptz WHERE id = @id;

-- name: DeleteExpiredOAuthAuthorizations :execrows
DELETE FROM oauth_authorizations WHERE expires_at < @now;

-- name: DeleteExpiredOAuthTokens :execrows
DELETE FROM oauth_tokens WHERE expires_at < @now;

-- DeleteOAuthGrantsWithoutTokens ends the grants whose last token expired: their app can't act or refresh any more.
-- name: DeleteOAuthGrantsWithoutTokens :execrows
DELETE FROM oauth_grants g WHERE NOT EXISTS (SELECT FROM oauth_tokens t WHERE t.grant_id = g.id);

-- OAuthGrantsOf lists the grants a person gave apps, newest first.
-- name: OAuthGrantsOf :many
SELECT * FROM oauth_grants WHERE principal_id = @principal_id ORDER BY created_at DESC, id DESC;

-- OrganizationOAuthGrants lists the grants that let apps act in an organization, newest first, each with its person: a
-- member's grants that reach every organization of theirs or name it.
-- name: OrganizationOAuthGrants :many
SELECT sqlc.embed(g), p.display_name, p.kind, p.username
FROM oauth_grants g
JOIN memberships m ON m.user_id = g.principal_id AND m.org_id = @org_id
JOIN principals p ON p.id = g.principal_id
WHERE g.org_ids IS NULL OR @org_id = ANY (g.org_ids)
ORDER BY g.created_at DESC, g.id DESC;
