-- Issue statuses and estimates: an issue's state is now its status. Done splits in two: Merged, which is still open,
-- and Delivered, which closes the issue. Every Done issue becomes Delivered. An issue also has an estimate, a size
-- from XS to XL, or none
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Statuses").
--
-- A server of the release before this one names the old column, so its issue queries fail from this migration until
-- that server is replaced, as with 00079's renames. Rolling this release back needs this migration's Down first
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/architecture.mdx).
-- +goose Up

ALTER TABLE issues DROP CONSTRAINT issues_check, DROP CONSTRAINT issues_state_check;
ALTER TABLE issues RENAME COLUMN state TO status;
UPDATE issues SET status = 'delivered' WHERE status = 'done';
-- The update queues the issues' deferred trigger publication_changed. Fire it now, so the next ALTER may run.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE issues
    ADD CONSTRAINT issues_status_check CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'merged', 'delivered', 'canceled')),
    ADD CONSTRAINT issues_closed_check CHECK ((status IN ('delivered', 'canceled')) = (closed_at IS NOT NULL)),
    ADD COLUMN estimate text CHECK (estimate IN ('xs', 's', 'm', 'l', 'xl'));

-- The activity says the same. A change of the state becomes a change of the status, and Done in it becomes
-- Delivered.
UPDATE events e SET details = jsonb_set(e.details, '{changes}', (
    SELECT jsonb_agg(CASE WHEN c ->> 'field' = 'state' THEN c || '{"field": "status"}'
        || CASE WHEN c ->> 'from' = 'done' THEN '{"from": "delivered"}' ELSE '{}' END::jsonb
        || CASE WHEN c ->> 'to' = 'done' THEN '{"to": "delivered"}' ELSE '{}' END::jsonb
        ELSE c END ORDER BY x.n)
    FROM jsonb_array_elements(e.details -> 'changes') WITH ORDINALITY AS x (c, n)))
WHERE e.kind = 'issue.changed' AND e.details -> 'changes' @> '[{"field": "state"}]';

-- +goose Down
-- Rolling back forgets every estimate. A Delivered issue is Done again. A Merged issue goes back to In review, the
-- open state nearest to it. The activity says the same, but it keeps the changes of an estimate: the release before
-- this one words them as "changed its estimate".
UPDATE events e SET details = jsonb_set(e.details, '{changes}', (
    SELECT jsonb_agg(CASE WHEN c ->> 'field' = 'status' THEN c || '{"field": "state"}'
        || CASE c ->> 'from' WHEN 'delivered' THEN '{"from": "done"}' WHEN 'merged' THEN '{"from": "in_review"}' ELSE '{}' END::jsonb
        || CASE c ->> 'to' WHEN 'delivered' THEN '{"to": "done"}' WHEN 'merged' THEN '{"to": "in_review"}' ELSE '{}' END::jsonb
        ELSE c END ORDER BY x.n)
    FROM jsonb_array_elements(e.details -> 'changes') WITH ORDINALITY AS x (c, n)))
WHERE e.kind = 'issue.changed' AND e.details -> 'changes' @> '[{"field": "status"}]';
ALTER TABLE issues DROP COLUMN estimate, DROP CONSTRAINT issues_closed_check, DROP CONSTRAINT issues_status_check;
UPDATE issues SET status = CASE status WHEN 'delivered' THEN 'done' ELSE 'in_review' END WHERE status IN ('delivered', 'merged');
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE issues RENAME COLUMN status TO state;
ALTER TABLE issues
    ADD CONSTRAINT issues_state_check CHECK (state IN ('backlog', 'todo', 'in_progress', 'in_review', 'done', 'canceled')),
    ADD CONSTRAINT issues_check CHECK ((state IN ('done', 'canceled')) = (closed_at IS NOT NULL));
