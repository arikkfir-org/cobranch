-- Every merge into main goes through its merge queue, and a candidate lands once every run and delivery on it has
-- ended (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx).
-- merge_requirements.merge_queue_timeout_seconds now only sets how long a candidate may take: NULL is the default.
-- +goose Up

-- The queue lands merge commits, so main can't keep requiring linear history: no branch would merge.
UPDATE merge_requirements SET linear_history = false WHERE branch = 'main' AND linear_history;

-- Nor does an auto-merge turned on for a fast-forward keep its method: the queue merges it by a merge commit.
UPDATE auto_merges SET method = 'merge' WHERE method = 'fast_forward';

-- Stored statuses lose the checks Cobranch no longer works out: main's tip in the branch (up_to_date), which the queue
-- brings in, and linear history, which main no longer requires. Each status changed is worked out again from the
-- checks left, as code.Evaluate does, rather than wait for the branch's next push; the Git servers' sweep then queues
-- the auto-merges of those that turned Ready.
WITH kept AS (
    SELECT b.id, COALESCE((SELECT jsonb_agg(c ORDER BY i) FROM jsonb_array_elements(b.checks) WITH ORDINALITY AS e (c, i)
        WHERE c->>'kind' NOT IN ('up_to_date', 'linear_history')), '[]') AS checks
    FROM branches b
    WHERE jsonb_typeof(b.checks) = 'array' AND jsonb_path_exists(b.checks, '$[*] ? (@.kind == "up_to_date" || @.kind == "linear_history")')
)
UPDATE branches b SET checks = k.checks, status = CASE
    WHEN b.status NOT IN ('processing', 'blocked', 'ready') OR b.pending_push_id IS NOT NULL THEN b.status
    WHEN jsonb_path_exists(k.checks, '$[*] ? ((@.kind == "annotation" && (@.status == "pending" || @.status == "in_progress"))
        || ((@.kind == "approvals" || @.kind == "reviewer") && (@.reviewer == "waiting" || @.reviewer == "queued" || @.reviewer == "running")))') THEN 'processing'
    WHEN COALESCE(b.ahead, 0) > 0 AND jsonb_path_exists(k.checks, '$[*] ? (@.met == false)') THEN 'blocked'
    WHEN COALESCE(b.ahead, 0) = 0 THEN 'empty'
    ELSE 'ready' END
FROM kept k
WHERE b.id = k.id;

-- The end of a run or a delivery of a candidate, and its push once processed, which queues them, may land it.
CREATE TRIGGER wake_candidate AFTER UPDATE OF state ON job_runs
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_at();
CREATE TRIGGER wake_candidate AFTER UPDATE OF state ON deliveries
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_at();
CREATE TRIGGER wake_candidate AFTER UPDATE OF processed_at ON pushes
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_of();

-- +goose Down
-- Rolling back leaves main without linear history where it was required, auto-merges by merge commits, and the
-- statuses as worked out here, until each branch's next push.
DROP TRIGGER wake_candidate ON pushes;
DROP TRIGGER wake_candidate ON deliveries;
DROP TRIGGER wake_candidate ON job_runs;
