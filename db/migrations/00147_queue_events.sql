-- +goose Up
-- A branch that joins the merge queue, or leaves it with its auto-merge still on, says so: event auto_merge.changed
-- gets actions queued and unqueued, so whoever follows the branch hears it without asking
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.md, "APIs").

-- +goose StatementBegin
-- stamp_queued_at sets when an auto-merge's merge was queued: the moment it is queued at a head it wasn't queued at,
-- and NULL once it isn't queued. It queues one branch of a repository at a time, holding the others until its
-- transaction ends, and stamps the clock's time rather than the transaction's, so the queue's order is the order the
-- branches joined in and each sees those before it when it counts its place.
CREATE OR REPLACE FUNCTION stamp_queued_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.queued_head IS NULL THEN
        NEW.queued_at := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.queued_head IS DISTINCT FROM NEW.queued_head THEN
        PERFORM pg_advisory_xact_lock(hashtext('merge_queue'), hashtext(NEW.repo_id::text));
        NEW.queued_at := clock_timestamp();
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- record_queue_changes records event auto_merge.changed, by Cobranch, when an auto-merge's merge is queued at a head
-- (queued, with the head and the branch's place in its repository's queue) or dropped while the auto-merge stays on
-- (unqueued, with the head it was queued at). An auto-merge that goes off says so itself, with why.
CREATE FUNCTION record_queue_changes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    details jsonb;
BEGIN
    IF NEW.queued_head IS NOT DISTINCT FROM (CASE WHEN TG_OP = 'UPDATE' THEN OLD.queued_head END) THEN
        RETURN NULL;
    END IF;
    IF NEW.queued_head IS NULL THEN
        details := jsonb_build_object('action', 'unqueued', 'head', OLD.queued_head);
    ELSE
        details := jsonb_build_object('action', 'queued', 'head', NEW.queued_head, 'position',
            (SELECT count(*) FROM auto_merges a WHERE a.repo_id = NEW.repo_id AND a.queued_head IS NOT NULL
                AND (a.queued_at, a.branch_id) <= (NEW.queued_at, NEW.branch_id)));
    END IF;
    INSERT INTO events (actor_id, kind, subject_id, org_id, details)
    VALUES ('00000000-0000-7000-8000-000000000002', 'auto_merge.changed', NEW.repo_id, NEW.org_id, details || jsonb_strip_nulls(
        jsonb_build_object('branch', (SELECT b.name FROM branches b WHERE b.id = NEW.branch_id), 'branchID', NEW.branch_id,
            'holder', NEW.principal_id, 'method', NEW.method)));
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER record_queue_changes AFTER INSERT OR UPDATE OF queued_head ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION record_queue_changes();

-- +goose StatementBegin
-- queue_auto_merge_webhooks records event auto_merge.changed, and queues the webhooks' deliveries of it: what happened
-- to the auto-merge (on, taken_over, queued, unqueued or off), its branch, and its holder, its method (none for the
-- base's), the head and place it is queued at and, once off, why, at which head and with what message.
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
                'position', NEW.details -> 'position', 'message', NEW.details -> 'message'))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER record_queue_changes ON auto_merges;
DROP FUNCTION record_queue_changes();
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stamp_queued_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.queued_head IS NULL THEN
        NEW.queued_at := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.queued_head IS DISTINCT FROM NEW.queued_head THEN
        NEW.queued_at := now();
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
-- +goose StatementBegin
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
