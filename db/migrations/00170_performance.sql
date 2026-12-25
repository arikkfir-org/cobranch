-- Performance: how each job's runs and each target's deliveries did, a row a day, from which Cobranch says when a
-- run or a delivery will likely end and how often its job or target succeeds
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/performance.mdx).
-- +goose Up

-- A day of a job's runs, or of a target's deliveries, that ended then, in UTC: how many succeeded and failed, and how
-- long those that succeeded waited and ran, in all. A cancelled one counts as neither. Triggers keep it as runs and
-- deliveries end, so it isn't audited, and a job's or a target's rows go with its principal.
CREATE TABLE performance_days (
    principal_id uuid NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    day date NOT NULL,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    success_count integer NOT NULL DEFAULT 0,
    failure_count integer NOT NULL DEFAULT 0,
    wait_seconds double precision NOT NULL DEFAULT 0,
    run_seconds double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (principal_id, day)
);
CREATE INDEX performance_days_repo ON performance_days (repo_id);

-- +goose StatementBegin
-- add_performance counts one run or delivery that ended, succeeded or failed, into its principal's day. One that
-- succeeded adds how long it waited, from queued_at until it began, and how long it ran from then. One that never
-- began waited all along.
CREATE FUNCTION add_performance(principal_id uuid, org_id uuid, repo_id uuid, state text, queued_at timestamptz,
    began_at timestamptz, ended_at timestamptz) RETURNS void LANGUAGE sql AS $$
    INSERT INTO performance_days AS d (principal_id, day, org_id, repo_id, success_count, failure_count, wait_seconds, run_seconds)
    SELECT principal_id, (ended_at AT TIME ZONE 'UTC')::date, org_id, repo_id, s.succeeded::integer, (NOT s.succeeded)::integer,
        CASE WHEN s.succeeded THEN extract(epoch FROM coalesce(began_at, ended_at) - queued_at) ELSE 0 END,
        CASE WHEN s.succeeded THEN extract(epoch FROM ended_at - coalesce(began_at, ended_at)) ELSE 0 END
    FROM (SELECT state = 'succeeded' AS succeeded) s
    ON CONFLICT (principal_id, day) DO UPDATE SET success_count = d.success_count + EXCLUDED.success_count,
        failure_count = d.failure_count + EXCLUDED.failure_count, wait_seconds = d.wait_seconds + EXCLUDED.wait_seconds,
        run_seconds = d.run_seconds + EXCLUDED.run_seconds;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- keep_run_performance counts a run into its job's day as it ends. A run begins when its first step starts, or when
-- it starts where it has no steps, as a webhook's or an agent's.
CREATE FUNCTION keep_run_performance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.state = NEW.state THEN
        RETURN NULL;
    END IF;
    PERFORM add_performance(NEW.job_id, NEW.org_id, NEW.repo_id, NEW.state, NEW.queued_at,
        coalesce(NEW.steps_started_at, NEW.started_at), NEW.ended_at);
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER keep_performance AFTER INSERT OR UPDATE OF state ON job_runs
    FOR EACH ROW WHEN (NEW.state IN ('succeeded', 'failed') AND NEW.ended_at IS NOT NULL) EXECUTE FUNCTION keep_run_performance();

-- +goose StatementBegin
-- keep_delivery_performance counts a delivery into its target's day as it ends: one that renders a commit and applies
-- it. A resync, a teardown and a dry delivery do other work, so they aren't counted.
CREATE FUNCTION keep_delivery_performance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.state = NEW.state THEN
        RETURN NULL;
    END IF;
    PERFORM add_performance(e.target_id, NEW.org_id, NEW.repo_id, NEW.state, NEW.queued_at, NEW.started_at, NEW.ended_at)
    FROM environments e WHERE e.id = NEW.environment_id;
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER keep_performance AFTER INSERT OR UPDATE OF state ON deliveries
    FOR EACH ROW WHEN (NEW.kind = 'deliver' AND NOT NEW.dry_run AND NEW.state IN ('succeeded', 'failed') AND NEW.ended_at IS NOT NULL)
    EXECUTE FUNCTION keep_delivery_performance();

-- The runs and deliveries that ended in the days Cobranch reads, counted as the triggers count them from now on.
INSERT INTO performance_days (principal_id, day, org_id, repo_id, success_count, failure_count, wait_seconds, run_seconds)
SELECT r.principal_id, (r.ended_at AT TIME ZONE 'UTC')::date, r.org_id, r.repo_id,
    count(*) FILTER (WHERE r.state = 'succeeded'), count(*) FILTER (WHERE r.state = 'failed'),
    coalesce(sum(extract(epoch FROM coalesce(r.began_at, r.ended_at) - r.queued_at)) FILTER (WHERE r.state = 'succeeded'), 0),
    coalesce(sum(extract(epoch FROM r.ended_at - coalesce(r.began_at, r.ended_at))) FILTER (WHERE r.state = 'succeeded'), 0)
FROM (
    SELECT job_id AS principal_id, org_id, repo_id, state, queued_at, coalesce(steps_started_at, started_at) AS began_at, ended_at
    FROM job_runs
    UNION ALL
    SELECT e.target_id, d.org_id, d.repo_id, d.state, d.queued_at, d.started_at, d.ended_at
    FROM deliveries d JOIN environments e ON e.id = d.environment_id
    WHERE d.kind = 'deliver' AND NOT d.dry_run
) r
WHERE r.state IN ('succeeded', 'failed') AND r.ended_at >= now() - interval '91 days'
GROUP BY 1, 2, 3, 4;

SELECT isolate_organization('performance_days');
SELECT open_to_visitors('performance_days');

-- +goose Down
-- Rolling back forgets the days: the runs and deliveries they count stay.
DROP TRIGGER keep_performance ON deliveries;
DROP TRIGGER keep_performance ON job_runs;
DROP FUNCTION keep_delivery_performance();
DROP FUNCTION keep_run_performance();
DROP FUNCTION add_performance(uuid, uuid, uuid, text, timestamptz, timestamptz, timestamptz);
DROP TABLE performance_days;
