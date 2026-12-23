-- Webhooks for events: an organization's or a repository's receivers, which Cobranch posts each event they name to, so
-- that a change in Cobranch starts an outside system, such as an agent, rather than that system asking again and again
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events"). The transaction
-- that records an event queues a delivery to each webhook that wants it, with the event as it was then, and the
-- controller posts the deliveries, signed, and tries each again for a day. webhooks.manage adds, changes and deletes
-- them.
-- +goose Up

-- A webhook: the receiver's HTTPS URL, the events it wants, whether it gets the event as JSON or wrapped as
-- {"text": ...}, the names of up to four headers it gets, whose values are sealed together for this row, and the
-- signing secret Cobranch generated for it, sealed too, which signs each post. repo_id is NULL for the organization's
-- own, which gets its repositories' events too. Its version is its ETag.
CREATE TABLE webhooks (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid REFERENCES repositories (id) ON DELETE CASCADE,
    url text NOT NULL CHECK (char_length(url) <= 2048),
    events text[] NOT NULL CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged', 'branch.status_changed',
        'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended']),
    body_format text NOT NULL DEFAULT 'event' CHECK (body_format IN ('event', 'text')),
    header_names text[] NOT NULL DEFAULT '{}' CHECK (cardinality(header_names) <= 4),
    sealed_headers bytea,
    sealed_signing_secret bytea NOT NULL,
    signing_secret_hint text NOT NULL,
    version bigint NOT NULL DEFAULT 1,
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((cardinality(header_names) = 0) = (sealed_headers IS NULL))
);
CREATE INDEX webhooks_organization ON webhooks (org_id, created_at, id);
CREATE INDEX webhooks_repository ON webhooks (repo_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON webhooks FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON webhooks
    FOR EACH ROW EXECUTE FUNCTION audit('sealed_headers', 'sealed_signing_secret');
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON webhooks
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

-- A delivery of one event to one webhook: the event as it was when it happened, a thin JSON object of its kind, its
-- time, who did it and the IDs and names of what it happened to, and how posting it went. A pending delivery is due
-- at due_at, and lease_until holds it for the controller's replica that posts it. It ends delivered once the receiver
-- answers 2xx, or failed when the receiver's address is one webhooks may not reach or a day of tries passed; then
-- ended_at is set. Cobranch writes them alone, so they aren't audited, and the controller deletes them after 30 days.
CREATE TABLE webhook_deliveries (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    webhook_id uuid NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    event_id uuid NOT NULL,
    event_kind text NOT NULL,
    event jsonb NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'delivered', 'failed')),
    queued_at timestamptz NOT NULL DEFAULT now(),
    due_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    attempt_count integer NOT NULL DEFAULT 0,
    attempted_at timestamptz,
    status_code integer,
    reason text NOT NULL DEFAULT '',
    ended_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    UNIQUE (webhook_id, event_id),
    CHECK ((state = 'pending') = (ended_at IS NULL))
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries (due_at) WHERE state = 'pending';
CREATE INDEX webhook_deliveries_webhook ON webhook_deliveries (webhook_id, queued_at DESC, id DESC);
CREATE INDEX webhook_deliveries_queued ON webhook_deliveries (queued_at);
CREATE TRIGGER bump_version BEFORE UPDATE ON webhook_deliveries FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON webhook_deliveries
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

-- +goose StatementBegin
-- webhooks_want reports whether any webhook of the organization wants events of kind from repository repo_id: one of
-- the organization's own, or one of that repository's. An event of no repository (NULL) reaches the organization's
-- alone.
CREATE FUNCTION webhooks_want(org_id uuid, repo_id uuid, kind text) RETURNS boolean LANGUAGE sql STABLE AS $$
SELECT EXISTS (SELECT 1 FROM webhooks w WHERE w.org_id = webhooks_want.org_id AND webhooks_want.kind = ANY (w.events)
    AND (w.repo_id IS NULL OR w.repo_id = webhooks_want.repo_id))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_webhook_deliveries queues event, an event of kind of repository repo_id (NULL for none) in the organization,
-- for each webhook that wants it, once each: the event's id names it.
CREATE FUNCTION queue_webhook_deliveries(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE sql AS $$
INSERT INTO webhook_deliveries (org_id, webhook_id, event_id, event_kind, event)
SELECT w.org_id, w.id, (queue_webhook_deliveries.event ->> 'id')::uuid, queue_webhook_deliveries.kind, queue_webhook_deliveries.event
FROM webhooks w
WHERE w.org_id = queue_webhook_deliveries.org_id AND queue_webhook_deliveries.kind = ANY (w.events)
  AND (w.repo_id IS NULL OR w.repo_id = queue_webhook_deliveries.repo_id)
ON CONFLICT (webhook_id, event_id) DO NOTHING
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- webhook_event is the part of an event every kind has: its ID, its kind and time, who did it, its organization and,
-- for an event of one (repo_id not NULL), its repository; the kind's own fields are added to it.
CREATE FUNCTION webhook_event(id uuid, kind text, at timestamptz, actor_id uuid, org_id uuid, repo_id uuid) RETURNS jsonb
LANGUAGE sql STABLE AS $$
SELECT jsonb_strip_nulls(jsonb_build_object(
    'id', webhook_event.id,
    'kind', webhook_event.kind,
    'at', to_char(webhook_event.at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
    'actor', coalesce((SELECT jsonb_build_object('id', p.id, 'name', p.display_name, 'kind', p.kind) FROM principals p WHERE p.id = webhook_event.actor_id),
        jsonb_build_object('id', webhook_event.actor_id)),
    'organization', (SELECT jsonb_build_object('id', o.id, 'slug', o.slug) FROM organizations o WHERE o.id = webhook_event.org_id),
    'repository', (SELECT jsonb_build_object('id', r.id, 'slug', r.slug) FROM repositories r WHERE r.id = webhook_event.repo_id)))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- webhook_issue is an issue as an event names it: its ID, its number, its identifier (its organization's key and its
-- number, such as ACME-42) and its title.
CREATE FUNCTION webhook_issue(id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
SELECT jsonb_build_object('id', i.id, 'number', i.number, 'identifier', o.issue_key || '-' || i.number, 'title', i.title)
FROM issues i JOIN organizations o ON o.id = i.org_id WHERE i.id = webhook_issue.id
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_event_webhooks queues the webhooks' deliveries of an event the events table records: a push, a review
-- submitted, a message posted in a branch's chat or an issue's (never a private conversation's), and an issue created,
-- changed, deleted, or linked to a branch or unlinked from one, which is issue.changed with its action.
CREATE FUNCTION queue_event_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked'))
    EXECUTE FUNCTION queue_event_webhooks();

-- +goose StatementBegin
-- queue_branch_webhooks queues the webhooks' deliveries of a branch's status changing, by Cobranch, and of its merge,
-- by whoever merged it. Neither is recorded as an event: each gets an ID of its own. Processing, which a push or a
-- running check sets while Cobranch works the status out, is none: the status it settles on is, even the one it had
-- before, whose previous status is then processing.
CREATE FUNCTION queue_branch_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER queue_webhooks AFTER UPDATE OF status ON branches FOR EACH ROW
    WHEN (NEW.status IS NOT NULL AND NEW.status <> 'processing' AND OLD.status IS DISTINCT FROM NEW.status) EXECUTE FUNCTION queue_branch_webhooks();

-- +goose StatementBegin
-- queue_run_webhooks queues the webhooks' deliveries of a run's end, whatever ended it, by its job.
CREATE FUNCTION queue_run_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER queue_webhooks AFTER INSERT OR UPDATE OF ended_at ON job_runs FOR EACH ROW EXECUTE FUNCTION queue_run_webhooks();

-- +goose StatementBegin
-- queue_delivery_webhooks queues the webhooks' deliveries of a delivery's end, by its environment's target, as the
-- repository's activity lists them: a resync, which a schedule or drift starts again and again, is none of them.
CREATE FUNCTION queue_delivery_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER queue_webhooks AFTER INSERT OR UPDATE OF ended_at ON deliveries FOR EACH ROW EXECUTE FUNCTION queue_delivery_webhooks();

-- webhooks.manage joins the built-in roles that manage a repository: Owner and Maintainer. Appended, never set, so
-- other slices' additions stay.
UPDATE roles SET permissions = permissions || '{webhooks.manage}'
WHERE id IN ('00000000-0000-7000-8000-000000000201', '00000000-0000-7000-8000-000000000303')
  AND NOT permissions @> '{webhooks.manage}';

SELECT isolate_organization('webhooks');
SELECT close_to_visitors('webhooks');
SELECT isolate_organization('webhook_deliveries');
SELECT close_to_visitors('webhook_deliveries');

-- +goose Down
-- Rolling back forgets every webhook, its deliveries and webhooks.manage in every role; the receivers keep what they
-- were posted.
DROP TRIGGER queue_webhooks ON deliveries;
DROP TRIGGER queue_webhooks ON job_runs;
DROP TRIGGER queue_webhooks ON branches;
DROP TRIGGER queue_webhooks ON events;
DROP FUNCTION queue_delivery_webhooks();
DROP FUNCTION queue_run_webhooks();
DROP FUNCTION queue_branch_webhooks();
DROP FUNCTION queue_event_webhooks();
DROP FUNCTION webhook_issue(uuid);
DROP FUNCTION webhook_event(uuid, text, timestamptz, uuid, uuid, uuid);
DROP FUNCTION queue_webhook_deliveries(uuid, uuid, text, jsonb);
DROP FUNCTION webhooks_want(uuid, uuid, text);
DROP TABLE webhook_deliveries;
DROP TABLE webhooks;
UPDATE roles SET permissions = array_remove(permissions, 'webhooks.manage');
