-- Reads of events that wait: recording an event notifies channel cobranch_changes with its organization and its
-- repository, so a read that waits for an event after its cursor reads again as soon as one is recorded
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events"). Most events
-- already came with such a notification from the row that made them, which PostgreSQL sends once per transaction;
-- a message in a chat came with none.
-- +goose Up

-- +goose StatementBegin
-- record_event records event, an event of kind of repository repo_id (NULL for none) in the organization: it keeps it
-- among recent_events, once, queues its delivery to each webhook that wants it, and notifies cobranch_changes with the
-- organization and the repository, for the reads that wait for an event.
CREATE OR REPLACE FUNCTION record_event(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO recent_events (id, org_id, repo_id, kind, event)
    VALUES ((record_event.event ->> 'id')::uuid, record_event.org_id, record_event.repo_id, record_event.kind, record_event.event)
    ON CONFLICT (id) DO NOTHING;
    PERFORM queue_webhook_deliveries(record_event.org_id, record_event.repo_id, record_event.kind, record_event.event);
    PERFORM pg_notify('cobranch_changes', record_event.org_id::text);
    IF record_event.repo_id IS NOT NULL THEN
        PERFORM pg_notify('cobranch_changes', record_event.repo_id::text);
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_event(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO recent_events (id, org_id, repo_id, kind, event)
    VALUES ((record_event.event ->> 'id')::uuid, record_event.org_id, record_event.repo_id, record_event.kind, record_event.event)
    ON CONFLICT (id) DO NOTHING;
    PERFORM queue_webhook_deliveries(record_event.org_id, record_event.repo_id, record_event.kind, record_event.event);
END
$$;
-- +goose StatementEnd
