-- JobPerformance sums how some of a repository's jobs' runs did over each of their last days, counted in UTC from
-- that many days before today: no row for a job over days it has no day in.
-- name: JobPerformance :many
SELECT d.principal_id, w.days::integer AS days, sum(d.success_count)::integer AS success_count,
    sum(d.failure_count)::integer AS failure_count, sum(d.wait_seconds)::double precision AS wait_seconds,
    sum(d.run_seconds)::double precision AS run_seconds
FROM performance_days d JOIN unnest(@days::integer[]) AS w (days) ON d.day >= (now() AT TIME ZONE 'UTC')::date - w.days
WHERE d.repo_id = @repo_id AND d.principal_id = ANY (@job_ids::uuid[])
GROUP BY d.principal_id, w.days
ORDER BY d.principal_id, w.days;

-- TargetPerformance sums how the deliveries of the targets of some of a repository's environments did, as
-- JobPerformance sums a job's runs, by environment: a target's deliveries count for each of its environments.
-- name: TargetPerformance :many
SELECT e.id AS environment_id, w.days::integer AS days, sum(d.success_count)::integer AS success_count,
    sum(d.failure_count)::integer AS failure_count, sum(d.wait_seconds)::double precision AS wait_seconds,
    sum(d.run_seconds)::double precision AS run_seconds
FROM environments e JOIN performance_days d ON d.principal_id = e.target_id
    JOIN unnest(@days::integer[]) AS w (days) ON d.day >= (now() AT TIME ZONE 'UTC')::date - w.days
WHERE e.repo_id = @repo_id AND e.id = ANY (@environment_ids::uuid[])
GROUP BY e.id, w.days
ORDER BY e.id, w.days;
