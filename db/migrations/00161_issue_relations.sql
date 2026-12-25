-- Issue relations: an issue relates to other issues of its organization. It is related to one, blocks one or
-- duplicates one. A relation is one row, and each side names it its own way: the other side of blocks is blocked by,
-- and of duplicates, duplicated by. An issue that duplicates another has status Duplicate, which closes it
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Relations").
-- +goose Up

ALTER TABLE issues DROP CONSTRAINT issues_status_check, DROP CONSTRAINT issues_closed_check,
    ADD CONSTRAINT issues_status_check CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled', 'duplicate')),
    ADD CONSTRAINT issues_closed_check CHECK ((status IN ('delivered', 'canceled', 'duplicate')) = (closed_at IS NOT NULL));

-- A relation from one issue to another of its organization. Two issues have one relation at most, whichever way it
-- points: the unique index on the pair holds it. An issue duplicates one issue at most. Deleting either issue deletes
-- the row.
CREATE TABLE issue_relations (
    from_issue_id uuid NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    to_issue_id uuid NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('related', 'blocks', 'duplicates')),
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (from_issue_id, to_issue_id),
    CHECK (from_issue_id <> to_issue_id)
);
CREATE UNIQUE INDEX issue_relations_pair ON issue_relations (least(from_issue_id, to_issue_id), greatest(from_issue_id, to_issue_id));
CREATE UNIQUE INDEX issue_relations_original ON issue_relations (from_issue_id) WHERE kind = 'duplicates';
CREATE INDEX issue_relations_to ON issue_relations (to_issue_id);

CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON issue_relations FOR EACH ROW EXECUTE FUNCTION audit();
-- The issue's page and the lists follow its relations, and a blocker that closes or opens again changes the Blocked
-- mark of the issues it blocks.
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON issue_relations
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('issue_relations');
-- A visitor reads a relation only when they read both of its issues.
SELECT open_to_visitors('issue_relations',
    'org_id = (SELECT current_org()) AND from_issue_id IN (SELECT id FROM issues) AND to_issue_id IN (SELECT id FROM issues)');

-- Adding and removing a relation are issue.changed for webhooks, with actions relation_added and relation_removed.
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked',
        'issue.relation_added', 'issue.relation_removed'))
    EXECUTE FUNCTION queue_event_webhooks();

-- +goose Down
-- Rolling back forgets every relation, and the issues' activity forgets their events: the audit log keeps them. A
-- Duplicate issue becomes Canceled, the closed status nearest to it, and its activity says the same.
DROP TRIGGER queue_webhooks ON events;
CREATE TRIGGER queue_webhooks AFTER INSERT ON events FOR EACH ROW
    WHEN (NEW.org_id IS NOT NULL AND NEW.kind IN ('repo.pushed', 'review.submitted', 'chat.message.posted', 'chat.thread.started',
        'issue.created', 'issue.changed', 'issue.deleted', 'issue.branch_linked', 'issue.branch_unlinked'))
    EXECUTE FUNCTION queue_event_webhooks();
DELETE FROM events WHERE kind IN ('issue.relation_added', 'issue.relation_removed');
UPDATE events e SET details = jsonb_set(e.details, '{changes}', (
    SELECT jsonb_agg(CASE WHEN c ->> 'field' = 'status' THEN c
        || CASE WHEN c ->> 'from' = 'duplicate' THEN '{"from": "canceled"}' ELSE '{}' END::jsonb
        || CASE WHEN c ->> 'to' = 'duplicate' THEN '{"to": "canceled"}' ELSE '{}' END::jsonb
        ELSE c END ORDER BY x.n)
    FROM jsonb_array_elements(e.details -> 'changes') WITH ORDINALITY AS x (c, n)))
WHERE e.kind = 'issue.changed' AND e.details -> 'changes' @> '[{"field": "status"}]';
DROP TABLE issue_relations;
UPDATE issues SET status = 'canceled' WHERE status = 'duplicate';
-- The update queues the issues' deferred trigger publication_changed. Fire it now, so the next ALTER may run.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE issues DROP CONSTRAINT issues_status_check, DROP CONSTRAINT issues_closed_check,
    ADD CONSTRAINT issues_status_check CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled')),
    ADD CONSTRAINT issues_closed_check CHECK ((status IN ('delivered', 'canceled')) = (closed_at IS NOT NULL));
