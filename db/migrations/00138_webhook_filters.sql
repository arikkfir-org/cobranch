-- Webhooks that watch some branches and issues: a webhook may list branch names and issue numbers, and then it gets
-- only the events that concern one of them, so a receiver that follows a few branches isn't posted every event of its
-- organization (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events").
-- A webhook with neither list gets every event of its kinds, as before.
-- +goose Up

-- The branches a webhook watches, by name, and the issues it watches, by number. An organization's webhook matches a
-- name in each of its repositories. Both empty means it watches everything.
ALTER TABLE webhooks
    ADD COLUMN branches text[] NOT NULL DEFAULT '{}' CHECK (cardinality(branches) <= 100),
    ADD COLUMN issues integer[] NOT NULL DEFAULT '{}' CHECK (cardinality(issues) <= 100);

-- +goose StatementBegin
-- event_is_merge_of reports whether event is a run on main, or a delivery of main, of the commit that merged one of the
-- branches into main. That commit is the branch's merged head itself, after a fast-forward, or a merge commit that has
-- the merged head as a later parent. A merge commit's first parent is main as it was, which an earlier merge may have
-- made, so it doesn't count.
CREATE FUNCTION event_is_merge_of(event jsonb, branches text[]) RETURNS boolean LANGUAGE sql STABLE AS $$
SELECT coalesce(event_is_merge_of.event -> 'run' ->> 'ref' = 'refs/heads/main'
    OR event_is_merge_of.event -> 'delivery' -> 'environment' ->> 'branch' = 'main', false)
    AND EXISTS (SELECT 1 FROM branches b
        CROSS JOIN LATERAL (SELECT coalesce(event_is_merge_of.event -> 'run' ->> 'sha', event_is_merge_of.event -> 'delivery' ->> 'sha') AS sha) e
        LEFT JOIN commits c ON c.repo_id = b.repo_id AND c.sha = e.sha
        WHERE b.repo_id = (event_is_merge_of.event -> 'repository' ->> 'id')::uuid AND b.name = ANY (event_is_merge_of.branches)
          AND (b.merged_head = e.sha OR b.merged_head = ANY (c.parents[2:])))
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- event_concerns reports whether event, as webhooks send it, concerns one of the branches, by name, or one of the
-- issues, by number. An event concerns a branch when event_names_branch says so: a push that moved it, a branch event,
-- a review of its head, a message in its chat, a run on it, or a delivery of it. It also concerns a branch when it is
-- main's run or delivery of the commit that merged that branch (event_is_merge_of). The event of a push lists at most
-- 50 refs. So a push with more refs is checked against all of them, which its row in events keeps. An event concerns
-- an issue when it carries that issue: an issue's change, or a message in its chat.
CREATE FUNCTION event_concerns(event jsonb, branches text[], issues integer[]) RETURNS boolean LANGUAGE sql STABLE AS $$
SELECT EXISTS (SELECT 1 FROM unnest(event_concerns.branches) AS b (name) WHERE event_names_branch(event_concerns.event, b.name))
    OR coalesce((event_concerns.event -> 'issue' ->> 'number')::integer = ANY (event_concerns.issues), false)
    OR event_is_merge_of(event_concerns.event, event_concerns.branches)
    OR coalesce((event_concerns.event -> 'push' ->> 'refCount')::integer > jsonb_array_length(event_concerns.event -> 'push' -> 'refs')
        AND EXISTS (SELECT 1 FROM events e, unnest(event_concerns.branches) AS b (name)
            WHERE e.id = (event_concerns.event ->> 'id')::uuid
              AND e.details -> 'refs' @> jsonb_build_array(jsonb_build_object('name', 'refs/heads/' || b.name))), false)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_webhook_deliveries queues event, an event of kind of repository repo_id (NULL for none) in the organization,
-- for each webhook that wants it, once each: the event's id names it. A webhook that watches branches or issues wants
-- only the events that concern one of them.
CREATE OR REPLACE FUNCTION queue_webhook_deliveries(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE sql AS $$
INSERT INTO webhook_deliveries (org_id, webhook_id, event_id, event_kind, event)
SELECT w.org_id, w.id, (queue_webhook_deliveries.event ->> 'id')::uuid, queue_webhook_deliveries.kind, queue_webhook_deliveries.event
FROM webhooks w
WHERE w.org_id = queue_webhook_deliveries.org_id AND queue_webhook_deliveries.kind = ANY (w.events)
  AND (w.repo_id IS NULL OR w.repo_id = queue_webhook_deliveries.repo_id)
  AND (cardinality(w.branches) = 0 AND cardinality(w.issues) = 0 OR event_concerns(queue_webhook_deliveries.event, w.branches, w.issues))
ON CONFLICT (webhook_id, event_id) DO NOTHING
$$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back forgets which branches and issues each webhook watches: every webhook gets every event of its kinds.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_webhook_deliveries(org_id uuid, repo_id uuid, kind text, event jsonb) RETURNS void LANGUAGE sql AS $$
INSERT INTO webhook_deliveries (org_id, webhook_id, event_id, event_kind, event)
SELECT w.org_id, w.id, (queue_webhook_deliveries.event ->> 'id')::uuid, queue_webhook_deliveries.kind, queue_webhook_deliveries.event
FROM webhooks w
WHERE w.org_id = queue_webhook_deliveries.org_id AND queue_webhook_deliveries.kind = ANY (w.events)
  AND (w.repo_id IS NULL OR w.repo_id = queue_webhook_deliveries.repo_id)
ON CONFLICT (webhook_id, event_id) DO NOTHING
$$;
-- +goose StatementEnd

DROP FUNCTION event_concerns(jsonb, text[], integer[]);
DROP FUNCTION event_is_merge_of(jsonb, text[]);
ALTER TABLE webhooks DROP COLUMN issues, DROP COLUMN branches;
