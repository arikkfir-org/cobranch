-- The merge queue: while main requires it, branches merge into main only through it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx). Turning a branch's
-- auto-merge on adds the branch to the queue. A Git server tests the first branch in the queue as a candidate: main's
-- tip and the branch merged in one merge commit, on a hidden branch cobranch/queue/<number>. The candidate lands, and
-- main moves to it, once every annotation main requires is Successful on it. Otherwise it is ejected, and the branch's
-- auto-merge goes off, saying why.
-- +goose Up

-- How long a candidate may take, in seconds, while the branch requires the merge queue; NULL while it requires none.
-- Only main may require it, which /cobranch.yaml's parser holds.
ALTER TABLE merge_requirements ADD COLUMN merge_queue_timeout_seconds integer
    CHECK (merge_queue_timeout_seconds BETWEEN 60 AND 86400);

-- When the branch joined the queue: when its merge was queued at the head it stands Ready at. The queue is the queued
-- auto-merges of a repository whose main requires it, in this order and then by branch ID. A merge queued again at
-- another head joins at the back. Trigger stamp_queued_at keeps it, so no query has to.
ALTER TABLE auto_merges ADD COLUMN queued_at timestamptz;
UPDATE auto_merges SET queued_at = created_at WHERE queued_head IS NOT NULL;
ALTER TABLE auto_merges ADD CONSTRAINT auto_merges_queued_at CHECK ((queued_head IS NULL) = (queued_at IS NULL));
CREATE INDEX auto_merges_queue ON auto_merges (repo_id, queued_at, branch_id) WHERE queued_head IS NOT NULL;

-- +goose StatementBegin
-- stamp_queued_at sets when an auto-merge's merge was queued: now, when it is queued at a head it wasn't queued at,
-- and NULL once it isn't queued.
CREATE FUNCTION stamp_queued_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.queued_head IS NULL THEN
        NEW.queued_at := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.queued_head IS DISTINCT FROM NEW.queued_head THEN
        NEW.queued_at := now();
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER stamp_queued_at BEFORE INSERT OR UPDATE OF queued_head ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION stamp_queued_at();

-- A branch's place in the queue shows on its page and in the queue's own, which follow their changes.
CREATE TRIGGER notify_queue_changes AFTER UPDATE OF queued_head ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

-- Every candidate a repository's queue built, numbered per repository; at most one open, under test, per repository.
-- The candidate is sha, main's tip base and the queued branch's head merged, which the queued branch (branch_id, or
-- branch, its name then) stood Ready at, queued by its auto-merge at auto_merge_version for its holder (principal_id).
-- It may take until timeout_at. A Git server looks at an open candidate once due_at passes, holding it until
-- claimed_until: what the candidate's test depends on wakes it (wake_count), and a candidate that waits is due again at
-- its timeout. A candidate ends (ended_at) landed, ejected or dropped, with why. Runs and environments of the hidden
-- branch cobranch/queue/<number> read the queued branch from here after the hidden branch is gone. Rows are history
-- the Git servers write, not data people manage, so they aren't audited.
CREATE TABLE merge_queue_candidates (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    number bigint NOT NULL CHECK (number > 0),
    branch_id uuid REFERENCES branches (id) ON DELETE SET NULL,
    branch text NOT NULL,
    principal_id uuid REFERENCES principals (id) ON DELETE SET NULL,
    auto_merge_version bigint NOT NULL,
    head text NOT NULL,
    base text NOT NULL,
    sha text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    timeout_at timestamptz NOT NULL,
    due_at timestamptz NOT NULL,
    wake_count bigint NOT NULL DEFAULT 0,
    claimed_until timestamptz,
    ended_at timestamptz,
    outcome text CHECK (outcome IN ('landed', 'ejected', 'dropped')),
    message text NOT NULL DEFAULT '',
    UNIQUE (repo_id, number),
    CHECK ((ended_at IS NULL) = (outcome IS NULL))
);
CREATE UNIQUE INDEX merge_queue_candidates_open ON merge_queue_candidates (repo_id) WHERE ended_at IS NULL;
CREATE INDEX merge_queue_candidates_due ON merge_queue_candidates (due_at) WHERE ended_at IS NULL;
CREATE INDEX merge_queue_candidates_branch ON merge_queue_candidates (branch_id);
CREATE INDEX merge_queue_candidates_principal ON merge_queue_candidates (principal_id);

CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON merge_queue_candidates
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

SELECT isolate_organization('merge_queue_candidates');
SELECT close_to_visitors('merge_queue_candidates');

-- +goose StatementBegin
-- wake_candidate_at has the Git servers look at once at the open candidate that is the annotation's commit: an
-- annotation on it reached a status, which may land or eject it.
CREATE FUNCTION wake_candidate_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE merge_queue_candidates SET wake_count = wake_count + 1, due_at = least(due_at, now())
    WHERE repo_id = NEW.repo_id AND sha = NEW.sha AND ended_at IS NULL;
    IF FOUND THEN
        PERFORM pg_notify('cobranch_auto_merges', '');
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER wake_candidate AFTER INSERT OR UPDATE OF status ON annotations
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_at();

-- +goose StatementBegin
-- wake_candidate_of has the Git servers look at once at the repository's open candidate: main moved, or the queue's
-- first branch may be another, which drops the candidate.
CREATE FUNCTION wake_candidate_of() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE merge_queue_candidates SET wake_count = wake_count + 1, due_at = least(due_at, now())
    WHERE repo_id = OLD.repo_id AND ended_at IS NULL;
    IF FOUND THEN
        PERFORM pg_notify('cobranch_auto_merges', '');
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER wake_candidate AFTER UPDATE OF queued_head, version OR DELETE ON auto_merges
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_of();
CREATE TRIGGER wake_candidate AFTER UPDATE OR DELETE ON refs
    FOR EACH ROW WHEN (OLD.name = 'refs/heads/main') EXECUTE FUNCTION wake_candidate_of();

-- +goose Down
-- Rolling back forgets every candidate and the queue's order. A hidden branch cobranch/queue/<number> stays, as an
-- ordinary branch, until someone deletes it.
DROP TRIGGER wake_candidate ON refs;
DROP TRIGGER wake_candidate ON auto_merges;
DROP TRIGGER wake_candidate ON annotations;
DROP FUNCTION wake_candidate_of();
DROP FUNCTION wake_candidate_at();
DROP TABLE merge_queue_candidates;
DROP TRIGGER notify_queue_changes ON auto_merges;
DROP TRIGGER stamp_queued_at ON auto_merges;
DROP FUNCTION stamp_queued_at();
DROP INDEX auto_merges_queue;
ALTER TABLE auto_merges DROP CONSTRAINT auto_merges_queued_at;
ALTER TABLE auto_merges DROP COLUMN queued_at;
ALTER TABLE merge_requirements DROP COLUMN merge_queue_timeout_seconds;
