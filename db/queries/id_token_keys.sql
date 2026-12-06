-- LockIDTokenKeys holds the transaction's turn at changing the installation's ID token keys, so that two controllers
-- sweeping at once make one key.
-- name: LockIDTokenKeys :exec
SELECT pg_advisory_xact_lock(hashtextextended('cobranch.id_token_keys', 0));

-- IDTokenKeys lists the installation's ID token keys, the first to sign first.
-- name: IDTokenKeys :many
SELECT id, public_jwk, private_key, signs_from, created_at FROM id_token_keys ORDER BY signs_from, id;

-- InsertIDTokenKey publishes a key, which signs from signs_from.
-- name: InsertIDTokenKey :exec
INSERT INTO id_token_keys (id, public_jwk, private_key, signs_from) VALUES (@id, @public_jwk, @private_key, @signs_from);

-- DeleteIDTokenKeys removes keys: nothing they signed verifies any longer.
-- name: DeleteIDTokenKeys :exec
DELETE FROM id_token_keys WHERE id = ANY (@ids::uuid[]);
