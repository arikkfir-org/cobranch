-- The publication check (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx):
-- before something private is published, such as a repository through a mirror on a public remote, Cobranch scans
-- what would become public for what looks like a secret, and a person fixes or dismisses each finding.
-- +goose Up

-- A check of what a repository would publish: its sources (git: the whole history its refs reach), the refs it
-- scanned at, what it read and skipped, how many of the organization's stored secrets it searched for and how many
-- were too short to, and whether it stopped recording findings at the most a check keeps. repo_id is NULL for a check
-- of an organization's own content, which no source reads yet. The worker that scans claims a pending check while it
-- is due (due_at) under a lease, and retries a failed scan a few times (attempts) before the check fails, with its
-- reason. A repository has at most one unfinished check. People start checks, so their making and deletion are
-- audited; the worker's progress isn't.
CREATE TABLE publication_checks (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid REFERENCES repositories (id) ON DELETE CASCADE,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'scanning', 'done', 'failed')),
    reason text,
    sources text[] NOT NULL DEFAULT '{git}',
    refs jsonb,
    file_count integer NOT NULL DEFAULT 0,
    skipped_file_count integer NOT NULL DEFAULT 0,
    commit_count integer NOT NULL DEFAULT 0,
    tag_count integer NOT NULL DEFAULT 0,
    searched_secret_count integer NOT NULL DEFAULT 0,
    unsearched_secret_count integer NOT NULL DEFAULT 0,
    truncated boolean NOT NULL DEFAULT false,
    due_at timestamptz DEFAULT now(),
    lease_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    version bigint NOT NULL DEFAULT 1
);
CREATE INDEX publication_checks_repository ON publication_checks (repo_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX publication_checks_unfinished ON publication_checks (repo_id) WHERE state IN ('pending', 'scanning');
CREATE INDEX publication_checks_due ON publication_checks (due_at) WHERE state IN ('pending', 'scanning');
CREATE TRIGGER bump_version BEFORE UPDATE ON publication_checks FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR DELETE ON publication_checks FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON publication_checks
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

-- A finding of a check: what looks like a secret (a credential pattern, by its rule, or the value of one of the
-- organization's stored secrets, by the secret and its name when found, never the value), and where: a file at a path,
-- with the commit that brought that content in, its line, and how many versions of the file hold it; a commit's
-- message; or an annotated tag's, by its ref. A person decides each, fixed or dismissed, which is audited.
CREATE TABLE publication_findings (
    id uuid PRIMARY KEY DEFAULT uuidv7(),
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    check_id uuid NOT NULL REFERENCES publication_checks (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('pattern', 'secret')),
    rule text,
    secret_id uuid REFERENCES secrets (id) ON DELETE SET NULL,
    secret_name text,
    object_kind text NOT NULL CHECK (object_kind IN ('file', 'commit', 'tag')),
    object_sha text NOT NULL,
    commit_sha text,
    path text,
    line integer,
    occurrence_count integer NOT NULL DEFAULT 1,
    decision text CHECK (decision IN ('fixed', 'dismissed')),
    decided_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    decided_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    CHECK ((kind = 'pattern') = (rule IS NOT NULL)),
    CHECK ((kind = 'secret') = (secret_name IS NOT NULL))
);
CREATE INDEX publication_findings_check ON publication_findings (check_id, id);
CREATE INDEX publication_findings_secret ON publication_findings (secret_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON publication_findings FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER UPDATE OF decision OR DELETE ON publication_findings FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER UPDATE OR DELETE ON publication_findings
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('publication_checks');
SELECT isolate_organization('publication_findings');

-- +goose Down
DROP TABLE publication_findings;
DROP TABLE publication_checks;
