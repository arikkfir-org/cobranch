-- Columns named for what they hold: an ID ends in _id, a count in _count, a limit starts with max_, a list of paths
-- says so, and a boolean states its fact. Each column keeps its type, its constraints, its indexes and its rows; only
-- its name changes. PostgreSQL carries the new names into constraints, indexes, policies and triggers' conditions by
-- itself, but not into a function's body or a trigger's arguments, so blobs_unlink, which reads the large object's
-- oid, and the audit trigger of secrets, whose argument keeps the sealed value out of audit_log, are made again.
--
-- A server of the release before this one names the old columns, so its queries on them fail from this migration
-- until that server is replaced: the one exception to the rule that a release's migrations suit the release before it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/architecture.mdx).

-- +goose Up

ALTER TABLE pushes RENAME COLUMN merged TO merged_heads;
ALTER TABLE branch_issues RENAME COLUMN linked_by TO link_method;
ALTER TABLE environments RENAME COLUMN cluster TO cluster_secret_id;
ALTER TABLE environments RENAME COLUMN sync TO sync_status;
ALTER TABLE environment_objects RENAME COLUMN ready TO readiness;
ALTER TABLE packs RENAME COLUMN upload TO upload_id;
ALTER TABLE packs RENAME COLUMN objects TO object_count;
ALTER TABLE commits RENAME COLUMN first_push TO first_push_id;
ALTER TABLE branches RENAME COLUMN waits_for TO pending_push_id;
ALTER TABLE blobs RENAME COLUMN content TO content_oid;
ALTER TABLE review_settings RENAME COLUMN include TO instruction_paths;
ALTER TABLE review_settings RENAME COLUMN ignore TO ignored_paths;
ALTER TABLE schedule_slots RENAME COLUMN job TO job_name;
ALTER TABLE merge_requirements RENAME COLUMN ai TO requires_ai_review;
ALTER TABLE artifacts RENAME COLUMN head TO head_version;
ALTER TABLE agents RENAME COLUMN line TO declaration_line;
ALTER TABLE organization_limits RENAME COLUMN repositories TO max_repositories;
ALTER TABLE organization_limits RENAME COLUMN git_data TO max_git_data_bytes;
ALTER TABLE secrets RENAME COLUMN value TO sealed_value;
ALTER TABLE agent_task_pods RENAME COLUMN stops TO stop_count;
ALTER TABLE viewed_files RENAME COLUMN object TO object_sha;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION blobs_unlink() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM lo_unlink(OLD.content_oid);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP TRIGGER audit ON secrets;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON secrets FOR EACH ROW EXECUTE FUNCTION audit('sealed_value');

-- +goose Down

DROP TRIGGER audit ON secrets;
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON secrets FOR EACH ROW EXECUTE FUNCTION audit('value');

ALTER TABLE viewed_files RENAME COLUMN object_sha TO object;
ALTER TABLE agent_task_pods RENAME COLUMN stop_count TO stops;
ALTER TABLE secrets RENAME COLUMN sealed_value TO value;
ALTER TABLE organization_limits RENAME COLUMN max_git_data_bytes TO git_data;
ALTER TABLE organization_limits RENAME COLUMN max_repositories TO repositories;
ALTER TABLE agents RENAME COLUMN declaration_line TO line;
ALTER TABLE artifacts RENAME COLUMN head_version TO head;
ALTER TABLE merge_requirements RENAME COLUMN requires_ai_review TO ai;
ALTER TABLE schedule_slots RENAME COLUMN job_name TO job;
ALTER TABLE review_settings RENAME COLUMN ignored_paths TO ignore;
ALTER TABLE review_settings RENAME COLUMN instruction_paths TO include;
ALTER TABLE blobs RENAME COLUMN content_oid TO content;
ALTER TABLE branches RENAME COLUMN pending_push_id TO waits_for;
ALTER TABLE commits RENAME COLUMN first_push_id TO first_push;
ALTER TABLE packs RENAME COLUMN object_count TO objects;
ALTER TABLE packs RENAME COLUMN upload_id TO upload;
ALTER TABLE environment_objects RENAME COLUMN readiness TO ready;
ALTER TABLE environments RENAME COLUMN sync_status TO sync;
ALTER TABLE environments RENAME COLUMN cluster_secret_id TO cluster;
ALTER TABLE branch_issues RENAME COLUMN link_method TO linked_by;
ALTER TABLE pushes RENAME COLUMN merged_heads TO merged;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION blobs_unlink() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM lo_unlink(OLD.content);
    RETURN NULL;
END
$$;
-- +goose StatementEnd
