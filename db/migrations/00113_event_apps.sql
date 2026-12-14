-- The app an event's actor acted through: the OAuth app a person let act as them, by the URL of its client document
-- and the name the document gave it then, so the activity shows the person with the app's name beside it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.md, "Signing in with OAuth").
-- Both are null for an event no app caused. An event keeps them after its grant ends, as it keeps its actor.
-- +goose Up
ALTER TABLE events ADD COLUMN client_id text, ADD COLUMN client_name text;

-- +goose Down
ALTER TABLE events DROP COLUMN client_name, DROP COLUMN client_id;
