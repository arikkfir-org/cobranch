-- A mirror's lag (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx,
-- "API, data and events"): how long its remote has lacked what its repository holds, which the mirror worker's metrics
-- report.
-- +goose Up

-- behind_since is when the mirror fell behind its repository: when it was added or aimed elsewhere, or at the first
-- change to the repository's refs since the last sync that carried them all. NULL while its remote holds what the
-- repository holds.
ALTER TABLE mirrors ADD COLUMN behind_since timestamptz DEFAULT now();
UPDATE mirrors SET behind_since = NULL WHERE wanted_generation <= synced_generation;

-- +goose Down
ALTER TABLE mirrors DROP COLUMN behind_since;
