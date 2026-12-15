-- name: InsertPrincipal :exec
INSERT INTO principals (id, kind, display_name, username, created_at) VALUES (@id, @kind, @display_name, sqlc.narg(username), @created_at);

-- name: InsertEmail :exec
INSERT INTO principal_emails (email, principal_id, verified) VALUES ($1, $2, $3);

-- name: Emails :many
SELECT email, verified FROM principal_emails WHERE principal_id = $1 ORDER BY created_at;

-- EmailHolder finds the user who holds the email, verified, and the issuer of their latest identity, or an empty issuer without one.
-- name: EmailHolder :one
SELECT e.principal_id,
    coalesce((SELECT i.issuer FROM identities i WHERE i.principal_id = e.principal_id
        ORDER BY i.last_sign_in_at DESC LIMIT 1), '')::text AS issuer
FROM principal_emails e WHERE e.email = $1 AND e.verified;

-- LoginlessHolder finds the login-less user who holds the email, unverified: a user with no identity, whom a push
-- made for a commit's author or committer.
-- name: LoginlessHolder :one
SELECT e.principal_id FROM principal_emails e
WHERE e.email = $1 AND NOT e.verified AND NOT EXISTS (SELECT 1 FROM identities i WHERE i.principal_id = e.principal_id);

-- AdoptPrincipal names a login-less user whom a new identity signs in as, and gives them username, as signing up does.
-- name: AdoptPrincipal :execrows
UPDATE principals SET display_name = @display_name, username = @username WHERE id = @id AND kind = 'user';

-- name: VerifyEmail :execrows
UPDATE principal_emails SET verified = true WHERE email = $1 AND principal_id = $2;

-- UsernameTaken reports whether a person or an agent anywhere in the installation holds username, whichever
-- organization the transaction is pinned to.
-- name: UsernameTaken :one
SELECT username_taken(@username::text)::boolean AS taken;

-- SetUsername gives principal id username, when it is at version, or at any version when version is negative, and
-- answers its new version; no row otherwise.
-- name: SetUsername :one
UPDATE principals SET username = @username WHERE id = @id AND (@version::bigint < 0 OR version = @version::bigint) RETURNING version;

-- name: Principal :one
SELECT * FROM principals WHERE id = @id;

-- MentionablePrincipals finds who of usernames, each lower case, the pinned organization's texts mention: its members
-- and its agents, an organization's or a repository's. A member's transaction and a visitor's answer alike, through
-- member_of_current_org, since a visitor reads no membership.
-- name: MentionablePrincipals :many
SELECT p.id, p.kind, p.username::text AS username, p.display_name FROM principals p
WHERE p.username = ANY (@usernames::text[])
  AND ((p.kind = 'agent' AND p.org_id = @org_id::uuid) OR (p.kind = 'user' AND member_of_current_org(p.id)));

-- PrincipalNamed finds the person or the agent that holds username, wherever it belongs.
-- name: PrincipalNamed :one
SELECT * FROM principals WHERE username = @username::text;
