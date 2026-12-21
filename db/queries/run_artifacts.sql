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

-- name: DeleteRunArtifactsBefore :execrows
DELETE FROM run_artifacts WHERE created_at < @before::timestamptz;
