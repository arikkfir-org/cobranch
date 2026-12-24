-- Job queues: a job may name a queue of its repository, whose runs wait their turn instead of superseding each other,
-- one run of the queue at a time, in the order they joined it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/job-queues.mdx). A run keeps the queue its
-- definition named when it was queued; runs queued before this migration are in no queue, and behave as before.
-- +goose Up
ALTER TABLE job_runs ADD COLUMN queue text CHECK (queue <> '');

-- The runs of a queue that hold or wait for its turn, by when they joined it: what the controller's claim and a queued
-- run's reason read.
CREATE INDEX job_runs_queue ON job_runs (repo_id, queue, queued_at) WHERE queue IS NOT NULL AND state IN ('queued', 'running');

-- +goose Down
DROP INDEX job_runs_queue;
ALTER TABLE job_runs DROP COLUMN queue;
