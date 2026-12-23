-- Connected apps (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Signing in
-- with OAuth"). The app an event's actor acted through: the OAuth app a person let act as them, by the URL of its
-- client document and the name the document gave it then, so the activity shows the person with the app's name beside
-- it. Both are null for an event no app caused. An event keeps them after its grant ends, as it keeps its actor.
-- +goose Up
ALTER TABLE events ADD COLUMN client_id text, ADD COLUMN client_name text;

-- +goose StatementBegin
-- notify_oauth_grant_changes notifies cobranch_changes (00066) with each organization a grant acts in, before the
-- change and after it, so the servers that follow Settings · Connected apps read it again: the organizations it names,
-- or, for a grant that reaches every organization of its person's, those they are a member of. An app's use moves its
-- grant's last_used_at at most once a minute, which the page shows too.
CREATE FUNCTION notify_oauth_grant_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    g oauth_grants;
    org uuid;
BEGIN
    FOREACH g IN ARRAY ARRAY[OLD, NEW] LOOP
        CONTINUE WHEN g IS NULL;
        FOR org IN
            SELECT unnest(g.org_ids) WHERE g.org_ids IS NOT NULL
            UNION
            SELECT m.org_id FROM memberships m WHERE g.org_ids IS NULL AND m.user_id = g.principal_id
        LOOP
            PERFORM pg_notify('cobranch_changes', org::text);
        END LOOP;
    END LOOP;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON oauth_grants
    FOR EACH ROW EXECUTE FUNCTION notify_oauth_grant_changes();

-- +goose Down
DROP TRIGGER notify_changes ON oauth_grants;
DROP FUNCTION notify_oauth_grant_changes();
ALTER TABLE events DROP COLUMN client_name, DROP COLUMN client_id;
