-- The branches a delivery of main carries: a delivery's event names the branches whose merges it delivers, so whoever
-- follows a branch learns when its merge is delivered, and how the delivery ended, without knowing which commit of
-- main carries it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events").
-- A delivery that ran dry says so too, since it applied nothing.
-- +goose Up

-- A branch's merge is found by the head merged, among the commits a delivery carries.
CREATE INDEX branches_merged_head ON branches (repo_id, merged_head) WHERE merged_head IS NOT NULL;

-- +goose StatementBegin
-- delivered_branches are the branches whose merges into main a delivery of commit sha carries, as an event names
-- them: each with its ID, its name and the head merged, the 50 merged last at most, in the order they merged. The
-- delivery carries main's commits from sha back to previous_sha, the commit of the environment's delivery that last
-- succeeded, which it doesn't carry: sha and its first parents, 200 of them at most. With no previous_sha, or one that
-- isn't among them (main was delivered behind it, or more than 200 commits ago), it carries sha alone. A commit
-- carries the merge of a branch when it is the head merged, after a fast-forward, or a merge commit that has the head
-- merged as a later parent.
CREATE FUNCTION delivered_branches(repo_id uuid, sha text, previous_sha text) RETURNS jsonb LANGUAGE sql STABLE AS $$
WITH RECURSIVE chain (sha, parents, depth) AS (
    SELECT c.sha, c.parents, 1 FROM commits c
    WHERE c.repo_id = delivered_branches.repo_id AND c.sha = delivered_branches.sha
    UNION ALL
    SELECT c.sha, c.parents, chain.depth + 1 FROM chain
    JOIN commits c ON c.repo_id = delivered_branches.repo_id AND c.sha = chain.parents[1]
    WHERE chain.depth <= 200 AND chain.sha IS DISTINCT FROM delivered_branches.previous_sha
), carried AS (
    SELECT chain.sha, chain.parents FROM chain
    WHERE chain.sha IS DISTINCT FROM delivered_branches.previous_sha
      AND (chain.depth = 1 OR EXISTS (SELECT 1 FROM chain previous WHERE previous.sha = delivered_branches.previous_sha))
), merged AS (
    SELECT b.id, b.name, b.merged_head, b.merged_at FROM branches b
    WHERE b.repo_id = delivered_branches.repo_id AND b.merged_head IS NOT NULL
      AND EXISTS (SELECT 1 FROM carried WHERE b.merged_head = carried.sha OR b.merged_head = ANY (carried.parents[2:]))
    ORDER BY b.merged_at DESC, b.id DESC
    LIMIT 50
)
SELECT coalesce(jsonb_agg(jsonb_build_object('id', merged.id, 'name', merged.name, 'head', merged.merged_head)
    ORDER BY merged.merged_at, merged.id), '[]'::jsonb)
FROM merged
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- event_names_branch reports whether event, as webhooks send it, happened to the branch named branch: a push that moved
-- it, a branch event, a review of its head, a message in its chat, a run on it, a delivery of it, or a delivery of
-- main that carries its merge.
CREATE OR REPLACE FUNCTION event_names_branch(event jsonb, branch text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
SELECT coalesce(event -> 'branch' ->> 'name' = branch
    OR event -> 'push' -> 'refs' @> jsonb_build_array(jsonb_build_object('name', 'refs/heads/' || branch))
    OR event -> 'review' -> 'branches' @> jsonb_build_array(jsonb_build_object('name', branch))
    OR event -> 'run' ->> 'ref' = 'refs/heads/' || branch
    OR event -> 'delivery' -> 'environment' ->> 'branch' = branch
    OR event -> 'delivery' -> 'branches' @> jsonb_build_array(jsonb_build_object('name', branch)), false)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- queue_delivery_webhooks records a delivery's end, by its environment's target, as the repository's activity lists
-- them, and queues the webhooks' deliveries of it: a resync, which a schedule or drift starts again and again, is none
-- of them. A delivery of main's commit names the branches whose merges it carries since the environment's delivery
-- that last succeeded (delivered_branches); a dry delivery counts as that one only for a dry delivery, since it
-- applied nothing.
CREATE OR REPLACE FUNCTION queue_delivery_webhooks() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    environment environments;
    merged_branches jsonb;
BEGIN
    IF NEW.ended_at IS NULL OR NEW.kind = 'resync' OR (TG_OP = 'UPDATE' AND OLD.ended_at IS NOT NULL) THEN
        RETURN NULL;
    END IF;
    SELECT * INTO environment FROM environments e WHERE e.id = NEW.environment_id;
    IF NEW.kind = 'deliver' AND environment.branch = 'main' THEN
        merged_branches := nullif(delivered_branches(NEW.repo_id, NEW.sha, (SELECT d.sha FROM deliveries d
            WHERE d.environment_id = NEW.environment_id AND d.kind = 'deliver' AND d.state = 'succeeded'
              AND d.number < NEW.number AND (NEW.dry_run OR NOT d.dry_run)
            ORDER BY d.number DESC LIMIT 1)), '[]'::jsonb);
    END IF;
    PERFORM record_event(NEW.org_id, NEW.repo_id, 'delivery.ended',
        webhook_event(uuidv7(), 'delivery.ended', NEW.ended_at, environment.target_id, NEW.org_id, NEW.repo_id)
        || jsonb_build_object('delivery', jsonb_strip_nulls(jsonb_build_object('id', NEW.id, 'number', NEW.number, 'kind', NEW.kind, 'state', NEW.state,
            'sha', NEW.sha, 'dryRun', nullif(NEW.dry_run, false), 'environment', jsonb_build_object('id', NEW.environment_id, 'branch', environment.branch),
            'branches', merged_branches))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- Rolling back stops naming the branches a delivery carries: a delivery's event names its environment's branch alone.

-- +goose StatementBegin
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
CREATE OR REPLACE FUNCTION event_names_branch(event jsonb, branch text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
SELECT coalesce(event -> 'branch' ->> 'name' = branch
    OR event -> 'push' -> 'refs' @> jsonb_build_array(jsonb_build_object('name', 'refs/heads/' || branch))
    OR event -> 'review' -> 'branches' @> jsonb_build_array(jsonb_build_object('name', branch))
    OR event -> 'run' ->> 'ref' = 'refs/heads/' || branch
    OR event -> 'delivery' -> 'environment' ->> 'branch' = branch, false)
$$;
-- +goose StatementEnd

DROP FUNCTION delivered_branches(uuid, text, text);
DROP INDEX branches_merged_head;
