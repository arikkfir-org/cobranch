-- InsertSettingsFile records a /cobranch.yaml a push brought to a branch tip, unless a push recorded the same one. One
-- recorded as failing, which a later release parses, takes the later parse: a file with a key an earlier release didn't
-- know then reads as written once it reaches main. A file recorded as parsed stays as it was.
-- name: InsertSettingsFile :batchexec
INSERT INTO settings_files (repo_id, blob, org_id, settings, error)
VALUES (@repo_id, @blob, @org_id, @settings, @error)
ON CONFLICT (repo_id, blob) DO UPDATE SET settings = EXCLUDED.settings, error = EXCLUDED.error
WHERE settings_files.error <> '' AND EXCLUDED.error = '';

-- SetBranchSettings names the /cobranch.yaml at a live branch's head: none with a null blob.
-- name: SetBranchSettings :batchexec
UPDATE branches SET settings_blob = sqlc.narg(blob)::text WHERE repo_id = @repo_id AND name = @name AND archived_at IS NULL;

-- BranchSettings finds a live branch's head and the /cobranch.yaml there: what it says or why it doesn't parse, both
-- null without one.
-- name: BranchSettings :one
SELECT b.head, f.settings, f.error
FROM branches b LEFT JOIN settings_files f ON f.repo_id = b.repo_id AND f.blob = b.settings_blob
WHERE b.repo_id = @repo_id AND b.name = @name AND b.archived_at IS NULL;

-- SettingsFile reads a /cobranch.yaml a push recorded: what it says or why it doesn't parse.
-- name: SettingsFile :one
SELECT settings, error FROM settings_files WHERE repo_id = @repo_id AND blob = @blob;

-- PrincipalStanding finds what a principal is and whether they are a member of an organization.
-- name: PrincipalStanding :one
SELECT p.kind, EXISTS (SELECT 1 FROM memberships m WHERE m.org_id = @org_id AND m.user_id = p.id)::boolean AS member
FROM principals p WHERE p.id = @id;

-- RepositoryRolePermissions finds the permissions of a built-in repository role by name.
-- name: RepositoryRolePermissions :one
SELECT permissions FROM roles WHERE scope = 'repository' AND name = @name AND built_in;

-- name: JobPrincipal :one
SELECT principal_id FROM jobs WHERE repo_id = @repo_id AND name = @name;

-- InsertJob makes a job of a repository a principal of its organization.
-- name: InsertJob :exec
WITH principal AS (
    INSERT INTO principals (id, kind, display_name, created_at, org_id) VALUES (@id, 'job', @name, now(), @org_id)
)
INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES (@id, @org_id, @repo_id, @name);

-- LockRunQueue locks the repository's run counter, making it first, to the end of the transaction: runs are queued for
-- one repository at a time, so two changes that reach a commit at once can't both find no run of a job there. Every
-- transaction that locks a run or an annotation, or may queue runs, takes it first, before it locks a run, an
-- annotation or a branch, so that those transactions never wait for each other in a circle.
-- name: LockRunQueue :exec
INSERT INTO run_numbers (repo_id, last) VALUES (@repo_id, 0)
ON CONFLICT (repo_id) DO UPDATE SET last = run_numbers.last;

-- LockRunQueueOfRun takes LockRunQueue's lock for the repository of run @run_id, for a transaction that starts or ends
-- the run and so may queue the runs its annotation triggers; none when there is no such run.
-- name: LockRunQueueOfRun :exec
INSERT INTO run_numbers (repo_id, last) SELECT repo_id, 0 FROM job_runs WHERE id = @run_id
ON CONFLICT (repo_id) DO UPDATE SET last = run_numbers.last;

-- NextRunNumber counts a repository's runs on by one.
-- name: NextRunNumber :one
INSERT INTO run_numbers (repo_id, last) VALUES (@repo_id, 1)
ON CONFLICT (repo_id) DO UPDATE SET last = run_numbers.last + 1
RETURNING last;

-- SupersedeRuns cancels a job's runs that haven't ended on a ref at other commits than one, and answers the commit of
-- each: those in no queue, unless the new run is in a queue, and those waiting for a member, which aren't in their queue
-- yet. A run in a queue waits its turn, and is never superseded.
-- name: SupersedeRuns :many
UPDATE job_runs SET state = 'cancelled', reason = @reason, ended_at = now(), lease_until = NULL
WHERE job_id = @job_id AND state IN ('waiting', 'queued', 'running') AND ref = @ref AND sha <> @sha
  AND (state = 'waiting' OR (queue IS NULL AND sqlc.narg(superseding_queue)::text IS NULL))
RETURNING id, sha;

-- QueueHoldsRuns reports whether a queue of a repository has a run that is queued or running: one a run joining it now
-- waits for.
-- name: QueueHoldsRuns :one
SELECT EXISTS (SELECT 1 FROM job_runs WHERE repo_id = @repo_id AND queue = @queue::text AND state IN ('queued', 'running'))::boolean;

-- ActiveRunAt finds a job's newest run at a commit that hasn't ended, locked until the transaction ends.
-- name: ActiveRunAt :one
SELECT id, state FROM job_runs WHERE job_id = @job_id AND sha = @sha AND state IN ('waiting', 'queued', 'running')
ORDER BY number DESC LIMIT 1
FOR UPDATE;

-- LiveRunAt finds a job's newest run at a commit that is queued or running.
-- name: LiveRunAt :one
SELECT id FROM job_runs WHERE job_id = @job_id AND sha = @sha AND state IN ('queued', 'running')
ORDER BY number DESC LIMIT 1;

-- InsertRun records a run, in the queue its definition names, if any. It is queued at the time it is recorded rather
-- than when its transaction began: every transaction that queues runs holds the repository's run lock, so a queue's
-- runs join it in the order of their queued_at.
-- name: InsertRun :exec
INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, cause_run_id, definition, state, reason, ended_at,
                      attempt, rerun_of, started_by, queue, queued_at)
VALUES (@id, @org_id, @repo_id, @number, @job_id, @sha, @ref, @trigger, @cause_run_id, @definition, @state, @reason,
        CASE WHEN @state::text IN ('succeeded', 'failed', 'cancelled') THEN now() END, @attempt, @rerun_of, @started_by,
        sqlc.narg(queue)::text, clock_timestamp());

-- RunChainHasJob reports whether a job ran in a chain of runs: the run named, the run whose annotation triggered it,
-- and so on back.
-- name: RunChainHasJob :one
WITH RECURSIVE chain (id, job_id, cause_run_id) AS (
    SELECT s.id, s.job_id, s.cause_run_id FROM job_runs s WHERE s.id = sqlc.arg(cause_run_id)::uuid
    UNION
    SELECT r.id, r.job_id, r.cause_run_id FROM job_runs r JOIN chain c ON r.id = c.cause_run_id
)
SELECT EXISTS (SELECT 1 FROM chain WHERE chain.job_id = sqlc.arg(job)::uuid)::boolean;

-- LiveBranchesAt lists the names of a repository's live branches whose head is a commit.
-- name: LiveBranchesAt :many
SELECT name FROM branches WHERE repo_id = @repo_id AND head = @sha AND archived_at IS NULL ORDER BY name;

-- HeadPusher finds who pushed a ref to its head: the newest push of the repository that moved the ref there, or, for
-- an annotated tag, whose update is to the tag's own object, to a tag that names that commit. No row when none did; a
-- null pusher when they are gone.
-- name: HeadPusher :one
SELECT pusher_id FROM pushes
WHERE repo_id = @repo_id
  AND (ref_updates @> jsonb_build_array(jsonb_build_object('name', @ref::text, 'new', @head::text))
       OR (ref_updates @> jsonb_build_array(jsonb_build_object('name', @ref::text)) AND peeled ->> @ref::text = @head::text))
ORDER BY committed_at DESC
LIMIT 1;

-- NextAttempt counts on the attempts of the runs that started from a first run: the run named and its re-runs.
-- name: NextAttempt :one
SELECT (max(attempt) + 1)::integer FROM job_runs WHERE id = @first_run_id OR rerun_of = @first_run_id;

-- ScheduledSettings lists the live repositories of live organizations whose default branch's /cobranch.yaml declares a
-- job with a schedule, with that branch's head and what the file says.
-- name: ScheduledSettings :many
SELECT b.repo_id, b.org_id, b.head, f.settings
FROM branches b JOIN settings_files f ON f.repo_id = b.repo_id AND f.blob = b.settings_blob
    JOIN organizations o ON o.id = b.org_id AND o.deleting_at IS NULL
    JOIN repositories r ON r.id = b.repo_id AND r.deleting_at IS NULL
WHERE b.name = @branch AND b.archived_at IS NULL AND jsonb_path_exists(f.settings, '$.jobs[*].on.schedule');

-- InsertScheduleSlot records that a job's schedule fired for a slot, unless a controller recorded it first: no row
-- then.
-- name: InsertScheduleSlot :one
INSERT INTO schedule_slots (repo_id, job_name, slot, org_id) VALUES (@repo_id, @job_name, @slot, @org_id)
ON CONFLICT DO NOTHING
RETURNING slot;

-- DeleteScheduleSlots deletes the slots before a time, which no controller queues again.
-- name: DeleteScheduleSlots :execrows
DELETE FROM schedule_slots WHERE slot < @before;

-- RunsOf lists a page of a repository's runs, newest first, before run number before (0 for the newest), each with its
-- job's name, who started it and who caused it: who started it, else its trigger's actor.
-- Each filter left empty keeps every run: the commit, the job's name, the ref, the branch's row, whose runs are
-- those on its name queued since its creation and before another branch took the name, the states, and a query that the job's name or the branch or tag holds, ignoring
-- case, or that the commit starts with.
-- name: RunsOf :many
SELECT sqlc.embed(r), j.name AS job_name, p.display_name AS started_by_name, p.username AS started_by_username, c.id AS caused_by_id,
    c.display_name AS caused_by_name, c.username AS caused_by_username, c.kind AS caused_by_kind
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id LEFT JOIN principals p ON p.id = r.started_by
  LEFT JOIN principals c ON c.id = coalesce(r.started_by, (r.trigger->>'actor')::uuid)
WHERE r.repo_id = @repo_id AND (@before::bigint = 0 OR r.number < @before::bigint)
  AND (@sha::text = '' OR r.sha = @sha::text)
  AND (@job_name::text = '' OR j.name = @job_name::text)
  AND (@ref::text = '' OR r.ref = @ref::text)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM branches b
    WHERE b.id = sqlc.narg(branch_id)::uuid AND b.repo_id = r.repo_id AND r.ref = 'refs/heads/' || b.name
      AND r.queued_at >= b.created_at AND NOT EXISTS (SELECT 1 FROM branches n
        WHERE n.repo_id = b.repo_id AND n.name = b.name AND n.created_at > b.created_at AND n.created_at <= r.queued_at)))
  AND (cardinality(@states::text[]) = 0 OR r.state = ANY(@states::text[]))
  AND (@query::text = '' OR strpos(lower(j.name), lower(@query::text)) > 0
    OR strpos(lower(regexp_replace(r.ref, '^refs/(heads|tags)/', '')), lower(@query::text)) > 0
    OR left(r.sha, length(@query::text)) = lower(@query::text))
ORDER BY r.number DESC
LIMIT @lim;

-- CountRuns counts a repository's runs that RunsOf's filters keep.
-- name: CountRuns :one
SELECT count(*)
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id
WHERE r.repo_id = @repo_id
  AND (@sha::text = '' OR r.sha = @sha::text)
  AND (@job_name::text = '' OR j.name = @job_name::text)
  AND (@ref::text = '' OR r.ref = @ref::text)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM branches b
    WHERE b.id = sqlc.narg(branch_id)::uuid AND b.repo_id = r.repo_id AND r.ref = 'refs/heads/' || b.name
      AND r.queued_at >= b.created_at AND NOT EXISTS (SELECT 1 FROM branches n
        WHERE n.repo_id = b.repo_id AND n.name = b.name AND n.created_at > b.created_at AND n.created_at <= r.queued_at)))
  AND (cardinality(@states::text[]) = 0 OR r.state = ANY(@states::text[]))
  AND (@query::text = '' OR strpos(lower(j.name), lower(@query::text)) > 0
    OR strpos(lower(regexp_replace(r.ref, '^refs/(heads|tags)/', '')), lower(@query::text)) > 0
    OR left(r.sha, length(@query::text)) = lower(@query::text));

-- RunByNumber finds one of a repository's runs by number, as RunsOf lists it.
-- name: RunByNumber :one
SELECT sqlc.embed(r), j.name AS job_name, p.display_name AS started_by_name, p.username AS started_by_username, c.id AS caused_by_id,
    c.display_name AS caused_by_name, c.username AS caused_by_username, c.kind AS caused_by_kind
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id LEFT JOIN principals p ON p.id = r.started_by
  LEFT JOIN principals c ON c.id = coalesce(r.started_by, (r.trigger->>'actor')::uuid)
WHERE r.repo_id = @repo_id AND r.number = @number;

-- RunTasks finds the tasks the runs of run_ids are, by run, with their numbers: an agent's job's run has one, once it
-- is assigned.
-- name: RunTasks :many
SELECT run_id::uuid AS run_id, number FROM agent_tasks WHERE run_id = ANY (@run_ids::uuid[]);

-- RunSteps lists the steps the controller kept of an ended run, in the order they ran.
-- name: RunSteps :many
SELECT * FROM job_run_steps WHERE run_id = $1 ORDER BY position;

-- RunAhead finds the number of the run a queued run of a queue waits for: the queued run of its queue that joined it
-- just before, or else the one running. No row when none is ahead of it.
-- name: RunAhead :one
SELECT a.number FROM job_runs a
WHERE a.repo_id = @repo_id AND a.queue = @queue::text AND a.id <> @id
  AND (a.state = 'running' OR (a.state = 'queued' AND (a.queued_at, a.number) < (@queued_at::timestamptz, @number::bigint)))
ORDER BY a.state = 'queued' DESC, a.queued_at DESC, a.number DESC
LIMIT 1;

-- RunForUpdate finds a run by number with its job's name, and locks it until the transaction ends.
-- name: RunForUpdate :one
SELECT sqlc.embed(r), j.name AS job_name
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id
WHERE r.repo_id = @repo_id AND r.number = @number
FOR UPDATE OF r;

-- EndRun ends a run that hasn't ended: cancelled or failed, with the reason.
-- name: EndRun :exec
UPDATE job_runs SET state = @state::text, reason = @reason, ended_at = now(), lease_until = NULL WHERE id = @id;

-- StartWaitingRun queues a waiting run for whoever started it, at the back of its queue if it is in one.
-- name: StartWaitingRun :exec
UPDATE job_runs SET state = 'queued', reason = '', started_by = @started_by, queued_at = clock_timestamp() WHERE id = @id AND state = 'waiting';

-- name: PrincipalName :one
SELECT display_name FROM principals WHERE id = $1;

-- name: RunNumber :one
SELECT number FROM job_runs WHERE id = $1;
