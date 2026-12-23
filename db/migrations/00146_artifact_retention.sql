-- A job says how long each artifact it keeps is kept
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-artifacts.mdx, "Retention").
-- +goose Up

-- The retention its job's file named when the run registered it; without one, the installation's, as it stands.
ALTER TABLE run_artifacts ADD COLUMN retention_seconds integer CHECK (retention_seconds > 0);

-- +goose StatementBegin
-- run_artifact_held is whether a delivery holds a run's artifact, which then outlives its retention: an image root's
-- artifact, by the run its delivery recorded in images, while that delivery runs or is the one a living environment's
-- images were last published by; and a bucket root's, by the run recorded in buckets, likewise.
CREATE FUNCTION run_artifact_held(artifact_run_id uuid, artifact_name text) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM job_runs r JOIN deliveries d ON d.repo_id = r.repo_id, jsonb_path_query(d.images, '$.roots[*]') root
        WHERE r.id = artifact_run_id AND root -> 'artifact' ->> 'name' = artifact_name AND (root -> 'artifact' ->> 'runNumber')::bigint = r.number
            AND (d.ended_at IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.images_delivery_id = d.id AND e.deleted_at IS NULL)))
        OR EXISTS (
        SELECT 1 FROM job_runs r JOIN deliveries d ON d.repo_id = r.repo_id, jsonb_path_query(d.buckets, '$.roots[*]') root
        WHERE r.id = artifact_run_id AND root -> 'artifact' ->> 'name' = artifact_name AND (root -> 'artifact' ->> 'runNumber')::bigint = r.number
            AND (d.ended_at IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.buckets_delivery_id = d.id AND e.deleted_at IS NULL)))
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION run_artifact_held(uuid, text);
ALTER TABLE run_artifacts DROP COLUMN retention_seconds;
