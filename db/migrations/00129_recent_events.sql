-- The last day's events: every event webhooks send, kept for a day whether or not a webhook wants it, so that a client
-- reads what happened after a cursor, as the MCP server's events do
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events"). The triggers
-- that queued webhooks' deliveries now record each event first, with record_event, and queue its deliveries after.
-- +goose Up

-- An event as webhooks send it, kept a day: the thin JSON object a delivery posts, its kind, its organization and its
-- repository (NULL for an event of none), and the transaction that recorded it. A reader takes events in the order of
-- their transactions' IDs and only below the oldest transaction still running, so that one that commits later never
-- lands behind a cursor already past it. Cobranch writes them alone, so they aren't audited, and the controller deletes
-- them once recorded more than a day ago.
CREATE TABLE recent_events (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid REFERENCES repositories (id) ON DELETE CASCADE,
    kind text NOT NULL,
    event jsonb NOT NULL,
    transaction_id bigint NOT NULL DEFAULT pg_current_xact_id()::text::bigint,
    recorded_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX recent_events_organization ON recent_events (org_id, transaction_id, id);
CREATE INDEX recent_events_recorded ON recent_events (recorded_at);

-- +goose StatementBegin
-- event_names_branch reports whether event, as webhooks send it, happened to the branch named branch: a push that moved
-- it, a branch event, a review of its head, a message in its chat, a run on it, or a delivery of it.
CREATE FUNCTION event_names_branch(event jsonb, branch text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
SELECT coalesce(event -> 'branch' ->> 'name' = branch
    OR event -> 'push' -> 'refs' @> jsonb_build_array(jsonb_build_object('name', 'refs/heads/' || branch))
    OR event -> 'review' -> 'branches' @> jsonb_build_array(jsonb_build_object('name', branch))
    OR event -> 'run' ->> 'ref' = 'refs/heads/' || branch
    OR event -> 'delivery' -> 'environment' ->> 'branch' = branch, false)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- record_event records event, an event of kind of repository repo_id (NULL for none) in the organization: it keeps it
-- among recent_events, once, and queues its delivery to each webhook that wants it.
CREATE FUNCTION record_event(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO recent_events (id, org_id, repo_id, kind, event)
    VALUES ((record_event.event ->> 'id')::uuid, record_event.org_id, record_event.repo_id, record_event.kind, record_event.event)
    ON CONFLICT (id) DO NOTHING;
    PERFORM queue_webhook_deliveries(record_event.org_id, record_event.repo_id, record_event.kind, record_event.event);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_event_webhooks records an event the events table records, and queues the webhooks' deliveries of it: a push, a
-- review submitted, a message posted in a branch's chat or an issue's (never a private conversation's), and an issue
-- created, changed, deleted, or linked to a branch or unlinked from one, which is issue.changed with its action.
CREATE OR REPLACE FUNCTION queue_event_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    kind text;
    repo uuid;
    issue uuid;
    fields jsonb;
BEGIN
    CASE
    WHEN NEW.kind = 'repo.pushed' THEN
        kind := 'push';
        repo := NEW.subject_id;
    WHEN NEW.kind = 'review.submitted' THEN
        kind := 'review.submitted';
        repo := (NEW.details ->> 'repo')::uuid;
    WHEN NEW.kind IN ('chat.message.posted', 'chat.thread.started') THEN
        IF NEW.details ? 'conversation' OR NEW.details ->> 'message' IS NULL THEN
            RETURN NULL;
        END IF;
        kind := 'message.posted';
        IF NEW.details ? 'issue' THEN
            issue := (NEW.details ->> 'issue')::uuid;
            repo := (SELECT i.repo_id FROM issues i WHERE i.id = issue);
        ELSE
            repo := (NEW.details ->> 'repo')::uuid;
        END IF;
    ELSE
        kind := 'issue.changed';
        IF NEW.kind = 'issue.deleted' THEN
            repo := (NEW.details ->> 'repo')::uuid;
        ELSE
            issue := NEW.subject_id;
            repo := (SELECT i.repo_id FROM issues i WHERE i.id = issue);
        END IF;
    END CASE;
    CASE kind
    WHEN 'push' THEN
        fields := jsonb_build_object('push', jsonb_build_object('id', NEW.details -> 'push', 'commitCount', NEW.details -> 'commits',
            'refCount', jsonb_array_length(NEW.details -> 'refs'),
            'refs', coalesce((SELECT jsonb_agg(r.value ORDER BY r.n) FROM jsonb_array_elements(NEW.details -> 'refs') WITH ORDINALITY r (value, n) WHERE r.n <= 50), '[]')));
    WHEN 'review.submitted' THEN
        fields := jsonb_build_object('review', jsonb_build_object('id', NEW.subject_id, 'sha', NEW.details -> 'sha', 'state', NEW.details -> 'state',
            'branches', coalesce((SELECT jsonb_agg(jsonb_build_object('id', b.id, 'name', b.name) ORDER BY b.name) FROM branches b
                WHERE b.repo_id = repo AND b.head = NEW.details ->> 'sha' AND b.archived_at IS NULL), '[]')));
    WHEN 'message.posted' THEN
        fields := jsonb_build_object('thread', jsonb_build_object('id', NEW.details -> 'thread'), 'message', jsonb_build_object('id', NEW.details -> 'message'));
        IF issue IS NOT NULL THEN
            fields := fields || jsonb_build_object('issue', webhook_issue(issue));
        ELSE
            fields := fields || jsonb_build_object('branch', (SELECT jsonb_build_object('id', b.id, 'name', b.name) FROM branches b WHERE b.id = NEW.subject_id));
        END IF;
    ELSE
        fields := jsonb_build_object('action', substr(NEW.kind, length('issue.') + 1), 'issue', coalesce(webhook_issue(issue),
            jsonb_build_object('id', NEW.details -> 'issue', 'number', NEW.details -> 'number', 'title', NEW.details -> 'title')));
    END CASE;
    PERFORM record_event(NEW.org_id, repo, kind,
        webhook_event(NEW.id, kind, NEW.at, NEW.actor_id, NEW.org_id, repo) || jsonb_strip_nulls(fields));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_branch_webhooks records a branch's status changing, by Cobranch, and its merge, by whoever merged it, and
-- queues the webhooks' deliveries of each. Neither is recorded as an event: each gets an ID of its own. Processing,
-- which a push or a running check sets while Cobranch works the status out, is none: the status it settles on is, even
-- the one it had before, whose previous status is then processing.
CREATE OR REPLACE FUNCTION queue_branch_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM record_event(NEW.org_id, NEW.repo_id, 'branch.status_changed',
        webhook_event(uuidv7(), 'branch.status_changed', now(), '00000000-0000-7000-8000-000000000002', NEW.org_id, NEW.repo_id)
        || jsonb_build_object('branch', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'name', NEW.name, 'head', NEW.head,
            'status', NEW.status, 'previousStatus', OLD.status))));
    IF NEW.status = 'merged' THEN
        PERFORM record_event(NEW.org_id, NEW.repo_id, 'branch.merged',
            webhook_event(uuidv7(), 'branch.merged', coalesce(NEW.merged_at, now()), coalesce(NEW.merged_by, '00000000-0000-7000-8000-000000000002'),
                NEW.org_id, NEW.repo_id)
            || jsonb_build_object('branch', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'name', NEW.name, 'head', coalesce(NEW.merged_head, NEW.head)))));
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_run_webhooks records a run's end, whatever ended it, by its job, and queues the webhooks' deliveries of it.
CREATE OR REPLACE FUNCTION queue_run_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.ended_at IS NULL OR (TG_OP = 'UPDATE' AND OLD.ended_at IS NOT NULL) THEN
        RETURN NULL;
    END IF;
    PERFORM record_event(NEW.org_id, NEW.repo_id, 'run.ended',
        webhook_event(uuidv7(), 'run.ended', NEW.ended_at, NEW.job_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('run', jsonb_build_object('id', NEW.id, 'number', NEW.number, 'state', NEW.state, 'sha', NEW.sha, 'ref', NEW.ref,
            'job', (SELECT jsonb_build_object('id', j.principal_id, 'name', j.name) FROM jobs j WHERE j.principal_id = NEW.job_id))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_delivery_webhooks records a delivery's end, by its environment's target, as the repository's activity lists
-- them, and queues the webhooks' deliveries of it: a resync, which a schedule or drift starts again and again, is none
-- of them.
CREATE OR REPLACE FUNCTION queue_delivery_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    environment environments;
BEGIN
    IF NEW.ended_at IS NULL OR NEW.kind = 'resync' OR (TG_OP = 'UPDATE' AND OLD.ended_at IS NOT NULL) THEN
        RETURN NULL;
    END IF;
    SELECT * INTO environment FROM environments e WHERE e.id = NEW.environment_id;
    PERFORM record_event(NEW.org_id, NEW.repo_id, 'delivery.ended',
        webhook_event(uuidv7(), 'delivery.ended', NEW.ended_at, environment.target_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('delivery', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'number', NEW.number, 'kind', NEW.kind, 'state', NEW.state,
            'sha', NEW.sha, 'environment', jsonb_build_object('id', NEW.environment_id, 'branch', environment.branch)))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_auto_merge_webhooks records event auto_merge.changed, and queues the webhooks' deliveries of it: what happened
-- to the auto-merge (on, taken_over or off), its branch, and its holder, its method (none for the base's) and, once off,
-- why, at which head and with what message.
CREATE OR REPLACE FUNCTION queue_auto_merge_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM record_event(NEW.org_id, NEW.subject_id, 'auto_merge.changed',
        webhook_event(NEW.id, 'auto_merge.changed', NEW.at, NEW.actor_id, NEW.org_id, NEW.subject_id)
        || jsonb_build_object('action', NEW.details -> 'action',
            'branch', jsonb_build_object('id', NEW.details -> 'branchID', 'name', NEW.details -> 'branch'),
            'autoMerge', jsonb_strip_nulls(jsonb_build_object(
                'holder', coalesce((SELECT jsonb_build_object('id', p.id, 'name', p.display_name) FROM principals p
                    WHERE p.id = (NEW.details ->> 'holder')::uuid), jsonb_build_object('id', NEW.details -> 'holder')),
                'method', nullif(NEW.details ->> 'method', ''), 'reason', NEW.details -> 'reason', 'head', NEW.details -> 'head',
                'message', NEW.details -> 'message'))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- Every event is recorded now, so none asks first whether a webhook wants it.
DROP FUNCTION webhooks_want(uuid, uuid, text);

SELECT isolate_organization('recent_events');
SELECT close_to_visitors('recent_events');

-- +goose Down
-- Rolling back forgets the last day's events; the triggers queue webhooks' deliveries alone again, and only of the
-- events a webhook wants.

-- +goose StatementBegin
CREATE FUNCTION webhooks_want(org_id uuid, repo_id uuid, kind text) RETURNS boolean LANGUAGE sql STABLE AS $$
SELECT EXISTS (SELECT 1 FROM webhooks w WHERE w.org_id = webhooks_want.org_id AND webhooks_want.kind = ANY (w.events)
    AND (w.repo_id IS NULL OR w.repo_id = webhooks_want.repo_id))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_event_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    kind text;
    repo uuid;
    issue uuid;
    fields jsonb;
BEGIN
    CASE
    WHEN NEW.kind = 'repo.pushed' THEN
        kind := 'push';
        repo := NEW.subject_id;
    WHEN NEW.kind = 'review.submitted' THEN
        kind := 'review.submitted';
        repo := (NEW.details ->> 'repo')::uuid;
    WHEN NEW.kind IN ('chat.message.posted', 'chat.thread.started') THEN
        IF NEW.details ? 'conversation' OR NEW.details ->> 'message' IS NULL THEN
            RETURN NULL;
        END IF;
        kind := 'message.posted';
        IF NEW.details ? 'issue' THEN
            issue := (NEW.details ->> 'issue')::uuid;
            repo := (SELECT i.repo_id FROM issues i WHERE i.id = issue);
        ELSE
            repo := (NEW.details ->> 'repo')::uuid;
        END IF;
    ELSE
        kind := 'issue.changed';
        IF NEW.kind = 'issue.deleted' THEN
            repo := (NEW.details ->> 'repo')::uuid;
        ELSE
            issue := NEW.subject_id;
            repo := (SELECT i.repo_id FROM issues i WHERE i.id = issue);
        END IF;
    END CASE;
    IF NOT webhooks_want(NEW.org_id, repo, kind) THEN
        RETURN NULL;
    END IF;
    CASE kind
    WHEN 'push' THEN
        fields := jsonb_build_object('push', jsonb_build_object('id', NEW.details -> 'push', 'commitCount', NEW.details -> 'commits',
            'refCount', jsonb_array_length(NEW.details -> 'refs'),
            'refs', coalesce((SELECT jsonb_agg(r.value ORDER BY r.n) FROM jsonb_array_elements(NEW.details -> 'refs') WITH ORDINALITY r (value, n) WHERE r.n <= 50), '[]')));
    WHEN 'review.submitted' THEN
        fields := jsonb_build_object('review', jsonb_build_object('id', NEW.subject_id, 'sha', NEW.details -> 'sha', 'state', NEW.details -> 'state',
            'branches', coalesce((SELECT jsonb_agg(jsonb_build_object('id', b.id, 'name', b.name) ORDER BY b.name) FROM branches b
                WHERE b.repo_id = repo AND b.head = NEW.details ->> 'sha' AND b.archived_at IS NULL), '[]')));
    WHEN 'message.posted' THEN
        fields := jsonb_build_object('thread', jsonb_build_object('id', NEW.details -> 'thread'), 'message', jsonb_build_object('id', NEW.details -> 'message'));
        IF issue IS NOT NULL THEN
            fields := fields || jsonb_build_object('issue', webhook_issue(issue));
        ELSE
            fields := fields || jsonb_build_object('branch', (SELECT jsonb_build_object('id', b.id, 'name', b.name) FROM branches b WHERE b.id = NEW.subject_id));
        END IF;
    ELSE
        fields := jsonb_build_object('action', substr(NEW.kind, length('issue.') + 1), 'issue', coalesce(webhook_issue(issue),
            jsonb_build_object('id', NEW.details -> 'issue', 'number', NEW.details -> 'number', 'title', NEW.details -> 'title')));
    END CASE;
    PERFORM queue_webhook_deliveries(NEW.org_id, repo, kind,
        webhook_event(NEW.id, kind, NEW.at, NEW.actor_id, NEW.org_id, repo) || jsonb_strip_nulls(fields));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_branch_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF webhooks_want(NEW.org_id, NEW.repo_id, 'branch.status_changed') THEN
        PERFORM queue_webhook_deliveries(NEW.org_id, NEW.repo_id, 'branch.status_changed',
            webhook_event(uuidv7(), 'branch.status_changed', now(), '00000000-0000-7000-8000-000000000002', NEW.org_id, NEW.repo_id)
            || jsonb_build_object('branch', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'name', NEW.name, 'head', NEW.head,
                'status', NEW.status, 'previousStatus', OLD.status))));
    END IF;
    IF NEW.status = 'merged' AND webhooks_want(NEW.org_id, NEW.repo_id, 'branch.merged') THEN
        PERFORM queue_webhook_deliveries(NEW.org_id, NEW.repo_id, 'branch.merged',
            webhook_event(uuidv7(), 'branch.merged', coalesce(NEW.merged_at, now()), coalesce(NEW.merged_by, '00000000-0000-7000-8000-000000000002'),
                NEW.org_id, NEW.repo_id)
            || jsonb_build_object('branch', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'name', NEW.name, 'head', coalesce(NEW.merged_head, NEW.head)))));
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_run_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.ended_at IS NULL OR (TG_OP = 'UPDATE' AND OLD.ended_at IS NOT NULL) OR NOT webhooks_want(NEW.org_id, NEW.repo_id, 'run.ended') THEN
        RETURN NULL;
    END IF;
    PERFORM queue_webhook_deliveries(NEW.org_id, NEW.repo_id, 'run.ended',
        webhook_event(uuidv7(), 'run.ended', NEW.ended_at, NEW.job_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('run', jsonb_build_object('id', NEW.id, 'number', NEW.number, 'state', NEW.state, 'sha', NEW.sha, 'ref', NEW.ref,
            'job', (SELECT jsonb_build_object('id', j.principal_id, 'name', j.name) FROM jobs j WHERE j.principal_id = NEW.job_id))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_delivery_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    environment environments;
BEGIN
    IF NEW.ended_at IS NULL OR NEW.kind = 'resync' OR (TG_OP = 'UPDATE' AND OLD.ended_at IS NOT NULL)
        OR NOT webhooks_want(NEW.org_id, NEW.repo_id, 'delivery.ended') THEN
        RETURN NULL;
    END IF;
    SELECT * INTO environment FROM environments e WHERE e.id = NEW.environment_id;
    PERFORM queue_webhook_deliveries(NEW.org_id, NEW.repo_id, 'delivery.ended',
        webhook_event(uuidv7(), 'delivery.ended', NEW.ended_at, environment.target_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('delivery', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'number', NEW.number, 'kind', NEW.kind, 'state', NEW.state,
            'sha', NEW.sha, 'environment', jsonb_build_object('id', NEW.environment_id, 'branch', environment.branch)))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_auto_merge_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT webhooks_want(NEW.org_id, NEW.subject_id, 'auto_merge.changed') THEN
        RETURN NULL;
    END IF;
    PERFORM queue_webhook_deliveries(NEW.org_id, NEW.subject_id, 'auto_merge.changed',
        webhook_event(NEW.id, 'auto_merge.changed', NEW.at, NEW.actor_id, NEW.org_id, NEW.subject_id)
        || jsonb_build_object('action', NEW.details -> 'action',
            'branch', jsonb_build_object('id', NEW.details -> 'branchID', 'name', NEW.details -> 'branch'),
            'autoMerge', jsonb_strip_nulls(jsonb_build_object(
                'holder', coalesce((SELECT jsonb_build_object('id', p.id, 'name', p.display_name) FROM principals p
                    WHERE p.id = (NEW.details ->> 'holder')::uuid), jsonb_build_object('id', NEW.details -> 'holder')),
                'method', nullif(NEW.details ->> 'method', ''), 'reason', NEW.details -> 'reason', 'head', NEW.details -> 'head',
                'message', NEW.details -> 'message'))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP FUNCTION record_event(uuid, uuid, text, jsonb);
DROP FUNCTION event_names_branch(jsonb, text);
DROP TABLE recent_events;
