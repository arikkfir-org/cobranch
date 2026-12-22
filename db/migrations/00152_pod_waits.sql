-- +goose Up
-- A running run's or root's pod that the cluster took and hasn't started is kept in the columns a failed start is
-- (00150): what its members read in reason, the cluster's message in start_error, since when in start_failed_at, and
-- when it had waited long enough to be stalled, which events run.stalled and delivery.stalled then say. So what a run
-- or a root keeps of its start is forgotten when it ends too, not only when it leaves the queue.
DROP TRIGGER forget_start_problem ON job_runs;
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON job_runs FOR EACH ROW
    WHEN (OLD.start_failed_at IS NOT NULL AND ((OLD.state = 'queued' AND NEW.state <> 'queued') OR (OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL)))
    EXECUTE FUNCTION forget_start_problem();

-- +goose StatementBegin
-- forget_root_start_problem forgets what a root keeps of its start once its render came in, so it applies, which says
-- it resumed, or it ended, whose reason stays. A root put back to waiting keeps its: that start failed again.
CREATE FUNCTION forget_root_start_problem() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.start_failed_at := NULL;
    NEW.start_attempt_count := 0;
    NEW.start_error := '';
    NEW.start_stalled_at := NULL;
    NEW.start_retry_at := NULL;
    IF NEW.ended_at IS NULL THEN
        NEW.reason := '';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON delivery_roots FOR EACH ROW
    WHEN (OLD.start_failed_at IS NOT NULL AND ((OLD.state = 'running' AND NEW.state = 'applying') OR (OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL)))
    EXECUTE FUNCTION forget_root_start_problem();

-- +goose Down
DROP TRIGGER forget_start_problem ON delivery_roots;
DROP FUNCTION forget_root_start_problem();
DROP TRIGGER forget_start_problem ON job_runs;
CREATE TRIGGER forget_start_problem BEFORE UPDATE ON job_runs FOR EACH ROW
    WHEN (OLD.state = 'queued' AND NEW.state <> 'queued' AND OLD.start_failed_at IS NOT NULL) EXECUTE FUNCTION forget_start_problem();
