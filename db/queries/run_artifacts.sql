-- RegisterRunArtifact records an artifact a run is about to upload, or again with another size; 0 rows once it is kept.
-- name: RegisterRunArtifact :execrows
INSERT INTO run_artifacts (run_id, name, size_bytes, save_on_failures) VALUES (@run_id, @name, @size_bytes, @save_on_failures)
ON CONFLICT (run_id, name) DO UPDATE SET size_bytes = excluded.size_bytes, save_on_failures = excluded.save_on_failures
WHERE NOT run_artifacts.kept;

-- RunArtifacts lists a run's artifacts by name: those kept, or those not yet.
-- name: RunArtifacts :many
SELECT * FROM run_artifacts WHERE run_id = @run_id AND kept = @kept ORDER BY name;

-- name: KeepRunArtifact :exec
UPDATE run_artifacts SET kept = true WHERE run_id = @run_id AND name = @name;

-- name: DeleteRunArtifact :exec
DELETE FROM run_artifacts WHERE run_id = @run_id AND name = @name;

-- ExpiredRunArtifacts lists the artifacts kept since before a time, each with its repository, but those a delivery
-- holds: an image root's artifact, by the run its delivery recorded in images, while that delivery runs or is the one
-- a living environment's images were last published by; and a bucket root's, by the run recorded in buckets, likewise.
-- name: ExpiredRunArtifacts :many
SELECT r.repo_id, a.run_id, a.name FROM run_artifacts a JOIN job_runs r ON r.id = a.run_id
WHERE a.kept AND a.created_at < @before::timestamptz AND NOT EXISTS (
    SELECT 1 FROM deliveries d, jsonb_path_query(d.images, '$.roots[*]') root
    WHERE d.repo_id = r.repo_id AND root -> 'artifact' ->> 'name' = a.name AND (root -> 'artifact' ->> 'runNumber')::bigint = r.number
        AND (d.ended_at IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.images_delivery_id = d.id AND e.deleted_at IS NULL)))
    AND NOT EXISTS (
    SELECT 1 FROM deliveries d, jsonb_path_query(d.buckets, '$.roots[*]') root
    WHERE d.repo_id = r.repo_id AND root -> 'artifact' ->> 'name' = a.name AND (root -> 'artifact' ->> 'runNumber')::bigint = r.number
        AND (d.ended_at IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.buckets_delivery_id = d.id AND e.deleted_at IS NULL)));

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
