-- +goose Up
-- A start the controller tried and failed is kept on what it was starting, a queued run, a queued delivery or a
-- waiting root of a delivery, rather than only logged: when it first failed, how often since, the error itself, which
-- operators read, and when it had failed long enough to be stalled, which events run.stalled and delivery.stalled then
-- say, once, and say again as resumed once it starts. Members read its reason, which names the step in Cobranch's
-- words (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "A start that fails").
ALTER TABLE job_runs ADD COLUMN start_failed_at timestamptz,
    ADD COLUMN start_attempt_count integer NOT NULL DEFAULT 0,
    ADD COLUMN start_error text NOT NULL DEFAULT '',
    ADD COLUMN start_stalled_at timestamptz;
ALTER TABLE deliveries ADD COLUMN start_failed_at timestamptz,
    ADD COLUMN start_attempt_count integer NOT NULL DEFAULT 0,
    ADD COLUMN start_error text NOT NULL DEFAULT '',
    ADD COLUMN start_stalled_at timestamptz;
-- A root has no claim of its own to put off, so it keeps when it is tried again.
ALTER TABLE delivery_roots ADD COLUMN start_failed_at timestamptz,
    ADD COLUMN start_attempt_count integer NOT NULL DEFAULT 0,
    ADD COLUMN start_error text NOT NULL DEFAULT '',
    ADD COLUMN start_stalled_at timestamptz,
    ADD COLUMN start_retry_at timestamptz;
-- Those that can't start, which operators list: few.
CREATE INDEX job_runs_start_failed ON job_runs (id) WHERE start_failed_at IS NOT NULL;
CREATE INDEX deliveries_start_failed ON deliveries (id) WHERE start_failed_at IS NOT NULL;
CREATE INDEX delivery_roots_start_failed ON delivery_roots (id) WHERE start_failed_at IS NOT NULL;

-- +goose StatementBegin
-- forget_start_problem forgets a run's or a delivery's failed start once it is no longer queued, whatever moved it on:
-- it started, ended or was cancelled.
CREATE FUNCTION forget_start_problem() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.start_failed_at := NULL;
    NEW.start_attempt_count := 0;
    NEW.start_error := '';
    NEW.start_stalled_at := NULL;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON job_runs FOR EACH ROW
    WHEN (OLD.state = 'queued' AND NEW.state <> 'queued' AND OLD.start_failed_at IS NOT NULL) EXECUTE FUNCTION forget_start_problem();
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON deliveries FOR EACH ROW
    WHEN (OLD.state = 'queued' AND NEW.state <> 'queued' AND OLD.start_failed_at IS NOT NULL) EXECUTE FUNCTION forget_start_problem();

-- +goose StatementBegin
-- forget_roots_start_problems forgets the failed starts of an ended delivery's roots: a root that still waited when its
-- delivery failed, was cancelled or was superseded is never started, so nothing else would forget its.
CREATE FUNCTION forget_roots_start_problems() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE delivery_roots SET start_failed_at = NULL, start_attempt_count = 0, start_error = '', start_stalled_at = NULL, start_retry_at = NULL
    WHERE delivery_id = NEW.id AND start_failed_at IS NOT NULL;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER forget_roots_start_problems AFTER UPDATE ON deliveries FOR EACH ROW
    WHEN (OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL) EXECUTE FUNCTION forget_roots_start_problems();

-- +goose StatementBegin
-- record_run_stall records event run.stalled, by the run's job: stalled as its start has failed long enough, and
-- resumed once it no longer fails while the run goes on. One that ends says so with run.ended alone.
CREATE FUNCTION record_run_stall() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.start_stalled_at IS NULL AND NEW.ended_at IS NOT NULL THEN
        RETURN NULL;
    END IF;
    PERFORM record_event(NEW.org_id, NEW.repo_id, 'run.stalled',
        webhook_event(uuidv7(), 'run.stalled', now(), NEW.job_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('action', CASE WHEN NEW.start_stalled_at IS NULL THEN 'resumed' ELSE 'stalled' END,
            'run', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'number', NEW.number, 'state', NEW.state, 'sha', NEW.sha, 'ref', NEW.ref,
                'reason', nullif(NEW.reason, ''),
                'job', (SELECT jsonb_build_object('id', j.principal_id, 'name', j.name) FROM jobs j WHERE j.principal_id = NEW.job_id)))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER record_stall AFTER UPDATE ON job_runs FOR EACH ROW
    WHEN ((OLD.start_stalled_at IS NULL) <> (NEW.start_stalled_at IS NULL)) EXECUTE FUNCTION record_run_stall();

-- +goose StatementBegin
-- record_delivery_stall records event delivery.stalled, by the delivery's environment's target, for a delivery
-- (root_name NULL) or one of its roots: stalled as its start has failed long enough, and resumed once it no longer
-- fails while the delivery goes on. A resync, which a schedule or drift starts again and again, says neither, as it
-- says no end. A delivery of main's commit names the branches whose merges it carries, as its end does
-- (queue_delivery_webhooks), so whoever follows one of them learns that its delivery waits.
CREATE FUNCTION record_delivery_stall(d deliveries, root_name text, reason text, stalled boolean) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    environment environments;
    merged_branches jsonb;
BEGIN
    IF d.kind = 'resync' OR (NOT stalled AND d.ended_at IS NOT NULL) THEN
        RETURN;
    END IF;
    SELECT * INTO environment FROM environments e WHERE e.id = d.environment_id;
    IF d.kind = 'deliver' AND environment.branch = 'main' THEN
        merged_branches := nullif(delivered_branches(d.repo_id, d.sha, (SELECT p.sha FROM deliveries p
            WHERE p.environment_id = d.environment_id AND p.kind = 'deliver' AND p.state = 'succeeded'
              AND p.number < d.number AND (d.dry_run OR NOT p.dry_run)
            ORDER BY p.number DESC LIMIT 1)), '[]'::jsonb);
    END IF;
    PERFORM record_event(d.org_id, d.repo_id, 'delivery.stalled',
        webhook_event(uuidv7(), 'delivery.stalled', now(), environment.target_id, d.org_id, d.repo_id)
        || jsonb_build_object('action', CASE WHEN stalled THEN 'stalled' ELSE 'resumed' END,
            'delivery', jsonb_strip_nulls(jsonb_build_object('id', d.id, 'number', d.number, 'kind', d.kind, 'state', d.state, 'sha', d.sha,
                'dryRun', nullif(d.dry_run, false), 'root', root_name, 'reason', nullif(reason, ''),
                'environment', jsonb_build_object('id', d.environment_id, 'branch', environment.branch), 'branches', merged_branches))));
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION record_delivery_stalls() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM record_delivery_stall(NEW, NULL, NEW.reason, NEW.start_stalled_at IS NOT NULL);
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER record_stall AFTER UPDATE ON deliveries FOR EACH ROW
    WHEN ((OLD.start_stalled_at IS NULL) <> (NEW.start_stalled_at IS NULL)) EXECUTE FUNCTION record_delivery_stalls();

-- +goose StatementBegin
-- A root that ends says nothing: its delivery's end does.
CREATE FUNCTION record_delivery_root_stalls() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.start_stalled_at IS NULL AND NEW.ended_at IS NOT NULL THEN
        RETURN NULL;
    END IF;
    PERFORM record_delivery_stall(d, NEW.name, NEW.reason, NEW.start_stalled_at IS NOT NULL) FROM deliveries d WHERE d.id = NEW.delivery_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER record_stall AFTER UPDATE ON delivery_roots FOR EACH ROW
    WHEN ((OLD.start_stalled_at IS NULL) <> (NEW.start_stalled_at IS NULL)) EXECUTE FUNCTION record_delivery_root_stalls();

ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended', 'auto_merge.changed',
    'run.stalled', 'delivery.stalled']);

-- +goose Down
-- Rolling back forgets every failed start: a run or a delivery the controller can't start waits again without saying
-- so. Webhooks stop wanting run.stalled and delivery.stalled, and one that wanted nothing else goes, with its
-- deliveries.
DELETE FROM webhooks WHERE events <@ ARRAY['run.stalled', 'delivery.stalled'];
UPDATE webhooks SET events = array_remove(array_remove(events, 'run.stalled'), 'delivery.stalled')
WHERE events && ARRAY['run.stalled', 'delivery.stalled'];
ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended', 'auto_merge.changed']);
DROP TRIGGER record_stall ON delivery_roots;
DROP TRIGGER record_stall ON deliveries;
DROP TRIGGER record_stall ON job_runs;
DROP FUNCTION record_delivery_root_stalls();
DROP FUNCTION record_delivery_stalls();
DROP FUNCTION record_delivery_stall(deliveries, text, text, boolean);
DROP FUNCTION record_run_stall();
DROP TRIGGER forget_roots_start_problems ON deliveries;
DROP FUNCTION forget_roots_start_problems();
DROP TRIGGER forget_start_problem ON deliveries;
DROP TRIGGER forget_start_problem ON job_runs;
DROP FUNCTION forget_start_problem();
DROP INDEX delivery_roots_start_failed;
DROP INDEX deliveries_start_failed;
DROP INDEX job_runs_start_failed;
ALTER TABLE delivery_roots DROP COLUMN start_retry_at, DROP COLUMN start_stalled_at, DROP COLUMN start_error,
    DROP COLUMN start_attempt_count, DROP COLUMN start_failed_at;
ALTER TABLE deliveries DROP COLUMN start_stalled_at, DROP COLUMN start_error, DROP COLUMN start_attempt_count, DROP COLUMN start_failed_at;
ALTER TABLE job_runs DROP COLUMN start_stalled_at, DROP COLUMN start_error, DROP COLUMN start_attempt_count, DROP COLUMN start_failed_at;
