-- Auto-merge: someone who may merge a branch asks Cobranch ahead to merge it for them the moment it is Ready, and the
-- Git server merges it then, as their own Merge would
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.mdx). The transaction that makes
-- a branch Ready queues its merge at that head and notifies; a Git server claims it, checks again that its holder may
-- merge and that the branch is still Ready there, and builds the merge.
-- +goose Up

-- Every auto-merge's version, on turning it on and on each change, from one sequence: one turned off and on again never
-- repeats a version, so an ETag read before never matches the new one.
CREATE SEQUENCE auto_merge_versions;

-- A branch's auto-merge while it is on: its holder, who turned it on and whose merge it makes, by method, NULL for the
-- base's at that moment; since when (created_at, again when another takes it over). queued_head is the Ready head the
-- Git server is to merge, NULL while it waits; claimed_until holds it for the Git server's replica that builds the
-- merge, until then. The row goes when the auto-merge goes off, which branches.auto_merge_ended says why, even when its
-- holder is deleted (end_auto_merges_of).
CREATE TABLE auto_merges (
    branch_id uuid PRIMARY KEY REFERENCES branches (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    principal_id uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    method text CHECK (method IN ('merge', 'fast_forward')),
    queued_head text,
    claimed_until timestamptz,
    version bigint NOT NULL DEFAULT nextval('auto_merge_versions'),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (claimed_until IS NULL OR queued_head IS NOT NULL)
);
ALTER SEQUENCE auto_merge_versions OWNED BY auto_merges.version;
CREATE INDEX auto_merges_queued ON auto_merges (claimed_until NULLS FIRST) WHERE queued_head IS NOT NULL;
CREATE INDEX auto_merges_principal ON auto_merges (principal_id);
CREATE INDEX auto_merges_repository ON auto_merges (repo_id);

-- Who holds it and how it merges are what a person changes, and audited; the queue's churn, Cobranch's alone, isn't.
CREATE TRIGGER audit AFTER INSERT OR UPDATE OF principal_id, method OR DELETE ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OF principal_id, method OR DELETE ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

SELECT isolate_organization('auto_merges');
SELECT close_to_visitors('auto_merges');

-- Why and when a branch's auto-merge last went off, and who or what stopped it: {reason, at, by, head, message}, NULL
-- until it first goes off, and again once it is turned on. A visitor never reads it, as they read no auto-merge.
ALTER TABLE branches ADD COLUMN auto_merge_ended jsonb;

-- +goose StatementBegin
-- end_auto_merges_of ends the auto-merges a principal holds before it is deleted, such as an API key or an agent, rather
-- than let them go with it unsaid: each goes off as holder_cannot_merge, which its branch says, with event
-- auto_merge.changed by whoever deletes it, or by Cobranch.
CREATE FUNCTION end_auto_merges_of() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    actor uuid := coalesce(nullif(current_setting('cobranch.principal_id', true), '')::uuid, '00000000-0000-7000-8000-000000000002');
    message text := OLD.display_name || ' is gone';
    ended record;
BEGIN
    IF actor = OLD.id THEN
        actor := '00000000-0000-7000-8000-000000000002';
    END IF;
    -- The branches first, in the order a push locks them, then their auto-merges, as every other change of them does.
    PERFORM 1 FROM branches b WHERE b.id IN (SELECT a.branch_id FROM auto_merges a WHERE a.principal_id = OLD.id) ORDER BY b.id
        FOR UPDATE OF b;
    FOR ended IN DELETE FROM auto_merges a WHERE a.principal_id = OLD.id RETURNING a.branch_id, a.method LOOP
        WITH b AS (
            UPDATE branches b SET auto_merge_ended = jsonb_build_object('reason', 'holder_cannot_merge', 'at', now(), 'head', b.head,
                'message', message)
            WHERE b.id = ended.branch_id
            RETURNING b.id, b.name, b.head, b.org_id, b.repo_id)
        INSERT INTO events (actor_id, kind, subject_id, details, org_id)
        SELECT actor, 'auto_merge.changed', b.repo_id, jsonb_strip_nulls(jsonb_build_object('branch', b.name, 'branchID', b.id,
            'action', 'off', 'holder', OLD.id, 'method', ended.method, 'reason', 'holder_cannot_merge', 'head', b.head, 'message', message)),
            b.org_id
        FROM b;
    END LOOP;
    RETURN OLD;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER end_auto_merges BEFORE DELETE ON principals FOR EACH ROW EXECUTE FUNCTION end_auto_merges_of();

-- Webhooks may want auto_merge.changed: a branch's auto-merge turned on, taken over or off.
ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended', 'auto_merge.changed']);

-- +goose StatementBegin
-- queue_auto_merge_webhooks queues the webhooks' deliveries of event auto_merge.changed: what happened to the auto-merge
-- (on, taken_over or off), its branch, and its holder, its method (none for the base's) and, once off, why, at which
-- head and with what message.
CREATE FUNCTION queue_auto_merge_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE TRIGGER queue_auto_merge_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind = 'auto_merge.changed') EXECUTE FUNCTION queue_auto_merge_webhooks();

-- +goose Down
-- Rolling back forgets every auto-merge, on or ended; the audit log keeps who turned them on and off. Webhooks stop
-- wanting auto_merge.changed, and one that wanted nothing else goes, with its deliveries.
DROP TRIGGER queue_auto_merge_webhooks ON events;
DROP TRIGGER end_auto_merges ON principals;
DROP FUNCTION end_auto_merges_of();
DROP FUNCTION queue_auto_merge_webhooks();
DELETE FROM webhooks WHERE events = '{auto_merge.changed}';
UPDATE webhooks SET events = array_remove(events, 'auto_merge.changed') WHERE 'auto_merge.changed' = ANY (events);
ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended']);
ALTER TABLE branches DROP COLUMN auto_merge_ended;
DROP TABLE auto_merges;
