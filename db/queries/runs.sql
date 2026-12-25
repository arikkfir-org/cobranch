-- RunTokenByHash finds the token of a run that hasn't ended by its hash, with the run's organization, repository and
-- what its job declared it may do, and the job it acts as. A run's pod may use its token before the controller marks
-- the run running: the token is recorded first.
-- name: RunTokenByHash :one
SELECT t.run_id, t.hint, t.created_at, t.expires_at, t.last_used_at, r.org_id, r.repo_id,
       coalesce(r.definition -> 'permissions', '[]'::jsonb)::jsonb AS permissions, sqlc.embed(p)
FROM run_tokens t JOIN job_runs r ON r.id = t.run_id JOIN principals p ON p.id = r.job_id
WHERE t.token_hash = $1 AND r.state IN ('queued', 'running');

-- name: TouchRunToken :exec
UPDATE run_tokens SET last_used_at = @used_at::timestamptz WHERE run_id = @run_id;

-- ClaimRun claims the queued run of a pod or a script that has waited longest and that no controller holds, until
-- lease_until, with its job's name and its repository's and organization's slugs. A run in a queue waits its turn: it
-- is claimed only while no run of its queue runs, and none that joined the queue before it is still queued, claimed or
-- not.
-- name: ClaimRun :one
WITH claimed AS (
    SELECT r.id FROM job_runs r
    WHERE r.state = 'queued' AND coalesce(r.lease_until, r.queued_at) <= now()
      AND (r.queue IS NULL OR NOT EXISTS (SELECT 1 FROM job_runs a
        WHERE a.repo_id = r.repo_id AND a.queue = r.queue AND a.id <> r.id
          AND (a.state = 'running' OR (a.state = 'queued' AND (a.queued_at, a.number) < (r.queued_at, r.number)))))
    ORDER BY coalesce(r.lease_until, r.queued_at)
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE job_runs r SET lease_until = @lease_until::timestamptz
FROM claimed, jobs j, repositories repo, organizations o
WHERE r.id = claimed.id AND j.principal_id = r.job_id AND repo.id = r.repo_id AND o.id = r.org_id
RETURNING r.id, r.org_id, r.repo_id, r.number, r.job_id, r.sha, r.ref, r.trigger, r.definition, r.queued_at,
    j.name AS job_name, repo.slug AS repo_slug, o.slug AS org_slug, r.start_failed_at, r.start_attempt_count;

-- DeferRun puts a queued run off until a time, with why: it waits for room, or for a run. It answers the run's commit and its job's
-- name; no row when the run is no longer queued. A start that got this far didn't fail, so a failed start is forgotten.
-- name: DeferRun :one
UPDATE job_runs r SET lease_until = @until::timestamptz, reason = @reason, start_failed_at = NULL, start_attempt_count = 0,
    start_error = '', start_stalled_at = NULL
FROM jobs j
WHERE r.id = @id AND r.state = 'queued' AND j.principal_id = r.job_id
RETURNING r.id, r.org_id, r.repo_id, r.job_id, r.sha, j.name AS job_name;

-- FailRunStart keeps a queued run's failed start: what members read of it, the error, since when and how often it
-- failed, and when it is tried again; stalled marks it stalled from now, once. It answers the run's commit and its
-- job's name; no row when the run is no longer queued.
-- name: FailRunStart :one
UPDATE job_runs r SET lease_until = @retry_at::timestamptz, reason = @reason, start_failed_at = @since::timestamptz,
    start_attempt_count = @attempt_count, start_error = @error,
    start_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(r.start_stalled_at, now()) END
FROM jobs j
WHERE r.id = @id AND r.state = 'queued' AND j.principal_id = r.job_id
RETURNING r.id, r.org_id, r.repo_id, r.job_id, r.sha, j.name AS job_name;

-- MarkRunRunning marks a queued run running, as its pod starts, and answers its commit and its job's name; no row when
-- the run is no longer queued.
-- name: MarkRunRunning :one
UPDATE job_runs r SET state = 'running', reason = '', started_at = now(), lease_until = NULL
FROM jobs j
WHERE r.id = @id AND r.state = 'queued' AND j.principal_id = r.job_id
RETURNING r.id, r.org_id, r.repo_id, r.job_id, r.sha, j.name AS job_name;

-- KeepRunStepsStart keeps when a run's first step started, unless it kept that already.
-- name: KeepRunStepsStart :exec
UPDATE job_runs SET steps_started_at = $2 WHERE id = $1 AND steps_started_at IS NULL;

-- KeepRunPodWait keeps what a running run's pod waits for, as FailRunStart keeps a queued run's failed start, or
-- forgets it when since is null: its retry_at is when the run fails if its pod still waits. It answers the run's
-- commit and its job's name; no row when the run no longer runs.
-- name: KeepRunPodWait :one
UPDATE job_runs r SET lease_until = sqlc.narg(retry_at)::timestamptz, reason = @reason, start_failed_at = sqlc.narg(since)::timestamptz,
    start_attempt_count = 0, start_error = @error,
    start_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(r.start_stalled_at, now()) END
FROM jobs j
WHERE r.id = @id AND r.state = 'running' AND j.principal_id = r.job_id
RETURNING r.id, r.org_id, r.repo_id, r.job_id, r.sha, j.name AS job_name;

-- InsertRunToken records a run's token, replacing the one a controller that failed partway made.
-- name: InsertRunToken :exec
INSERT INTO run_tokens (run_id, token_hash, hint, expires_at) VALUES (@run_id, @token_hash, @hint, @expires_at)
ON CONFLICT (run_id) DO UPDATE SET token_hash = excluded.token_hash, hint = excluded.hint, created_at = now(),
    expires_at = excluded.expires_at, last_used_at = NULL;

-- FinishRun ends a run that hasn't ended, as it ended, and answers its commit and its job's name; no row when it had
-- ended already.
-- name: FinishRun :one
UPDATE job_runs r SET state = @state::text, reason = @reason, ended_at = now(), lease_until = NULL
FROM jobs j
WHERE r.id = @id AND r.state IN ('queued', 'running') AND j.principal_id = r.job_id
RETURNING r.id, r.org_id, r.repo_id, r.job_id, r.sha, j.name AS job_name;

-- FinishReportedRuns ends the webhook runs of a job at a commit that haven't ended as their receiver reported through
-- the job's own annotation, Successful or Failed, and answers them. A queued one ends too: the controller records its
-- token before it posts it, so its receiver may report before the controller sees the 2xx and marks it running.
-- name: FinishReportedRuns :many
UPDATE job_runs r SET state = @state::text, reason = @reason, started_at = coalesce(r.started_at, now()), ended_at = now(),
    lease_until = NULL
FROM jobs j
WHERE r.job_id = @job_id AND r.repo_id = @repo_id AND r.sha = @sha AND r.state IN ('queued', 'running')
    AND r.definition -> 'webhook' IS NOT NULL AND j.principal_id = r.job_id AND j.name = @name
RETURNING r.id;

-- DeleteRunToken deletes a run's token: the run ended.
-- name: DeleteRunToken :exec
DELETE FROM run_tokens WHERE run_id = $1;

-- DeleteDeadRunTokens deletes the tokens of runs that ended another way than the controller ending them (a member
-- cancelled them, or a newer run superseded them), and those that expired.
-- name: DeleteDeadRunTokens :execrows
DELETE FROM run_tokens t USING job_runs r
WHERE r.id = t.run_id AND (r.state NOT IN ('queued', 'running') OR t.expires_at <= now());

-- RunningRuns lists the runs of pods and scripts that run, with what the controller follows each by.
-- name: RunningRuns :many
SELECT id, org_id, repo_id, number, started_at, definition, reason, start_failed_at, start_stalled_at, steps_started_at FROM job_runs
WHERE state = 'running' AND definition -> 'webhook' IS NULL AND definition -> 'agent' IS NULL
ORDER BY started_at;

-- RunningWebhookRuns lists the webhook runs that run, waiting for their receivers to report.
-- name: RunningWebhookRuns :many
SELECT id, org_id, repo_id, number, started_at, definition, reason, start_failed_at, start_stalled_at, steps_started_at FROM job_runs
WHERE state = 'running' AND definition -> 'webhook' IS NOT NULL
ORDER BY started_at;

-- RunsStanding finds those of ids that are runs, with where each stands and its repository.
-- name: RunsStanding :many
SELECT id, repo_id, state, ended_at FROM job_runs WHERE id = ANY(@ids::uuid[]);

-- OrganizationsAmong answers which of ids are organizations still.
-- name: OrganizationsAmong :many
SELECT id FROM organizations WHERE id = ANY(@ids::uuid[]);

-- RepositoriesLeft answers which of ids are repositories still.
-- name: RepositoriesLeft :many
SELECT id FROM repositories WHERE id = ANY(@ids::uuid[]);

-- RunListed reports whether a repository's run is there still.
-- name: RunListed :one
SELECT EXISTS (SELECT 1 FROM job_runs WHERE id = @run_id AND repo_id = @repo_id);

-- name: DeleteRunSteps :exec
DELETE FROM job_run_steps WHERE run_id = $1;

-- InsertRunStep keeps one of a run's steps, at its position.
-- name: InsertRunStep :batchexec
INSERT INTO job_run_steps (run_id, position, name, state, exit_code, reason, started_at, ended_at)
VALUES (@run_id, @position, @name, @state, @exit_code, @reason, @started_at, @ended_at);

-- JobAgent finds the agent a job of the repository names, by its name in any case: the repository's own of that name
-- unless it is retired, and otherwise the organization's own.
-- name: JobAgent :one
SELECT a.principal_id, a.name, (a.repo_id IS NOT NULL)::boolean AS owned_by_repository
FROM agents a JOIN repositories r ON r.org_id = a.org_id
WHERE r.id = @repo_id AND lower(a.name) = lower(@name) AND a.retired_at IS NULL AND (a.repo_id = r.id OR a.repo_id IS NULL)
ORDER BY a.repo_id IS NULL LIMIT 1;

-- AgentRuns lists the runs of jobs that name agents that run, with where their tasks stand: no task once it is gone.
-- name: AgentRuns :many
SELECT r.id, r.org_id, r.repo_id, r.number, r.started_at, r.definition, t.number AS task_number, t.state AS task_state,
    t.summary AS task_summary, t.reason AS task_reason
FROM job_runs r LEFT JOIN agent_tasks t ON t.run_id = r.id
WHERE r.state = 'running' AND r.definition -> 'agent' IS NOT NULL
ORDER BY r.started_at;

-- CancelRunTask cancels a run's task that hasn't ended, as the run's job, for a reason, and answers it; no row when it
-- had ended.
-- name: CancelRunTask :one
UPDATE agent_tasks t SET state = 'cancelled', cancelled_by = r.job_id, ended_at = now(), reason = @reason
FROM job_runs r
WHERE r.id = @run_id AND t.run_id = r.id AND t.state IN ('queued', 'running', 'waiting')
RETURNING t.id, t.org_id, t.number, r.job_id;

-- CancelOrphanTasks cancels the jobs' tasks that haven't ended whose runs ended or are gone, as each task's job, and
-- answers them.
-- name: CancelOrphanTasks :many
UPDATE agent_tasks t SET state = 'cancelled', cancelled_by = t.assigned_by, ended_at = now(),
    reason = CASE WHEN r.state = 'cancelled' THEN 'Its run was cancelled.' ELSE 'Its run ended.' END
FROM agent_tasks o LEFT JOIN job_runs r ON r.id = o.run_id
WHERE o.id = t.id AND t.kind = 'job' AND t.state IN ('queued', 'running', 'waiting')
    AND (r.id IS NULL OR r.state NOT IN ('queued', 'running'))
RETURNING t.id, t.org_id, t.number, t.assigned_by;
