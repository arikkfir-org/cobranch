-- ClaimTask claims the queued task that has waited longest and that no controller holds, until lease_until, with what
-- its pod starts from: its organization's slug, its agent's model and secrets, whether the catalog holds that model,
-- and the secret that holds the key of its agent's provider.
-- name: ClaimTask :one
WITH claimed AS (
    SELECT t.id FROM agent_tasks t LEFT JOIN agent_task_pods p ON p.task_id = t.id
    WHERE t.state = 'queued' AND coalesce(p.lease_until, t.created_at) <= now()
    ORDER BY coalesce(p.lease_until, t.created_at)
    LIMIT 1
    FOR UPDATE OF t SKIP LOCKED
), leased AS (
    INSERT INTO agent_task_pods (task_id, lease_until) SELECT id, @lease_until::timestamptz FROM claimed
    ON CONFLICT (task_id) DO UPDATE SET lease_until = excluded.lease_until
    RETURNING task_id, attempt
)
SELECT t.id, t.org_id, t.number, t.agent_id, o.slug AS org_slug, a.provider, a.model, a.image, a.secrets, mp.secret_id AS key_secret_id,
    EXISTS (SELECT FROM model_catalog c WHERE c.provider = a.provider AND c.model = a.model) AS cataloged,
    leased.attempt
FROM leased JOIN agent_tasks t ON t.id = leased.task_id JOIN agents a ON a.principal_id = t.agent_id
JOIN organizations o ON o.id = t.org_id LEFT JOIN model_providers mp ON mp.org_id = t.org_id AND mp.provider = a.provider;

-- TaskToStart finds a task that runs or waits, with what its pod starts from, as ClaimTask answers it: the controller
-- starts its pod again.
-- name: TaskToStart :one
SELECT t.id, t.org_id, t.number, t.agent_id, o.slug AS org_slug, a.provider, a.model, a.image, a.secrets, mp.secret_id AS key_secret_id,
    EXISTS (SELECT FROM model_catalog c WHERE c.provider = a.provider AND c.model = a.model) AS cataloged,
    p.attempt
FROM agent_tasks t JOIN agent_task_pods p ON p.task_id = t.id JOIN agents a ON a.principal_id = t.agent_id
JOIN organizations o ON o.id = t.org_id LEFT JOIN model_providers mp ON mp.org_id = t.org_id AND mp.provider = a.provider
WHERE t.id = $1 AND t.state IN ('running', 'waiting');

-- DeferTask puts a queued task off until a time: it waits for room in its organization's quota.
-- name: DeferTask :exec
UPDATE agent_task_pods SET lease_until = @until::timestamptz WHERE task_id = @task_id;

-- MarkTaskRunning marks a queued task running, as its first pod starts, and answers its organization, number, agent,
-- and kind, repository and head, for a review task's branches; no row when it is no longer queued.
-- name: MarkTaskRunning :one
UPDATE agent_tasks SET state = 'running', started_at = now() WHERE id = $1 AND state = 'queued'
RETURNING org_id, number, agent_id, kind, repo_id, sha;

-- LeaseTaskRestart claims a running or waiting task whose newest pod is attempt, for one controller to start its next
-- pod, until a time; no row when another controller holds it, or started its next pod already. The row's lock makes
-- the claims of controllers that race for it take turns, and the one that waited sees the other's lease.
-- name: LeaseTaskRestart :one
UPDATE agent_task_pods SET lease_until = @lease_until::timestamptz
WHERE task_id = @task_id AND attempt = @attempt AND coalesce(lease_until, '-infinity') <= now()
RETURNING task_id;

-- RecordTaskPod records that a task's pod numbered attempt started now, which ends a stop. What the pod before waited
-- for is forgotten: each pod says only its own.
-- name: RecordTaskPod :exec
UPDATE agent_task_pods SET attempt = @attempt, pod_started_at = now(), lease_until = NULL, stopped_at = NULL,
    wait_since = NULL, wait_reason = '', wait_error = '', wait_fails_at = NULL, wait_stalled_at = NULL
WHERE task_id = @task_id;

-- StopTaskPod records that the controller stops a waiting task's pod numbered attempt, and answers whether it does: no
-- row when the task no longer waits, its pod stopped already, or a newer pod took attempt's place. A stopped pod waits
-- for nothing: what it waited for is forgotten, which says it resumed.
-- name: StopTaskPod :one
UPDATE agent_task_pods p SET stopped_at = now(), stop_count = p.stop_count + 1,
    wait_since = NULL, wait_reason = '', wait_error = '', wait_fails_at = NULL, wait_stalled_at = NULL
FROM agent_tasks t
WHERE p.task_id = @task_id AND p.attempt = @attempt AND t.id = p.task_id AND t.state = 'waiting' AND p.stopped_at IS NULL
RETURNING p.task_id;

-- KeepTaskPodWait keeps what a running or waiting task's newest pod, numbered attempt, waits for, as KeepRunPodWait
-- keeps a run's, or forgets it when since is null: its fails_at is when the task fails if its pod still waits. No row
-- when the task ended, or a newer pod took attempt's place.
-- name: KeepTaskPodWait :exec
UPDATE agent_task_pods p SET wait_since = sqlc.narg(since)::timestamptz, wait_reason = @reason, wait_error = @error,
    wait_fails_at = sqlc.narg(fails_at)::timestamptz, wait_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(p.wait_stalled_at, now()) END
FROM agent_tasks t
WHERE p.task_id = @task_id AND p.attempt = @attempt AND t.id = p.task_id AND t.state IN ('running', 'waiting');

-- FailTask ends a task that hasn't ended Failed, for reason, and answers its organization, number and agent, and the
-- kind, repository and head of what it works on; no row when it had ended already.
-- name: FailTask :one
UPDATE agent_tasks SET state = 'failed', reason = @reason, summary = '', ended_at = now()
WHERE id = @id AND state IN ('queued', 'running', 'waiting')
RETURNING org_id, number, agent_id, kind, repo_id, sha;

-- ActiveTasks lists the tasks that run or wait in the pods the controller started, with their newest pod, when their
-- newest token was issued, when they last changed state, whether their pod stopped while they wait, what is kept of
-- their pod waiting for the cluster, and whether someone posted in their thread since they last changed state.
-- name: ActiveTasks :many
SELECT t.id, t.org_id, t.number, t.state, coalesce(t.started_at, t.created_at)::timestamptz AS started_at, p.attempt,
    coalesce(p.pod_started_at, t.created_at)::timestamptz AS pod_started_at,
    coalesce((SELECT max(k.created_at) FROM agent_task_tokens k WHERE k.task_id = t.id), 'epoch')::timestamptz AS token_at,
    s.state_at, (p.stopped_at IS NOT NULL)::boolean AS stopped, p.stop_count, p.wait_since, p.wait_reason, p.wait_stalled_at,
    EXISTS (
        SELECT 1 FROM chat_messages m
        WHERE m.thread_id = t.thread_id AND m.created_at > s.state_at AND m.deleted_at IS NULL
            AND m.task_id IS DISTINCT FROM t.id
    ) AS answered
FROM agent_tasks t JOIN agent_task_pods p ON p.task_id = t.id
CROSS JOIN LATERAL (
    SELECT coalesce(max(e.created_at), t.started_at, t.created_at)::timestamptz AS state_at
    FROM agent_task_entries e WHERE e.task_id = t.id AND e.kind = 'state'
) s
WHERE t.state IN ('running', 'waiting');

-- TaskStates answers the states of those of ids that are tasks.
-- name: TaskStates :many
SELECT id, state FROM agent_tasks WHERE id = ANY(@ids::uuid[]);
