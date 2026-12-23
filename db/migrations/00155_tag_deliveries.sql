-- A pushed tag delivers to the environments that name it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Tags").

-- +goose Up
-- An environment is a target and, when the target delivers branches, one of them. A target that delivers tags has one
-- environment, with no branch, whatever tag it runs: environments_live keeps it one. tag is the tag it was last
-- given, tag_commit the commit that tag named and tag_settings_blob the /cobranch.yaml there: what its next delivery
-- runs, kept here because deleting the tag changes nothing. A branch's environment has none of them.
ALTER TABLE environments ALTER COLUMN branch DROP NOT NULL;
DROP INDEX environments_live;
CREATE UNIQUE INDEX environments_live ON environments (target_id, branch) NULLS NOT DISTINCT WHERE deleted_at IS NULL;
ALTER TABLE environments ADD COLUMN tag text, ADD COLUMN tag_commit text, ADD COLUMN tag_settings_blob text,
    ADD CONSTRAINT environments_tag_settings FOREIGN KEY (repo_id, tag_settings_blob) REFERENCES settings_files (repo_id, blob),
    ADD CONSTRAINT environments_branch_or_tag CHECK (branch IS NULL OR (tag IS NULL AND tag_commit IS NULL));

-- tag is the tag a delivery of an environment that delivers tags runs; null for a branch's.
ALTER TABLE deliveries ADD COLUMN tag text;

-- tag_settings_blobs names the /cobranch.yaml at the commit of each tag the push creates or moves, by ref; a tag
-- whose commit has none is absent.
ALTER TABLE pushes ADD COLUMN tag_settings_blobs jsonb NOT NULL DEFAULT '{}';

-- A tag's delivery says its tag in its events, delivery.ended and delivery.stalled, whose environment names no branch.

-- +goose StatementBegin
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
            'sha', NEW.sha, 'tag', NEW.tag, 'dryRun', nullif(NEW.dry_run, false), 'environment', jsonb_strip_nulls(jsonb_build_object('id', NEW.environment_id, 'branch', environment.branch)),
            'branches', merged_branches))));
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_delivery_stall(d deliveries, root_name text, reason text, stalled boolean) RETURNS void LANGUAGE plpgsql AS $$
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
            'delivery', jsonb_strip_nulls(jsonb_build_object('id', d.id, 'number', d.number, 'kind', d.kind, 'state', d.state, 'sha', d.sha, 'tag', d.tag,
                'dryRun', nullif(d.dry_run, false), 'root', root_name, 'reason', nullif(reason, ''),
                'environment', jsonb_strip_nulls(jsonb_build_object('id', d.environment_id, 'branch', environment.branch)), 'branches', merged_branches))));
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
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

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_delivery_stall(d deliveries, root_name text, reason text, stalled boolean) RETURNS void LANGUAGE plpgsql AS $$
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

ALTER TABLE pushes DROP COLUMN tag_settings_blobs;
ALTER TABLE deliveries DROP COLUMN tag;
ALTER TABLE environments DROP COLUMN tag_settings_blob, DROP COLUMN tag_commit, DROP COLUMN tag;
-- Rolling back forgets the environments of tags, with their deliveries; what was delivered stays in its clusters. The
-- deferred triggers that delete fires run before the table is altered, which they would otherwise forbid.
DELETE FROM environments WHERE branch IS NULL;
SET CONSTRAINTS ALL IMMEDIATE;
DROP INDEX environments_live;
CREATE UNIQUE INDEX environments_live ON environments (target_id, branch) WHERE deleted_at IS NULL;
ALTER TABLE environments ALTER COLUMN branch SET NOT NULL;
