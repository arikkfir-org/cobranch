-- Run artifacts: the directories a job keeps of its run, each as one archive in the object store
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-artifacts.mdx).
-- +goose Up

-- An artifact of a run, by name. The run registers it before it uploads the archive; the controller keeps it as it ends
-- the run, or deletes it. History, as a run's steps are, so not audited.
CREATE TABLE run_artifacts (
    run_id uuid NOT NULL REFERENCES job_runs (id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name <> ''),
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    save_on_failures boolean NOT NULL DEFAULT false,
    kept boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, name)
);

SELECT open_to_visitors('run_artifacts', 'run_id IN (SELECT id FROM job_runs)');

-- +goose Down
-- Rolling back forgets the runs' artifacts; their archives stay in the object store until its upkeep.
DROP TABLE run_artifacts;
