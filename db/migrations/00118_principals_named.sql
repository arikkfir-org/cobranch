-- +goose Up
-- +goose StatementBegin
-- principals_named finds who holds usernames, lower-case, anywhere in the installation, as repository repo_id's
-- organization may know them: a person, or an agent of that organization, with their ID, kind and whether they are
-- suspended; an agent of another organization as its username alone, with the nil ID and no kind, which says the
-- username is taken and never who holds it, as username_taken does. It runs as the owner of the tables, since a
-- transaction pinned to one organization reads no other organization's agents, whose usernames share the one
-- namespace: without it, a username such an agent holds would read as nobody's there, and as the agent's elsewhere.
CREATE FUNCTION principals_named(repo_id uuid, usernames text[])
    RETURNS TABLE (id uuid, kind text, username text, suspended boolean) LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT CASE WHEN o.own THEN p.id ELSE '00000000-0000-0000-0000-000000000000'::uuid END,
        CASE WHEN o.own THEN p.kind ELSE '' END, p.username, o.own AND p.suspended
    FROM principals p JOIN repositories r ON r.id = principals_named.repo_id
    CROSS JOIN LATERAL (SELECT p.org_id IS NULL OR p.org_id = r.org_id AS own) o
    WHERE p.username = ANY (principals_named.usernames)
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION principals_named(uuid, text[]) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION principals_named(uuid, text[]) TO cobranch_tenant;

-- +goose Down
DROP FUNCTION principals_named(uuid, text[]);
