-- ID tokens for runs: how many a run was issued
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-id-tokens.mdx, "Data model").
-- +goose Up

-- A run counts the ID tokens it was issued, which its page shows; each is an event too, run.id_token_issued, about
-- the run, with its audience, which the hourly limit counts.
ALTER TABLE job_runs ADD COLUMN id_tokens_issued integer NOT NULL DEFAULT 0;

-- +goose Down
-- Rolling back forgets the counts; the events stay.
ALTER TABLE job_runs DROP COLUMN id_tokens_issued;
