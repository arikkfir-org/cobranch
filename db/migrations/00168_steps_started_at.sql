-- A run keeps when its first step started. Until then the run waits: first in its queue, then for its pod to start
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "Waited and ran"). A run of a
-- webhook or an agent has no steps, so it keeps none.
-- +goose Up

ALTER TABLE job_runs ADD COLUMN steps_started_at timestamptz;

-- The runs that ended before now kept their steps, and so when each step started.
UPDATE job_runs r SET steps_started_at = s.started_at
FROM (SELECT run_id, min(started_at) AS started_at FROM job_run_steps GROUP BY run_id) s
WHERE r.id = s.run_id AND s.started_at IS NOT NULL;

-- +goose Down

ALTER TABLE job_runs DROP COLUMN steps_started_at;
