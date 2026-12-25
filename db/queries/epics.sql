-- LockEpic locks an epic and reads its status and who set it. The lock leaves an issue free to join the epic meanwhile,
-- whose key takes a lock of its own on it: two transactions that each add an issue then don't wait for each other here
-- while each holds that lock.
-- name: LockEpic :one
SELECT org_id, status, status_origin FROM issues WHERE id = @id FOR NO KEY UPDATE;

-- EpicStatuses lists the statuses that the issues of an epic have, each once.
-- name: EpicStatuses :many
SELECT DISTINCT status FROM issues WHERE epic_id = @epic_id;

-- LockEpicIssues locks the issues of an epic, in the order of their IDs, and answers them.
-- name: LockEpicIssues :many
SELECT id FROM issues WHERE epic_id = @epic_id ORDER BY id FOR UPDATE;
