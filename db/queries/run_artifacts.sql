-- RegisterRunArtifact records an artifact a run is about to upload, or again with another size, from when its
-- retention then counts: the check registers it before the job's containers start; 0 rows once it is kept.
-- name: RegisterRunArtifact :execrows
INSERT INTO run_artifacts (run_id, name, size_bytes, save_on_failures, retention_seconds)
VALUES (@run_id, @name, @size_bytes, @save_on_failures, sqlc.narg(retention_seconds))
ON CONFLICT (run_id, name) DO UPDATE SET size_bytes = excluded.size_bytes, save_on_failures = excluded.save_on_failures,
    retention_seconds = excluded.retention_seconds, created_at = now()
WHERE NOT run_artifacts.kept;

-- RunArtifacts lists a run's artifacts by name, those kept or those not yet, each with whether a delivery holds it.
-- name: RunArtifacts :many
SELECT a.*, run_artifact_held(a.run_id, a.name) AS held FROM run_artifacts a WHERE a.run_id = @run_id AND a.kept = @kept ORDER BY a.name;

-- name: KeepRunArtifact :exec
UPDATE run_artifacts SET kept = true WHERE run_id = @run_id AND name = @name;

-- name: DeleteRunArtifact :exec
DELETE FROM run_artifacts WHERE run_id = @run_id AND name = @name;

-- RunArtifactListed reports whether a run's artifact of a name has its row, kept or not yet.
-- name: RunArtifactListed :one
SELECT EXISTS (SELECT 1 FROM run_artifacts WHERE run_id = @run_id AND name = @name);

-- ExpiredRunArtifacts lists the artifacts kept past their retention at a time, each with its repository, but those a
-- delivery holds: the retention its job named, or the installation's, and none without either.
-- name: ExpiredRunArtifacts :many
SELECT r.repo_id, a.run_id, a.name FROM run_artifacts a JOIN job_runs r ON r.id = a.run_id
WHERE a.kept AND a.created_at + make_interval(secs => coalesce(a.retention_seconds, sqlc.narg(retention_seconds)::integer)) < @now::timestamptz
    AND NOT run_artifact_held(a.run_id, a.name);

-- UnsettledRuns lists the runs that ended with artifacts neither kept nor deleted: those that ended without the
-- controller, such as a cancelled run's.
-- name: UnsettledRuns :many
SELECT DISTINCT r.id, r.repo_id, r.state FROM run_artifacts a JOIN job_runs r ON r.id = a.run_id
WHERE NOT a.kept AND r.state NOT IN ('waiting', 'queued', 'running');

-- ArtifactKeeper finds the latest run of a repository's job at a commit, and the size of the artifact of a name that
-- run kept: 0 when it kept none.
-- name: ArtifactKeeper :one
SELECT r.number, r.state, coalesce(a.size_bytes, 0)::bigint AS size_bytes
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id
LEFT JOIN run_artifacts a ON a.run_id = r.id AND a.name = @artifact AND a.kept
WHERE r.repo_id = @repo_id AND r.sha = @sha AND j.name = @job
ORDER BY r.number DESC LIMIT 1;
