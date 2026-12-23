-- The installation's keys for signing job runs' ID tokens
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-id-tokens.mdx, "Signing keys"). A key
-- is published in every organization's issuer's key set from the moment its row exists; the newest whose signs_from
-- has passed signs. The controller makes and rotates them; a key that stopped signing is deleted once its last tokens
-- expired. They belong to no organization.

-- +goose Up

CREATE TABLE id_token_keys (
    -- The key's ID, which a token names (kid).
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    -- The public half, as a JSON Web Key.
    public_jwk jsonb NOT NULL,
    -- The private half, PKCS #8, sealed with the secrets key for this row.
    private_key bytea NOT NULL,
    signs_from timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX id_token_keys_signs_from ON id_token_keys (signs_from);
CREATE TRIGGER audit AFTER INSERT OR DELETE ON id_token_keys FOR EACH ROW EXECUTE FUNCTION audit('private_key');
SELECT close_to_visitors('id_token_keys');

-- +goose Down

DROP TABLE id_token_keys;
