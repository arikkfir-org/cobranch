-- +goose Up
-- A task's newest pod that the cluster took and hasn't started is kept on its pod's row, as a running run's is on the
-- run (00152): since when it waits, what its members read, the cluster's message, which operators read, when the task's
-- timeout fails it if it still waits, and when it had waited long enough to be stalled, which event task.stalled then
-- says (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "A pod the cluster doesn't
-- start").
ALTER TABLE agent_task_pods ADD COLUMN wait_since timestamptz,
    ADD COLUMN wait_reason text NOT NULL DEFAULT '',
    ADD COLUMN wait_error text NOT NULL DEFAULT '',
    ADD COLUMN wait_fails_at timestamptz,
    ADD COLUMN wait_stalled_at timestamptz;
-- Those that wait, which operators list: few.
CREATE INDEX agent_task_pods_waiting ON agent_task_pods (task_id) WHERE wait_since IS NOT NULL;

-- The task's stream sends the task again when what its pod waits for changes.
CREATE TRIGGER notify_changes AFTER UPDATE ON agent_task_pods FOR EACH ROW
    WHEN (OLD.wait_reason <> NEW.wait_reason OR (OLD.wait_stalled_at IS NULL) <> (NEW.wait_stalled_at IS NULL))
    EXECUTE FUNCTION notify_changes('task_id');

-- +goose StatementBegin
-- record_task_stall records event task.stalled, by the task's agent: stalled as its pod has waited long enough, and
-- resumed once it no longer waits while the task goes on. Only a task that works in a repository says it, and never a
-- private one: those show only to their assigner and the organization's admins, and events to the repository's readers.
-- It names the task by its number, never its kind, which a kind's guard may keep from a reader (an issue's task).
CREATE FUNCTION record_task_stall() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    t agent_tasks;
BEGIN
    SELECT * INTO t FROM agent_tasks WHERE id = NEW.task_id;
    IF t.repo_id IS NULL OR t.private OR t.ended_at IS NOT NULL THEN
        RETURN NULL;
    END IF;
    PERFORM record_event(t.org_id, t.repo_id, 'task.stalled',
        webhook_event(uuidv7(), 'task.stalled', now(), t.agent_id, t.org_id, t.repo_id)
        || jsonb_build_object('action', CASE WHEN NEW.wait_stalled_at IS NULL THEN 'resumed' ELSE 'stalled' END,
            'task', jsonb_strip_nulls(jsonb_build_object('id', t.id, 'number', t.number, 'state', t.state,
                'reason', nullif(NEW.wait_reason, ''))))
        || coalesce((SELECT jsonb_build_object('branch', jsonb_build_object('id', b.id, 'name', b.name)) FROM branches b WHERE b.id = t.branch_id), '{}'));
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER record_stall AFTER UPDATE ON agent_task_pods FOR EACH ROW
    WHEN ((OLD.wait_stalled_at IS NULL) <> (NEW.wait_stalled_at IS NULL)) EXECUTE FUNCTION record_task_stall();

-- +goose StatementBegin
-- forget_task_pod_wait forgets what an ended task's pod waited for, which its end alone says, as 00152 does a run's.
CREATE FUNCTION forget_task_pod_wait() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE agent_task_pods SET wait_since = NULL, wait_reason = '', wait_error = '', wait_fails_at = NULL, wait_stalled_at = NULL
    WHERE task_id = NEW.id AND wait_since IS NOT NULL;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER forget_pod_wait AFTER UPDATE OF ended_at ON agent_tasks FOR EACH ROW
    WHEN (OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL) EXECUTE FUNCTION forget_task_pod_wait();

ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended', 'auto_merge.changed',
    'run.stalled', 'delivery.stalled', 'task.stalled']);

-- +goose Down
-- Rolling back forgets what every task's pod waits for. Webhooks stop wanting task.stalled, and one that wanted
-- nothing else goes, with its deliveries.
DELETE FROM webhooks WHERE events <@ ARRAY['task.stalled'];
UPDATE webhooks SET events = array_remove(events, 'task.stalled') WHERE 'task.stalled' = ANY (events);
ALTER TABLE webhooks DROP CONSTRAINT webhooks_events_check;
ALTER TABLE webhooks ADD CONSTRAINT webhooks_events_check CHECK (cardinality(events) > 0 AND events <@ ARRAY['push', 'branch.merged',
    'branch.status_changed', 'review.submitted', 'message.posted', 'issue.changed', 'run.ended', 'delivery.ended', 'auto_merge.changed',
    'run.stalled', 'delivery.stalled']);
DROP TRIGGER forget_pod_wait ON agent_tasks;
DROP FUNCTION forget_task_pod_wait();
DROP TRIGGER record_stall ON agent_task_pods;
DROP FUNCTION record_task_stall();
DROP TRIGGER notify_changes ON agent_task_pods;
DROP INDEX agent_task_pods_waiting;
ALTER TABLE agent_task_pods DROP COLUMN wait_stalled_at, DROP COLUMN wait_fails_at, DROP COLUMN wait_error, DROP COLUMN wait_reason,
    DROP COLUMN wait_since;
