-- Usernames: every person who signs in and every agent holds a username, from one namespace for the installation, which
-- names them shortly and without doubt; this gives one to everyone who exists
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/usernames.mdx).
-- +goose Up

-- A principal's username: 1 to 39 lower-case letters, digits and single hyphens, starting and ending with a letter or
-- digit, which no other principal holds. Only a person or an agent holds one: a person once they have signed in, an
-- organization's agent from its creation, and a repository's agent while main's /cobranch.yaml declares it under a
-- name nobody else holds. The service refuses the reserved words; this holds the shape. Each change of a principal
-- bumps its version, which is a person's ETag.
ALTER TABLE principals
    ADD COLUMN username text CONSTRAINT principals_username_shape
        CHECK (char_length(username) <= 39 AND username ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    ADD COLUMN version bigint NOT NULL DEFAULT 1,
    ADD CONSTRAINT principals_username_kind CHECK (username IS NULL OR kind IN ('user', 'agent'));
CREATE UNIQUE INDEX principals_username ON principals (username);

-- +goose StatementBegin
-- shaped_username is text shaped to fit a username of at most max characters, as auth.SuggestUsername shapes it: lower
-- case, each run of anything else a hyphen, without hyphens at its ends; null when nothing of it fits.
CREATE FUNCTION shaped_username(text text, max integer) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT nullif(trim(BOTH '-' FROM left(trim(BOTH '-' FROM regexp_replace(lower(text), '[^a-z0-9]+', '-', 'g')), max)), '')
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- username_free answers whether candidate is no reserved word (auth.ReservedUsernames) and nobody holds it.
CREATE FUNCTION username_free(candidate text) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT candidate IS NOT NULL
        AND NOT candidate = ANY (ARRAY['admin', 'administrator', 'anonymous', 'cobranch', 'everyone', 'ghost', 'installation', 'me',
            'nobody', 'root', 'support', 'system'])
        AND NOT EXISTS (SELECT 1 FROM principals WHERE username = candidate)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- numbered_username is the first of base, base-2, base-3 and on that username_free answers, as auth.NumberedUsername
-- numbers them.
CREATE FUNCTION numbered_username(base text) RETURNS text LANGUAGE plpgsql STABLE AS $$
DECLARE
    candidate text := base;
    n integer := 1;
BEGIN
    WHILE NOT username_free(candidate) LOOP
        n := n + 1;
        candidate := trim(TRAILING '-' FROM left(base, 39 - length(n::text) - 1)) || '-' || n;
    END LOOP;
    RETURN candidate;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Repository agents first, since their files state their names: each its name, shaped to fit, the oldest first. One
-- whose name another holds already takes none, and doesn't resolve until its file renames it. A retired agent takes
-- none: its file no longer declares it.
DO $$
DECLARE
    agent record;
    candidate text;
BEGIN
    FOR agent IN SELECT principal_id, name FROM agents WHERE repo_id IS NOT NULL AND retired_at IS NULL ORDER BY created_at, principal_id LOOP
        candidate := shaped_username(agent.name, 39);
        IF username_free(candidate) THEN
            UPDATE principals SET username = candidate WHERE id = agent.principal_id;
        END IF;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Then every person who has signed in, the oldest first: the name of their email, a verified one first, shaped to
-- fit, or of their display name, numbered when taken. A login-less person, whom a push made for a commit's email, takes
-- one when they first sign in.
DO $$
DECLARE
    person record;
BEGIN
    FOR person IN
        SELECT p.id, coalesce(
            shaped_username(split_part((SELECT e.email FROM principal_emails e WHERE e.principal_id = p.id
                ORDER BY e.verified DESC, e.created_at LIMIT 1), '@', 1), 39),
            shaped_username(p.display_name, 39), 'user') AS base
        FROM principals p
        WHERE p.kind = 'user' AND EXISTS (SELECT 1 FROM identities i WHERE i.principal_id = p.id)
        ORDER BY p.created_at, p.id
    LOOP
        UPDATE principals SET username = numbered_username(person.base) WHERE id = person.id;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Then every organization's agent, the oldest first: its name shaped to fit, or that name after its organization's
-- slug when taken, numbered when that is taken too.
DO $$
DECLARE
    agent record;
BEGIN
    FOR agent IN
        SELECT a.principal_id, coalesce(shaped_username(a.name, 39), 'agent') AS base,
            coalesce(shaped_username(o.slug || '-' || a.name, 39), o.slug) AS prefixed
        FROM agents a JOIN organizations o ON o.id = a.org_id
        WHERE a.repo_id IS NULL
        ORDER BY a.created_at, a.principal_id
    LOOP
        UPDATE principals SET username = CASE WHEN username_free(agent.base) THEN agent.base ELSE numbered_username(agent.prefixed) END
        WHERE id = agent.principal_id;
    END LOOP;
END
$$;
-- +goose StatementEnd

DROP FUNCTION numbered_username(text);
DROP FUNCTION username_free(text);
DROP FUNCTION shaped_username(text, integer);

CREATE TRIGGER bump_version BEFORE UPDATE ON principals FOR EACH ROW EXECUTE FUNCTION bump_version();

-- +goose StatementBegin
-- username_taken says whether a person or an agent anywhere in the installation holds username, never who. It runs as
-- the owner of the tables, since a transaction pinned to one organization reads no other organization's agents, whose
-- usernames share the one namespace.
CREATE FUNCTION username_taken(username text) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT EXISTS (SELECT 1 FROM principals p WHERE p.username = username_taken.username)
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION username_taken(text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION username_taken(text) TO cobranch_tenant;

-- +goose Down
DROP FUNCTION username_taken(text);
DROP TRIGGER bump_version ON principals;
DROP INDEX principals_username;
ALTER TABLE principals DROP CONSTRAINT principals_username_kind, DROP COLUMN version, DROP COLUMN username;
