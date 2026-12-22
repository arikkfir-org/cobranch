-- +goose Up
-- A running run's or root's pod that the cluster took and hasn't started is kept in the columns a failed start is
-- (00150): what its members read in reason, the cluster's message in start_error, since when in start_failed_at, and
-- when it had waited long enough to be stalled, which events run.stalled and delivery.stalled then say. So what a run
-- or a root keeps of its start is forgotten when it ends too, not only when it leaves the queue.
DROP TRIGGER forget_start_problem ON job_runs;
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON job_runs FOR EACH ROW
    WHEN (OLD.start_failed_at IS NOT NULL AND ((OLD.state = 'queued' AND NEW.state <> 'queued') OR (OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL)))
    EXECUTE FUNCTION forget_start_problem();
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON delivery_roots FOR EACH ROW
    WHEN (OLD.start_failed_at IS NOT NULL AND OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL) EXECUTE FUNCTION forget_start_problem();

-- +goose Down
DROP TRIGGER forget_start_problem ON delivery_roots;
DROP TRIGGER forget_start_problem ON job_runs;
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON job_runs FOR EACH ROW
    WHEN (OLD.state = 'queued' AND NEW.state <> 'queued' AND OLD.start_failed_at IS NOT NULL) EXECUTE FUNCTION forget_start_problem();
