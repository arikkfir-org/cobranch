-- Push scanning's run logs (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/push-scanning.mdx,
-- "Run logs"): as the controller archives the log of a run of a public repository, it searches it for what looks like
-- a secret, the publication check's rules and the organization's stored secrets, and keeps what it finds for the people
-- who manage the repository to decide.
-- +goose Up

-- A finding in a run's log: what looks like a secret (a credential pattern, by its rule, or the value of one of the
-- organization's stored secrets, by the secret and its name when found, never the value), in which container's log
-- and at which line of it. Each rule and each stored secret is kept once for a container's log, so archiving a log
-- again finds nothing new. A person decides each, fixed or dismissed, with their reason, which is audited.
CREATE TABLE log_findings (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    run_id uuid NOT NULL REFERENCES job_runs (id) ON DELETE CASCADE,
    container text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('pattern', 'secret')),
    rule text,
    secret_id uuid REFERENCES secrets (id) ON DELETE SET NULL,
    secret_name text,
    line integer NOT NULL,
    decision text CHECK (decision IN ('fixed', 'dismissed')),
    reason text,
    decided_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    decided_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1,
    CHECK ((kind = 'pattern') = (rule IS NOT NULL)),
    CHECK ((kind = 'secret') = (secret_name IS NOT NULL)),
    CHECK ((decision IS NULL) = (reason IS NULL))
);
-- A rule once for a container's log, and a stored secret once while it is stored: once deleted, its findings keep its
-- name and no longer its ID, and a log kept again can't find it.
CREATE UNIQUE INDEX log_findings_run_rule ON log_findings (run_id, container, rule) WHERE kind = 'pattern';
CREATE UNIQUE INDEX log_findings_run_secret ON log_findings (run_id, container, secret_id) WHERE secret_id IS NOT NULL;
CREATE INDEX log_findings_repository ON log_findings (repo_id, created_at DESC, id DESC);
CREATE INDEX log_findings_secret ON log_findings (secret_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON log_findings FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER UPDATE OF decision, reason OR DELETE ON log_findings FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON log_findings
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('log_findings');
SELECT close_to_visitors('log_findings');

-- +goose Down
DROP TABLE log_findings;
