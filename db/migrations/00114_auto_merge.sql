-- Auto-merge: someone who may merge a branch asks Cobranch ahead to merge it for them the moment it is Ready, and the
-- Git server merges it then, as their own Merge would
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/auto-merge.md). The transaction that makes
-- a branch Ready queues its merge at that head and notifies; a Git server claims it, checks again that its holder may
-- merge and that the branch is still Ready there, and builds the merge.
-- +goose Up

-- Every auto-merge's version, on turning it on and on each change, from one sequence: one turned off and on again never
-- repeats a version, so an ETag read before never matches the new one.
CREATE SEQUENCE auto_merge_versions;

-- A branch's auto-merge while it is on: its holder, who turned it on and whose merge it makes, by method, NULL for the
-- base's at that moment; since when (created_at, again when another takes it over). queued_head is the Ready head the
-- Git server is to merge, NULL while it waits; claimed_until holds it for the Git server's replica that builds the
-- merge, until then. The row goes when the auto-merge goes off, which branches.auto_merge_ended says why.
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

-- +goose Down
-- Rolling back forgets every auto-merge, on or ended; the audit log keeps who turned them on and off.
ALTER TABLE branches DROP COLUMN auto_merge_ended;
DROP TABLE auto_merges;
