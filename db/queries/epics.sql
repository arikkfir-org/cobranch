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

-- EpicOrder lists the issues of an epic in the order people set by hand. Those nobody placed come last, by number.
-- name: EpicOrder :many
SELECT i.id FROM issues i LEFT JOIN epic_orders eo ON eo.epic_id = i.epic_id
WHERE i.epic_id = @epic_id::uuid
ORDER BY array_position(eo.issue_ids, i.id) NULLS LAST, i.number;

-- SaveEpicOrder sets the order of an epic's issues.
-- name: SaveEpicOrder :exec
INSERT INTO epic_orders (epic_id, org_id, issue_ids) VALUES (@epic_id, @org_id, @issue_ids::uuid[])
ON CONFLICT (epic_id) DO UPDATE SET issue_ids = excluded.issue_ids, updated_at = now();
