-- Every merge into main goes through its merge queue, and a candidate lands once every run and delivery on it has
-- ended (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.md).
-- merge_requirements.merge_queue_timeout_seconds now only sets how long a candidate may take: NULL is the default.
-- +goose Up

-- The queue lands merge commits, so main can't keep requiring linear history: no branch would merge.
UPDATE merge_requirements SET linear_history = false WHERE branch = 'main' AND linear_history;

-- The end of a run or a delivery of a candidate, and its push once processed, which queues them, may land it.
CREATE TRIGGER wake_candidate AFTER UPDATE OF state ON job_runs
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_at();
CREATE TRIGGER wake_candidate AFTER UPDATE OF state ON deliveries
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_at();
CREATE TRIGGER wake_candidate AFTER UPDATE OF processed_at ON pushes
    FOR EACH ROW EXECUTE FUNCTION wake_candidate_of();

-- +goose Down
-- Rolling back leaves main without linear history where it was required: the file on main says whether it is.
DROP TRIGGER wake_candidate ON pushes;
DROP TRIGGER wake_candidate ON deliveries;
DROP TRIGGER wake_candidate ON job_runs;
