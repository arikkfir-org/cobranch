-- ClaimDelivery claims the queued delivery that has waited longest, that no controller holds and whose environment
-- isn't applying or deleting another, nor running another's Terraform roots, which may be applying, nor applying a
-- root of another, until lease_until, with its environment, its target and the slugs of its repository and
-- organization. A teardown's commit is empty.
-- name: ClaimDelivery :one
WITH claimed AS (
    SELECT d.id FROM deliveries d
    WHERE d.state = 'queued' AND coalesce(d.lease_until, d.queued_at) <= now()
      AND NOT EXISTS (SELECT 1 FROM deliveries a WHERE a.environment_id = d.environment_id AND (a.state IN ('applying', 'deleting')
          OR (a.state = 'rendering' AND a.kind = 'deliver' AND a.terraform IS NOT NULL)
          OR EXISTS (SELECT 1 FROM delivery_roots r WHERE r.delivery_id = a.id AND r.state = 'applying' AND r.lease_until > now())))
    ORDER BY coalesce(d.lease_until, d.queued_at)
    LIMIT 1
    FOR UPDATE OF d SKIP LOCKED
)
UPDATE deliveries d SET lease_until = @lease_until::timestamptz
FROM claimed, environments e, delivery_targets t, repositories repo, organizations o
WHERE d.id = claimed.id AND e.id = d.environment_id AND t.principal_id = e.target_id AND repo.id = d.repo_id AND o.id = d.org_id
RETURNING d.id, d.org_id, d.repo_id, d.number, d.environment_id, d.kind, coalesce(d.sha, '')::text AS sha, e.target_id, e.branch, d.tag,
    e.cluster_secret_id, e.namespace, e.service_account, t.name AS target_name, repo.slug AS repo_slug, o.slug AS org_slug, d.terraform, d.dry_run, d.images, d.buckets,
    d.start_failed_at, d.start_attempt_count;

-- CommitJobRuns lists the newest run of each job at a delivery's commit, by the job's name, with its state: what
-- a delivery of the commit waits for. None for a commit the environment already holds, whose jobs it passed when
-- it was first delivered.
-- name: CommitJobRuns :many
SELECT DISTINCT ON (r.job_id) j.name, r.state FROM job_runs r
JOIN jobs j ON j.principal_id = r.job_id
WHERE r.repo_id = @repo_id AND r.sha = @sha
  AND NOT EXISTS (SELECT 1 FROM environments e WHERE e.id = @environment_id AND e.revision = @sha)
ORDER BY r.job_id, r.number DESC;

-- CommitPushWaiting reports whether a push that moved a ref to a commit has yet to be processed: the commit's runs
-- aren't queued until it is.
-- name: CommitPushWaiting :one
SELECT EXISTS (SELECT 1 FROM pushes WHERE repo_id = @repo_id AND processed_at IS NULL
    AND ref_updates @> jsonb_build_array(jsonb_build_object('new', @sha::text)));

-- AwaitDeliveryJobs puts a claimed delivery back in the queue for wait_seconds, saying which of its commit's jobs it
-- waits for. A start that got this far didn't fail, so a failed start is forgotten.
-- name: AwaitDeliveryJobs :exec
UPDATE deliveries SET lease_until = now() + make_interval(secs => @wait_seconds::float8), reason = @reason, start_failed_at = NULL,
    start_attempt_count = 0, start_error = '', start_stalled_at = NULL
WHERE id = @id AND state = 'queued';

-- FailDeliveryStart keeps a queued delivery's failed start: what members read of it, the error, since when and how
-- often it failed, and when it is tried again; stalled marks it stalled from now, once. No row when the delivery is no
-- longer queued.
-- name: FailDeliveryStart :exec
UPDATE deliveries d SET lease_until = @retry_at::timestamptz, reason = @reason, start_failed_at = @since::timestamptz,
    start_attempt_count = @attempt_count, start_error = @error,
    start_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(d.start_stalled_at, now()) END
WHERE d.id = @id AND d.state = 'queued';

-- FailDeliveryRootStart keeps a waiting root's failed start, as FailDeliveryStart keeps a delivery's. No row when the
-- root no longer waits, or its delivery ended meanwhile: nothing starts that root any more.
-- name: FailDeliveryRootStart :exec
UPDATE delivery_roots r SET start_retry_at = @retry_at::timestamptz, reason = @reason, start_failed_at = @since::timestamptz,
    start_attempt_count = @attempt_count, start_error = @error,
    start_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(r.start_stalled_at, now()) END
WHERE r.id = @id AND r.state = 'waiting'
  AND EXISTS (SELECT 1 FROM deliveries d WHERE d.id = r.delivery_id AND d.ended_at IS NULL);

-- ForgetDeliveryRootStart forgets a root's failed start, once its pod started or the quota alone holds it back.
-- name: ForgetDeliveryRootStart :exec
UPDATE delivery_roots SET start_failed_at = NULL, start_attempt_count = 0, start_error = '', start_stalled_at = NULL, start_retry_at = NULL
WHERE id = @id AND start_failed_at IS NOT NULL;

-- KeepDeliveryRootPodWait keeps what a running root's pod waits for, as FailDeliveryRootStart keeps a waiting root's
-- failed start, or forgets it when since is null: its retry_at is when the root fails if its pod still waits. No row
-- when the root no longer runs, or its delivery ended meanwhile.
-- name: KeepDeliveryRootPodWait :exec
UPDATE delivery_roots r SET start_retry_at = sqlc.narg(retry_at)::timestamptz, reason = @reason, start_failed_at = sqlc.narg(since)::timestamptz,
    start_attempt_count = 0, start_error = @error,
    start_stalled_at = CASE WHEN @stalled::boolean THEN coalesce(r.start_stalled_at, now()) END
WHERE r.id = @id AND r.state = 'running'
  AND EXISTS (SELECT 1 FROM deliveries d WHERE d.id = r.delivery_id AND d.ended_at IS NULL);

-- SetDeliveryDryRun marks a claimed delivery dry: it observes its environment's roots and applies nothing.
-- name: SetDeliveryDryRun :exec
UPDATE deliveries SET dry_run = true WHERE id = @id;

-- SetEnvironmentDryRun records whether the delivery an environment's claim just started is dry, before it changes
-- anything: a teardown destroys nothing of an environment whose last delivery was.
-- name: SetEnvironmentDryRun :exec
UPDATE environments SET dry_run = @dry_run WHERE id = @id AND dry_run <> @dry_run;

-- PlannedTerraformRoots lists the Terraform roots of a delivery whose plan holds changes, by name.
-- name: PlannedTerraformRoots :many
SELECT name FROM delivery_terraform_roots WHERE delivery_id = @delivery_id AND state = 'planned' ORDER BY name;

-- SetEnvironmentDryObserved records what a look at an environment in dry mode found: whether its Terraform roots'
-- plans hold changes (a look at them), whether a tag it published lacks its image (a look at those), whether an
-- object it published is missing or changed (a look at those), or whether its
-- cluster differs from its render (a comparison); a side it doesn't name keeps what was last found of it. The
-- environment is in sync when no side drifted, its revision is still its branch's head and no delivery of it works or
-- waits. Drift found while no side had drifted makes a delivery of its branch's head due, which lists what differs
-- and applies nothing; it answers whether one is due.
-- name: SetEnvironmentDryObserved :one
UPDATE environments e SET
    terraform_drifted = coalesce(sqlc.narg(terraform_drifted)::boolean, e.terraform_drifted),
    kubernetes_drifted = coalesce(sqlc.narg(kubernetes_drifted)::boolean, e.kubernetes_drifted),
    images_drifted = coalesce(sqlc.narg(images_drifted)::boolean, e.images_drifted),
    buckets_drifted = coalesce(sqlc.narg(buckets_drifted)::boolean, e.buckets_drifted),
    terraform_observed_at = CASE WHEN sqlc.narg(terraform_drifted)::boolean IS NULL THEN e.terraform_observed_at ELSE now() END,
    images_observed_at = CASE WHEN sqlc.narg(images_drifted)::boolean IS NULL THEN e.images_observed_at ELSE now() END,
    buckets_observed_at = CASE WHEN sqlc.narg(buckets_drifted)::boolean IS NULL THEN e.buckets_observed_at ELSE now() END,
    retry_at = CASE WHEN NOT (e.terraform_drifted OR e.kubernetes_drifted OR e.images_drifted OR e.buckets_drifted)
            AND (coalesce(sqlc.narg(terraform_drifted)::boolean, false) OR coalesce(sqlc.narg(kubernetes_drifted)::boolean, false)
                OR coalesce(sqlc.narg(images_drifted)::boolean, false) OR coalesce(sqlc.narg(buckets_drifted)::boolean, false))
        THEN now() ELSE e.retry_at END,
    sync_status = CASE WHEN NOT coalesce(sqlc.narg(terraform_drifted)::boolean, e.terraform_drifted)
            AND NOT coalesce(sqlc.narg(kubernetes_drifted)::boolean, e.kubernetes_drifted)
            AND NOT coalesce(sqlc.narg(images_drifted)::boolean, e.images_drifted)
            AND NOT coalesce(sqlc.narg(buckets_drifted)::boolean, e.buckets_drifted)
            AND ((e.branch IS NULL AND e.tag_commit = e.revision) OR EXISTS (SELECT 1 FROM branches b WHERE b.repo_id = e.repo_id AND b.name = e.branch
                AND b.archived_at IS NULL AND b.head = e.revision))
            AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id
                AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting')) THEN 'synced' ELSE 'out_of_sync' END
WHERE e.id = @id
RETURNING (e.retry_at IS NOT NULL)::boolean AS due;

-- EnvironmentDryRun is whether an environment's last delivery was dry.
-- name: EnvironmentDryRun :one
SELECT dry_run FROM environments WHERE id = @id;

-- SetDeliveryTerraform keeps what a claimed delivery of a commit runs of Terraform, as its claim planned it.
-- name: SetDeliveryTerraform :exec
UPDATE deliveries SET terraform = @terraform WHERE id = @id;

-- SetDeliveryImages keeps the image roots a claimed delivery of a commit copies, as its claim planned them.
-- name: SetDeliveryImages :exec
UPDATE deliveries SET images = @images WHERE id = @id;

-- SetDeliveryBuckets keeps the bucket roots a claimed delivery of a commit publishes, as its claim planned them.
-- name: SetDeliveryBuckets :exec
UPDATE deliveries SET buckets = @buckets WHERE id = @id;

-- PlanDeliveryRoots records that a claimed delivery's roots are planned.
-- name: PlanDeliveryRoots :exec
UPDATE deliveries SET roots_planned = true WHERE id = @id;

-- DeleteDeliveryRoots forgets the roots an earlier claim of a delivery planned.
-- name: DeleteDeliveryRoots :exec
DELETE FROM delivery_roots WHERE delivery_id = @delivery_id;

-- InsertDeliveryRoot records one root a claim planned; a Helm root with its release, the release's namespace, how
-- long Helm waits for it, and whether the commit dropped it, so that the delivery uninstalls it, and its chart as the
-- root names it when it isn't the commit's.
-- name: InsertDeliveryRoot :exec
INSERT INTO delivery_roots (id, delivery_id, org_id, name, kind, position, depends_on, release_name, release_namespace, timeout_seconds,
    dropped, source_chart, source_repository, source_version)
VALUES (@id, @delivery_id, @org_id, @name, @kind, @position, @depends_on, sqlc.narg('release_name'), sqlc.narg('release_namespace'),
    sqlc.narg('timeout_seconds'), @dropped, @source_chart, @source_repository, @source_version);

-- HoldDeliveryRoots holds a rendering delivery whose roots are planned for a controller until lease_until, once no
-- controller holds it, and answers what ClaimDelivery does; no row when it no longer renders or a controller holds it.
-- name: HoldDeliveryRoots :one
UPDATE deliveries d SET lease_until = @lease_until::timestamptz
FROM environments e, delivery_targets t, repositories repo, organizations o
WHERE d.id = @id AND d.state = 'rendering' AND d.roots_planned AND coalesce(d.lease_until, d.queued_at) <= now()
  AND e.id = d.environment_id AND t.principal_id = e.target_id AND repo.id = d.repo_id AND o.id = d.org_id
RETURNING d.id, d.org_id, d.repo_id, d.number, d.environment_id, d.kind, coalesce(d.sha, '')::text AS sha, e.target_id, e.branch, d.tag,
    e.cluster_secret_id, e.namespace, e.service_account, t.name AS target_name, repo.slug AS repo_slug, o.slug AS org_slug, d.terraform, d.dry_run, d.images, d.buckets,
    d.start_failed_at, d.start_attempt_count;

-- ReleaseDeliveryRoots lets go of a rendering delivery a controller held to run its roots until held_until: no row
-- once another controller holds it.
-- name: ReleaseDeliveryRoots :exec
UPDATE deliveries SET lease_until = NULL WHERE id = @id AND state = 'rendering' AND lease_until = @held_until::timestamptz;

-- KeepDeliveryLease holds a delivery a controller holds until held_until, to run its roots or apply it, until
-- lease_until instead: no row once another controller holds it, or it no longer renders or applies.
-- name: KeepDeliveryLease :execrows
UPDATE deliveries SET lease_until = @lease_until::timestamptz
WHERE id = @id AND state IN ('rendering', 'applying') AND lease_until = @held_until::timestamptz;

-- DeliveryRoots lists a delivery's roots, in the order it planned them, each with whether its render is in and, for
-- a Helm root, its release and what its pod reported of it.
-- name: DeliveryRoots :many
SELECT id, name, kind, depends_on, state, reason, (manifests IS NOT NULL)::boolean AS rendered,
    coalesce(started_at, now())::timestamptz AS started_at, release_name, release_namespace, timeout_seconds, dropped, report,
    source_chart, source_repository, source_version, start_failed_at, start_attempt_count, start_retry_at, start_stalled_at
FROM delivery_roots WHERE delivery_id = $1 ORDER BY position;

-- ReportDeliveryRelease keeps what a Helm root's pod reported of its release, over what it reported before, while the
-- root runs and its delivery renders or its teardown deletes: no row otherwise. A root still waiting runs too, as its
-- pod may report before the controller marks it running.
-- name: ReportDeliveryRelease :execrows
UPDATE delivery_roots r SET report = @report::jsonb
FROM deliveries d
WHERE r.delivery_id = @delivery_id AND r.name = @name AND r.kind = 'helm' AND r.state IN ('waiting', 'running')
  AND d.id = r.delivery_id AND d.state IN ('queued', 'rendering', 'deleting');

-- EnvironmentReleases lists the Helm releases an environment holds.
-- name: EnvironmentReleases :many
SELECT * FROM environment_releases WHERE environment_id = $1 ORDER BY namespace, name;

-- RegistryChartReleases lists the Helm releases of a registry's chart that environments hold while they are in sync,
-- with no delivery working or waiting, neither paused nor being deleted, by environment, each with its environment's
-- place and revision: those the look at version ranges reads.
-- name: RegistryChartReleases :many
SELECT sqlc.embed(er), e.repo_id, e.target_id, e.namespace AS environment_namespace, e.revision, e.dry_run
FROM environment_releases er
    JOIN environments e ON e.id = er.environment_id
    JOIN organizations o ON o.id = e.org_id
    JOIN repositories r ON r.id = e.repo_id
WHERE starts_with(er.source_chart, 'oci://')
  AND e.deleted_at IS NULL AND NOT e.paused AND e.sync_status = 'synced' AND e.retry_at IS NULL
  AND e.revision IS NOT NULL AND e.namespace <> '' AND o.deleting_at IS NULL AND r.deleting_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id
      AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting'))
ORDER BY e.id, er.namespace, er.name;

-- UpsertEnvironmentRelease records a release an environment holds as a delivery installed or upgraded it.
-- name: UpsertEnvironmentRelease :exec
INSERT INTO environment_releases (environment_id, org_id, namespace, name, root, revision, status, chart, chart_version, notes,
    chart_digest, values_digest, timeout_seconds, delivery_id, source_chart, source_repository, source_version)
VALUES (@environment_id, @org_id, @namespace, @name, @root, @revision, @status, @chart, @chart_version, @notes, @chart_digest,
    @values_digest, @timeout_seconds, @delivery_id, @source_chart, @source_repository, @source_version)
ON CONFLICT (environment_id, namespace, name) DO UPDATE SET root = excluded.root, revision = excluded.revision,
    status = excluded.status, chart = excluded.chart, chart_version = excluded.chart_version, notes = excluded.notes,
    chart_digest = excluded.chart_digest, values_digest = excluded.values_digest, timeout_seconds = excluded.timeout_seconds,
    delivery_id = excluded.delivery_id, source_chart = excluded.source_chart, source_repository = excluded.source_repository,
    source_version = excluded.source_version;

-- DeleteEnvironmentRelease forgets a release an environment no longer holds.
-- name: DeleteEnvironmentRelease :exec
DELETE FROM environment_releases WHERE environment_id = @environment_id AND namespace = @namespace AND name = @name;

-- DeliveryReleaseReports lists what a delivery's Helm roots' pods reported of their releases, in the order it planned
-- them.
-- name: DeliveryReleaseReports :many
SELECT name, release_name, release_namespace, dropped, report FROM delivery_roots
WHERE delivery_id = $1 AND kind = 'helm' AND report IS NOT NULL ORDER BY position;

-- StartDeliveryRoot marks a waiting root of a delivery that renders, or a teardown that deletes, running, before its
-- pod starts: no row once another controller started it, or its delivery ended.
-- name: StartDeliveryRoot :execrows
UPDATE delivery_roots r SET state = 'running', started_at = now(), reason = ''
FROM deliveries d
WHERE r.id = @id AND r.state = 'waiting' AND d.id = r.delivery_id AND d.state IN ('rendering', 'deleting');

-- WaitDeliveryRoot says why a waiting root waits, until StartDeliveryRoot starts it.
-- name: WaitDeliveryRoot :exec
UPDATE delivery_roots SET reason = @reason WHERE id = @id AND state = 'waiting' AND reason <> @reason;

-- UnstartDeliveryRoot puts a root StartDeliveryRoot marked running back to waiting, when its pod didn't start.
-- name: UnstartDeliveryRoot :exec
UPDATE delivery_roots SET state = 'waiting', started_at = NULL WHERE id = @id AND state = 'running';

-- ReleaseRoutesClosedAt is when the cluster route last served an environment's Helm root of a release, other than
-- this one: the newest of when each such root that started, or its delivery, ended, as the route serves a root only
-- while both run. closed is false while one of them runs, and when none started.
-- name: ReleaseRoutesClosedAt :one
SELECT (NOT coalesce(bool_or(r.ended_at IS NULL AND d.ended_at IS NULL), true))::boolean AS closed,
    coalesce(max(least(r.ended_at, d.ended_at)), 'epoch')::timestamptz AS closed_at
FROM delivery_roots r JOIN deliveries d ON d.id = r.delivery_id
WHERE d.environment_id = @environment_id AND r.kind = 'helm' AND r.release_name = @release_name
  AND r.release_namespace = @release_namespace AND r.id <> @root_id AND r.started_at IS NOT NULL;

-- EndDeliveryRoot ends a root that hasn't ended, as it ended, with why.
-- name: EndDeliveryRoot :exec
UPDATE delivery_roots SET state = @state::text, reason = @reason, ended_at = now(), lease_until = NULL
WHERE id = @id AND state IN ('waiting', 'running', 'applying');

-- SetDeliveryRootObjects keeps the objects a root's apply touched, each with what it did to it.
-- name: SetDeliveryRootObjects :exec
UPDATE delivery_roots SET objects = @objects WHERE id = @id;

-- KeepDeliveryRootObjects adds, to the objects a root touched, those of objects it doesn't hold yet.
-- name: KeepDeliveryRootObjects :exec
UPDATE delivery_roots r SET objects = r.objects || coalesce((SELECT jsonb_agg(a.o ORDER BY a.n)
    FROM jsonb_array_elements(@objects::jsonb) WITH ORDINALITY AS a (o, n) WHERE NOT r.objects @> jsonb_build_array(a.o)), '[]')
WHERE r.id = @id;

-- AddDeliveryRootObjects adds, to the objects a delivery's root touched, those its delivery pruned once every root
-- had applied. A root the delivery doesn't run, as its commit dropped it or its render no longer holds it, gets a row
-- of its own after the others: a Kubernetes root, dropped, that succeeded without starting.
-- name: AddDeliveryRootObjects :exec
INSERT INTO delivery_roots (id, delivery_id, org_id, name, kind, position, state, ended_at, dropped, objects)
SELECT uuidv7(), d.id, d.org_id, @name, 'kubernetes',
    coalesce((SELECT max(r.position) + 1 FROM delivery_roots r WHERE r.delivery_id = d.id), 0), 'succeeded', now(), true, @objects::jsonb
FROM deliveries d WHERE d.id = @delivery_id
ON CONFLICT (delivery_id, name) DO UPDATE SET objects = delivery_roots.objects || excluded.objects;

-- KeepRootRender keeps the render of one of a delivery's Kubernetes roots, once, while the root runs: no row when it
-- doesn't, or has one. A root still waiting runs too, as its pod may upload before the controller marks it running.
-- name: KeepRootRender :execrows
UPDATE delivery_roots r SET manifests = @manifests::bytea
FROM deliveries d
WHERE r.delivery_id = @delivery_id AND r.name = @name AND r.kind = 'kubernetes' AND r.manifests IS NULL
  AND r.state IN ('waiting', 'running') AND d.id = r.delivery_id AND d.state IN ('queued', 'rendering');

-- TakeDeliveryRootApply marks a root whose render is in applying for a controller until lease_until, or takes one
-- whose apply another controller left, while its delivery renders, and answers its render and its environment; no
-- row otherwise.
-- name: TakeDeliveryRootApply :one
UPDATE delivery_roots r SET state = 'applying', lease_until = @lease_until::timestamptz
FROM deliveries d, environments e, delivery_targets t
WHERE r.id = @id AND r.manifests IS NOT NULL AND d.id = r.delivery_id AND d.state = 'rendering' AND e.id = d.environment_id
  AND t.principal_id = e.target_id
  AND (r.state = 'running' OR (r.state = 'applying' AND coalesce(r.lease_until, r.started_at) <= now()))
RETURNING r.manifests, r.delivery_id, d.org_id, d.repo_id, d.environment_id, e.cluster_secret_id, e.namespace, e.namespace_labels, e.service_account,
    e.target_id, t.name AS target_name;

-- RootRendersLength is how many bytes a delivery's roots' renders hold together.
-- name: RootRendersLength :one
SELECT coalesce(sum(length(manifests)), 0)::bigint FROM delivery_roots WHERE delivery_id = $1;

-- JoinRootRenders keeps a delivery's render, once, while it renders: its roots' renders, joined in the order it
-- planned them, and an empty one for a delivery whose roots render nothing.
-- name: JoinRootRenders :exec
INSERT INTO delivery_renders (delivery_id, manifests)
SELECT d.id, coalesce((SELECT string_agg(r.manifests, ''::bytea ORDER BY r.position) FROM delivery_roots r
    WHERE r.delivery_id = d.id AND r.manifests IS NOT NULL), ''::bytea)
FROM deliveries d WHERE d.id = @delivery_id AND d.state = 'rendering'
ON CONFLICT (delivery_id) DO NOTHING;

-- LockEnvironment locks an environment until the transaction ends, for a change to what it holds.
-- name: LockEnvironment :exec
SELECT 1 FROM environments WHERE id = $1 FOR UPDATE;

-- MarkDeliveryRendering marks a queued delivery rendering, as its render pod starts, and answers its target and, for
-- a delivery of a commit, its commit, for the annotation, which a look leaves alone; no row when it is no longer
-- queued.
-- name: MarkDeliveryRendering :one
UPDATE deliveries d SET state = 'rendering', reason = '', started_at = now(), lease_until = NULL
FROM environments e, delivery_targets t
WHERE d.id = @id AND d.state = 'queued' AND e.id = d.environment_id AND t.principal_id = e.target_id
RETURNING d.org_id, d.repo_id, (CASE WHEN d.kind = 'deliver' THEN coalesce(d.sha, '') ELSE '' END)::text AS sha, e.target_id,
    t.name AS target_name;

-- SayDeliveryDoing says what the roots of a delivery are doing while it renders, as its reason, and answers its
-- target and, for a delivery of a commit, its commit, for the annotation, which a look leaves alone; no row when it
-- says so already.
-- name: SayDeliveryDoing :one
UPDATE deliveries d SET reason = @doing
FROM environments e, delivery_targets t
WHERE d.id = @id AND d.state = 'rendering' AND d.reason <> @doing AND e.id = d.environment_id AND t.principal_id = e.target_id
RETURNING d.org_id, d.repo_id, (CASE WHEN d.kind = 'deliver' THEN coalesce(d.sha, '') ELSE '' END)::text AS sha, e.target_id,
    t.name AS target_name;

-- MarkDeliveryDeleting marks a queued teardown deleting, for the controller to follow until what its environment holds
-- is gone; false when it is no longer queued.
-- name: MarkDeliveryDeleting :execrows
UPDATE deliveries SET state = 'deleting', reason = '', started_at = now(), lease_until = NULL
WHERE id = @id AND state = 'queued' AND kind = 'teardown';

-- InsertDeliveryToken records one of a delivery's tokens: each of its pods holds its own, which names the pod's root.
-- name: InsertDeliveryToken :exec
INSERT INTO delivery_tokens (delivery_id, root_id, token_hash, hint, expires_at) VALUES (@delivery_id, @root_id, @token_hash, @hint, @expires_at);

-- ClusterRouteByTokenHash finds the Helm root whose pod holds the token with this hash, while the token hasn't expired,
-- the root hasn't ended and its delivery renders, or its teardown deletes: the root, its delivery, and the
-- environment it installs into, with the target it acts as. None for any other token.
-- name: ClusterRouteByTokenHash :one
SELECT r.id AS root_id, r.name AS root_name, d.id AS delivery_id, d.org_id, d.repo_id, t.expires_at, e.id AS environment_id,
    e.target_id, dt.name AS target_name, e.cluster_secret_id, e.namespace, e.service_account
FROM delivery_tokens t JOIN delivery_roots r ON r.id = t.root_id JOIN deliveries d ON d.id = t.delivery_id
    JOIN environments e ON e.id = d.environment_id JOIN delivery_targets dt ON dt.principal_id = e.target_id
WHERE t.token_hash = $1 AND t.expires_at > now() AND r.kind = 'helm' AND r.state IN ('waiting', 'running')
    AND d.state IN ('rendering', 'deleting');

-- ClusterRouteOpen reports whether a Helm root still runs, as ClusterRouteByTokenHash requires of its token's root.
-- name: ClusterRouteOpen :one
SELECT EXISTS (SELECT 1 FROM delivery_roots r JOIN deliveries d ON d.id = r.delivery_id
    WHERE r.id = $1 AND r.kind = 'helm' AND r.state IN ('waiting', 'running') AND d.state IN ('rendering', 'deleting'));

-- DeliveryTokenByHash finds the token of a delivery that is queued or rendering, or of a teardown that deletes, whose
-- pod destroys its Terraform roots, by its hash, with the delivery's organization and repository, and the target it
-- acts as. A render pod may use its token before the controller marks the delivery rendering: the token is recorded
-- first.
-- name: DeliveryTokenByHash :one
SELECT t.delivery_id, t.hint, t.created_at, t.expires_at, t.last_used_at, d.org_id, d.repo_id, sqlc.embed(p)
FROM delivery_tokens t JOIN deliveries d ON d.id = t.delivery_id JOIN environments e ON e.id = d.environment_id
    JOIN principals p ON p.id = e.target_id
WHERE t.token_hash = $1 AND d.state IN ('queued', 'rendering', 'deleting');

-- name: TouchDeliveryToken :exec
UPDATE delivery_tokens SET last_used_at = @used_at::timestamptz WHERE delivery_id = @delivery_id;

-- name: DeleteDeliveryToken :exec
DELETE FROM delivery_tokens WHERE delivery_id = $1;

-- DeleteDeadDeliveryTokens deletes the tokens of deliveries that no longer render or delete, however they ended, and
-- those that expired.
-- name: DeleteDeadDeliveryTokens :execrows
DELETE FROM delivery_tokens t USING deliveries d
WHERE d.id = t.delivery_id AND (d.state NOT IN ('queued', 'rendering', 'deleting') OR t.expires_at <= now());

-- InsertDeliveryRender keeps a delivery's render, once, while it renders: no row when it doesn't, or has one. A
-- delivery still queued renders too, as its token does: its pod may upload before the controller marks it rendering.
-- name: InsertDeliveryRender :execrows
INSERT INTO delivery_renders (delivery_id, manifests)
SELECT d.id, @manifests::bytea FROM deliveries d WHERE d.id = @delivery_id AND d.state IN ('queued', 'rendering')
ON CONFLICT (delivery_id) DO NOTHING;

-- DeleteOldRenders deletes the renders of each environment's deliveries past its newest @keep, but those of deliveries
-- that haven't ended and the environment's last delivery of a commit to succeed, whose render a resync applies again.
-- name: DeleteOldRenders :execrows
DELETE FROM delivery_renders r
USING (
    SELECT d.id, d.environment_id, d.state, row_number() OVER (PARTITION BY d.environment_id ORDER BY d.number DESC) AS recency_rank
    FROM deliveries d JOIN delivery_renders kept ON kept.delivery_id = d.id
) old
WHERE r.delivery_id = old.id AND old.recency_rank > @keep::int AND old.state IN ('succeeded', 'failed', 'cancelled')
  AND old.id IS DISTINCT FROM (SELECT s.id FROM deliveries s WHERE s.environment_id = old.environment_id
      AND s.kind = 'deliver' AND s.state = 'succeeded' ORDER BY s.number DESC LIMIT 1);

-- ClearEndedRootRenders forgets the renders of the roots of deliveries that no longer render: joined, they are the
-- delivery's own render, which DeleteOldRenders keeps or deletes, and nothing reads a root's again.
-- name: ClearEndedRootRenders :exec
UPDATE delivery_roots r SET manifests = NULL
FROM deliveries d
WHERE r.manifests IS NOT NULL AND d.id = r.delivery_id AND d.state NOT IN ('queued', 'rendering');

-- WorkingDeliveries lists the deliveries the controller follows: those that render, those whose apply a controller
-- left, and the teardowns that delete, each once no controller holds it, with whether each has its render, whether
-- its pod runs Terraform roots, whether its pods copy images, whether its roots are planned, and its environment's
-- namespace, empty for one that renders nothing.
-- name: WorkingDeliveries :many
SELECT d.id, d.org_id, d.repo_id, d.number, d.kind, d.state, coalesce(d.started_at, d.queued_at)::timestamptz AS started_at,
    EXISTS (SELECT 1 FROM delivery_renders r WHERE r.delivery_id = d.id) AS rendered,
    (d.terraform IS NOT NULL)::boolean AS runs_terraform, (d.images IS NOT NULL)::boolean AS copies_images,
    (d.buckets IS NOT NULL)::boolean AS publishes_files, d.roots_planned, e.namespace
FROM deliveries d JOIN environments e ON e.id = d.environment_id
WHERE d.state = 'rendering' OR (d.state IN ('applying', 'deleting') AND coalesce(d.lease_until, d.queued_at) <= now())
ORDER BY d.started_at;

-- TakeDeliveryApply marks a delivery applying for a controller until lease_until: one that rendered, a queued resync,
-- which renders nothing, or one whose apply another controller left. It answers what the apply needs, its
-- environment's namespace labels included; no row when it is none of those. A resync keeps its reason, which says what
-- drifted.
-- name: TakeDeliveryApply :one
UPDATE deliveries d SET state = 'applying', reason = CASE WHEN d.kind = 'resync' THEN d.reason ELSE '' END,
    started_at = coalesce(d.started_at, now()),
    lease_until = @lease_until::timestamptz
FROM environments e, delivery_targets t
WHERE d.id = @id AND e.id = d.environment_id AND t.principal_id = e.target_id
  AND ((d.state = 'rendering' AND EXISTS (SELECT 1 FROM delivery_renders r WHERE r.delivery_id = d.id))
    OR (d.state = 'queued' AND d.kind = 'resync')
    OR (d.state = 'applying' AND coalesce(d.lease_until, d.queued_at) <= now()))
RETURNING d.id, d.org_id, d.repo_id, d.number, d.environment_id, d.kind, coalesce(d.sha, '')::text AS sha, e.cluster_secret_id,
    e.namespace, e.namespace_labels, e.service_account, e.revision, e.health AS environment_health, e.target_id, t.name AS target_name, d.dry_run;

-- name: DeliveryRender :one
SELECT manifests FROM delivery_renders WHERE delivery_id = $1;

-- LastRender is the render of an environment's last delivery of a commit to succeed: what a resync applies again.
-- name: LastRender :one
SELECT r.manifests FROM deliveries d JOIN delivery_renders r ON r.delivery_id = d.id
WHERE d.environment_id = @environment_id AND d.kind = 'deliver' AND d.state = 'succeeded'
ORDER BY d.number DESC LIMIT 1;

-- TakeTeardown holds a teardown that deletes for a controller until lease_until, once no controller holds it, and
-- answers its environment, when it started and whether its roots are planned; no row when it no longer deletes or a
-- controller holds it.
-- name: TakeTeardown :one
UPDATE deliveries d SET lease_until = @lease_until::timestamptz
FROM environments e, delivery_targets t, repositories repo, organizations o
WHERE d.id = @id AND d.state = 'deleting' AND coalesce(d.lease_until, d.queued_at) <= now() AND e.id = d.environment_id
  AND t.principal_id = e.target_id AND repo.id = d.repo_id AND o.id = d.org_id
RETURNING d.id, d.org_id, d.repo_id, d.number, d.environment_id, coalesce(d.started_at, d.queued_at)::timestamptz AS started_at,
    e.cluster_secret_id, e.namespace, e.service_account, e.target_id, e.branch, d.tag, t.name AS target_name, d.terraform, d.roots_planned, repo.slug AS repo_slug,
    o.slug AS org_slug;

-- KubernetesRootDependencies lists what each Kubernetes or Helm root of an environment depends on, as the newest
-- delivery of a commit to it that planned its roots has them.
-- name: KubernetesRootDependencies :many
SELECT r.name, r.depends_on FROM delivery_roots r
WHERE r.kind IN ('kubernetes', 'helm') AND NOT r.dropped AND r.delivery_id = (SELECT d.id FROM deliveries d
    WHERE d.environment_id = @environment_id AND d.kind = 'deliver' AND d.roots_planned ORDER BY d.number DESC LIMIT 1);

-- LeaseTeardown holds a teardown that deletes until a time: when the controller looks at it again.
-- name: LeaseTeardown :exec
UPDATE deliveries SET lease_until = @until::timestamptz WHERE id = @id AND state = 'deleting';

-- FinishDelivery ends a delivery that hasn't ended, as it ended, and answers its environment, its commit and its
-- target; no row when it had ended already. A resync that ends without a reason keeps its own, which says what
-- drifted.
-- name: FinishDelivery :one
UPDATE deliveries d SET state = @state::text, reason = CASE WHEN @reason::text = '' AND d.kind = 'resync' THEN d.reason ELSE @reason::text END,
    ended_at = now(), lease_until = NULL
FROM environments e, delivery_targets t
WHERE d.id = @id AND d.state IN ('queued', 'rendering', 'applying', 'deleting') AND e.id = d.environment_id
  AND t.principal_id = e.target_id
RETURNING d.org_id, d.repo_id, d.number, d.environment_id, d.kind, coalesce(d.sha, '')::text AS sha, e.target_id, t.name AS target_name;

-- DeliveriesStanding finds where the delivery of each of some pods stands, by the pod's key: a delivery's ID, or
-- that of one of a delivery's roots.
-- name: DeliveriesStanding :many
SELECT d.id, d.repo_id, d.state FROM deliveries d WHERE d.id = ANY (@ids::uuid[])
UNION ALL
SELECT r.id, d.repo_id, d.state FROM delivery_roots r JOIN deliveries d ON d.id = r.delivery_id WHERE r.id = ANY (@ids::uuid[]);

-- name: EnvironmentObjects :many
SELECT * FROM environment_objects WHERE environment_id = $1 ORDER BY position;

-- name: DeleteEnvironmentObjects :exec
DELETE FROM environment_objects WHERE environment_id = $1;

-- InsertEnvironmentObjects records an environment's inventory: the nth of each list is the nth object. Its creation
-- times are RFC 3339, or empty for one never read, and its roots the names of the roots that applied them.
-- name: InsertEnvironmentObjects :exec
INSERT INTO environment_objects (environment_id, position, api_group, version, kind, namespace, name, uid, delivery_id, health, message,
    readiness, created_at, root)
SELECT @environment_id::uuid, unnest(@positions::int[]), unnest(@api_groups::text[]), unnest(@versions::text[]),
    unnest(@kinds::text[]), unnest(@namespaces::text[]), unnest(@names::text[]), unnest(@uids::text[]),
    unnest(@delivery_ids::uuid[]), unnest(@healths::text[]), unnest(@messages::text[]),
    unnest(@readinesses::text[]), nullif(unnest(@created_ats::text[]), '')::timestamptz, unnest(@roots::text[]);

-- SetObjectHealths records the health each of an environment's objects read as, by position, with how much of it is
-- ready and when the cluster created it: RFC 3339, or empty for one it couldn't read.
-- name: SetObjectHealths :exec
UPDATE environment_objects o SET health = h.health, message = h.message, readiness = h.readiness, created_at = h.created_at
FROM (SELECT unnest(@positions::int[]) AS position, unnest(@healths::text[]) AS health, unnest(@messages::text[]) AS message,
    unnest(@readinesses::text[]) AS readiness, nullif(unnest(@created_ats::text[]), '')::timestamptz AS created_at) h
WHERE o.environment_id = @environment_id AND o.position = h.position;

-- SetEnvironmentDelivered records a delivery of a commit, or a resync, that succeeded: the environment's revision, its
-- health, and Synced when that revision is its branch's head and no newer delivery waits. A resync of a revision older
-- than the head, whose delivery failed, leaves it Out of sync. Its failures are forgotten, and it was just compared.
-- A dry delivery records the same, having applied nothing: dry_run says so, and what it found of each side
-- (terraform_drifted, kubernetes_drifted, images_drifted, buckets_drifted) leaves the environment Out of sync when any differs. A
-- delivery of a commit leaves the environment holding its image roots, or none when it copied none, just looked at,
-- and its bucket and Terraform roots likewise, so no look returns to a root the commit no longer delivers there.
-- name: SetEnvironmentDelivered :exec
UPDATE environments e SET revision = @revision::text, synced_at = now(), health = @health::text, observed_at = now(),
    failure_count = 0, failure_reason = '', retry_at = NULL, dry_run = @dry_run::boolean,
    terraform = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.kind = 'deliver')
        THEN (SELECT p.terraform FROM deliveries p WHERE p.id = @delivery_id) ELSE e.terraform END,
    terraform_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.terraform IS NOT NULL)
        THEN now() ELSE e.terraform_observed_at END,
    images_delivery_id = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.kind = 'deliver')
        THEN (SELECT p.id FROM deliveries p WHERE p.id = @delivery_id AND p.images IS NOT NULL) ELSE e.images_delivery_id END,
    images_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.images IS NOT NULL)
        THEN now() ELSE e.images_observed_at END,
    buckets_delivery_id = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.kind = 'deliver')
        THEN (SELECT p.id FROM deliveries p WHERE p.id = @delivery_id AND p.buckets IS NOT NULL) ELSE e.buckets_delivery_id END,
    buckets_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.buckets IS NOT NULL)
        THEN now() ELSE e.buckets_observed_at END,
    terraform_drifted = @terraform_drifted::boolean, kubernetes_drifted = @kubernetes_drifted::boolean,
    images_drifted = @images_drifted::boolean, buckets_drifted = @buckets_drifted::boolean,
    sync_status = CASE WHEN NOT (@terraform_drifted::boolean OR @kubernetes_drifted::boolean OR @images_drifted::boolean
            OR @buckets_drifted::boolean)
        AND ((e.branch IS NULL AND e.tag_commit = @revision::text) OR EXISTS (SELECT 1 FROM branches b WHERE b.repo_id = e.repo_id AND b.name = e.branch
            AND b.archived_at IS NULL AND b.head = @revision::text))
        AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id AND d.id <> @delivery_id
            AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting')) THEN 'synced' ELSE 'out_of_sync' END
WHERE e.id = @id;

-- TerraformRootsPlanned counts the Terraform roots of a delivery whose plan holds changes.
-- name: TerraformRootsPlanned :one
SELECT count(*) FROM delivery_terraform_roots WHERE delivery_id = @delivery_id AND state = 'planned';

-- SetEnvironmentLookDrifted records a look at an environment that found drift it left: a Terraform root's plan holds
-- changes, or a tag lacks its image and the look, dry, copied nothing. Out of sync, and due a delivery of its
-- branch's head now, which plans and copies again and applies. Each side the look had was just looked at.
-- name: SetEnvironmentLookDrifted :exec
UPDATE environments e SET sync_status = 'out_of_sync', retry_at = now(),
    terraform_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.terraform IS NOT NULL)
        THEN now() ELSE e.terraform_observed_at END,
    images_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.images IS NOT NULL)
        THEN now() ELSE e.images_observed_at END,
    buckets_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.buckets IS NOT NULL)
        THEN now() ELSE e.buckets_observed_at END
WHERE e.id = @id;

-- SetEnvironmentLooked records a look at an environment that left it as its commit says: every Terraform root it
-- planned holds no change, and every tag it looked at holds its image, copied again where it didn't. Synced again
-- when its revision is still its branch's head and no other delivery waits, its failures forgotten. Each side the
-- look had was just looked at.
-- name: SetEnvironmentLooked :exec
UPDATE environments e SET failure_count = 0, failure_reason = '', retry_at = NULL,
    terraform_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.terraform IS NOT NULL)
        THEN now() ELSE e.terraform_observed_at END,
    images_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.images IS NOT NULL)
        THEN now() ELSE e.images_observed_at END,
    buckets_observed_at = CASE WHEN EXISTS (SELECT 1 FROM deliveries p WHERE p.id = @delivery_id AND p.buckets IS NOT NULL)
        THEN now() ELSE e.buckets_observed_at END,
    sync_status = CASE WHEN ((e.branch IS NULL AND e.tag_commit = e.revision) OR EXISTS (SELECT 1 FROM branches b WHERE b.repo_id = e.repo_id AND b.name = e.branch
            AND b.archived_at IS NULL AND b.head = e.revision))
        AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id AND d.id <> @delivery_id
            AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting')) THEN 'synced' ELSE 'out_of_sync' END
WHERE e.id = @id;

-- DeliveryTerraform reads what a delivery that hasn't ended runs of Terraform, with its kind and its environment; no
-- row for one that ended.
-- name: DeliveryTerraform :one
SELECT d.org_id, d.environment_id, d.kind, d.terraform FROM deliveries d
WHERE d.id = @id AND d.state IN ('queued', 'rendering', 'deleting');

-- UpsertTerraformRoot keeps what a delivery's pod reported of one of its Terraform roots, over what it reported before.
-- A root that began to apply or destroy stays marked so.
-- name: UpsertTerraformRoot :exec
INSERT INTO delivery_terraform_roots (delivery_id, org_id, name, position, state, apply_started, add_count, change_count, destroy_count,
    resources, outputs)
VALUES (@delivery_id, @org_id, @name, @position, @state, @state::text IN ('applying', 'destroying'), @add_count, @change_count,
    @destroy_count, @resources, @outputs)
ON CONFLICT (delivery_id, name) DO UPDATE SET state = excluded.state,
    apply_started = delivery_terraform_roots.apply_started OR excluded.apply_started, add_count = excluded.add_count,
    change_count = excluded.change_count, destroy_count = excluded.destroy_count, resources = excluded.resources, outputs = excluded.outputs,
    reported_at = now();

-- TerraformRoots lists what a delivery's pod reported of its Terraform roots, in the order it runs them.
-- name: TerraformRoots :many
SELECT * FROM delivery_terraform_roots WHERE delivery_id = $1 ORDER BY position;

-- TerraformApplyLeft reports whether a delivery left a Terraform root partway: one that began to apply or destroy and
-- didn't finish.
-- name: TerraformApplyLeft :one
SELECT EXISTS (SELECT 1 FROM delivery_terraform_roots r WHERE r.delivery_id = $1 AND r.apply_started
    AND r.state NOT IN ('applied', 'destroyed'))::boolean AS apply_left;

-- EndEnvironment ends an environment whose teardown deleted what it held: it is no longer live, and its history stays.
-- An environment a newer delivery waits for, as its branch came back meanwhile, lives on, holding nothing; no row then.
-- name: EndEnvironment :execrows
UPDATE environments e SET deleted_at = now(), sync_status = 'out_of_sync', health = 'missing'
WHERE e.id = @id AND e.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id
    AND d.id <> @teardown_id AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting'));

-- EmptyEnvironment records that an environment holds nothing, its teardown done while its branch came back: no revision
-- until its next delivery.
-- name: EmptyEnvironment :exec
UPDATE environments SET revision = NULL, synced_at = NULL, sync_status = 'out_of_sync', health = 'unknown', failure_count = 0,
    failure_reason = '', retry_at = NULL
WHERE id = @id;

-- SetEnvironmentHealth records an environment's health when it changed, and answers its revision and its target; no
-- row when it hadn't changed.
-- name: SetEnvironmentHealth :one
UPDATE environments e SET health = @health::text
FROM delivery_targets t
WHERE e.id = @id AND e.health <> @health::text AND t.principal_id = e.target_id
RETURNING e.org_id, e.repo_id, e.revision, e.target_id, t.name AS target_name;

-- ProgressingEnvironments lists the live environments whose health is Progressing, with their clusters, namespaces and
-- targets.
-- name: ProgressingEnvironments :many
SELECT e.id, e.org_id, e.repo_id, e.cluster_secret_id, e.namespace, e.service_account, e.target_id, t.name AS target_name
FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE e.deleted_at IS NULL AND e.health = 'progressing' AND e.revision IS NOT NULL
ORDER BY e.id;

-- DueEnvironments lists, at most lim, the live environments the controller's schedule is due to look at, none of whose
-- deliveries is working or waits: those of repositories or organizations being deleted that had no teardown since,
-- which tears them down at once; those whose failed delivery is due its next try, unless paused; those in sync, or in drift in dry mode,
-- whose Terraform roots were last planned their Terraform drift interval ago or longer, or whose published images
-- were last looked at their images' drift interval ago or longer, or whose published files were their buckets'
-- drift interval ago or longer, unless paused; and the others
-- last looked at their drift interval ago or longer. Each interval is the installation's (@interval_seconds) where
-- their target sets none. One that waits for its next try is not looked at before it: a comparison would queue a resync
-- of its last render in the try's place.
-- name: DueEnvironments :many
SELECT e.id, e.repo_id
FROM environments e JOIN organizations o ON o.id = e.org_id JOIN repositories r ON r.id = e.repo_id
WHERE e.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM deliveries d WHERE d.environment_id = e.id
      AND d.state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting'))
  AND CASE WHEN o.deleting_at IS NOT NULL OR r.deleting_at IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM deliveries t
          WHERE t.environment_id = e.id AND t.kind = 'teardown' AND t.queued_at >= least(o.deleting_at, r.deleting_at))
      ELSE (NOT e.paused AND e.sync_status = 'out_of_sync' AND e.retry_at <= now())
        OR (NOT e.paused AND e.terraform IS NOT NULL
          AND (e.sync_status = 'synced' OR (e.dry_run AND e.sync_status = 'out_of_sync' AND e.retry_at IS NULL))
          AND coalesce(e.terraform_observed_at, e.created_at)
            <= now() - make_interval(secs => coalesce(e.terraform_drift_interval_seconds, @interval_seconds::double precision)))
        OR (NOT e.paused AND e.images_delivery_id IS NOT NULL
          AND (e.sync_status = 'synced' OR (e.dry_run AND e.sync_status = 'out_of_sync' AND e.retry_at IS NULL))
          AND coalesce(e.images_observed_at, e.created_at)
            <= now() - make_interval(secs => coalesce(e.images_drift_interval_seconds, @interval_seconds::double precision)))
        OR (NOT e.paused AND e.buckets_delivery_id IS NOT NULL
          AND (e.sync_status = 'synced' OR (e.dry_run AND e.sync_status = 'out_of_sync' AND e.retry_at IS NULL))
          AND coalesce(e.buckets_observed_at, e.created_at)
            <= now() - make_interval(secs => coalesce(e.buckets_drift_interval_seconds, @interval_seconds::double precision)))
        OR ((e.retry_at IS NULL OR e.paused) AND coalesce(e.observed_at, e.created_at)
          <= now() - make_interval(secs => coalesce(e.drift_interval_seconds, @interval_seconds::double precision)))
      END
ORDER BY o.deleting_at IS NULL AND r.deleting_at IS NULL, coalesce(e.observed_at, e.created_at), e.id
LIMIT @lim;

-- DeliveryOfRoot answers the delivery a delivery root is of.
-- name: DeliveryOfRoot :one
SELECT delivery_id FROM delivery_roots WHERE id = $1;

-- UpsertImageRoot keeps what a delivery's pod reported of one of its image roots, over what it reported before, at
-- the place the delivery planned the root; no row for a delivery that doesn't render, or that planned no image root of
-- that name.
-- name: UpsertImageRoot :execrows
INSERT INTO delivery_image_roots (delivery_id, org_id, name, position, state, source, source_digest, destinations)
SELECT d.id, d.org_id, r.name, r.position, @state, @source, @source_digest, @destinations
FROM deliveries d JOIN delivery_roots r ON r.delivery_id = d.id
WHERE d.id = @delivery_id AND d.state = 'rendering' AND r.name = @name AND r.kind = 'image'
ON CONFLICT (delivery_id, name) DO UPDATE SET state = excluded.state, source = excluded.source, source_digest = excluded.source_digest,
    destinations = excluded.destinations, reported_at = now();

-- ImageRoots lists what a delivery's pods reported of its image roots, in the order it planned them.
-- name: ImageRoots :many
SELECT * FROM delivery_image_roots WHERE delivery_id = $1 ORDER BY position;

-- UpsertBucketRoot keeps what a delivery's pod reported of one of its bucket roots, over what it reported before, at
-- the place the delivery planned the root; no row for a delivery that doesn't render, or that planned no bucket root
-- of that name.
-- name: UpsertBucketRoot :execrows
INSERT INTO delivery_bucket_roots (delivery_id, org_id, name, position, state, source, bucket, destination, counts, objects)
SELECT d.id, d.org_id, r.name, r.position, @state, @source, @bucket, @destination, @counts, @objects
FROM deliveries d JOIN delivery_roots r ON r.delivery_id = d.id
WHERE d.id = @delivery_id AND d.state = 'rendering' AND r.name = @name AND r.kind = 'bucket'
ON CONFLICT (delivery_id, name) DO UPDATE SET state = excluded.state, source = excluded.source, bucket = excluded.bucket,
    destination = excluded.destination, counts = excluded.counts, objects = excluded.objects, reported_at = now();

-- BucketRoots lists what a delivery's pods reported of its bucket roots, in the order it planned them.
-- name: BucketRoots :many
SELECT * FROM delivery_bucket_roots WHERE delivery_id = $1 ORDER BY position;

-- EnvironmentImages reads the image roots an environment holds, as the delivery of a commit that last published them
-- planned them; no row when that delivery is gone.
-- name: EnvironmentImages :one
SELECT images FROM deliveries WHERE id = @images_delivery_id AND images IS NOT NULL;

-- RecordedImageDigests lists the digest a delivery's pods recorded for each of its image roots, by the root's name:
-- what each tag it published must still hold.
-- name: RecordedImageDigests :many
SELECT name, source_digest FROM delivery_image_roots WHERE delivery_id = @delivery_id AND source_digest <> '' ORDER BY position;

-- DeliveryLook says what a delivery looks at: whether its pods plan Terraform roots, whether they copy images, and
-- whether they publish files.
-- name: DeliveryLook :one
SELECT (terraform IS NOT NULL)::boolean AS runs_terraform, (images IS NOT NULL)::boolean AS copies_images,
    (buckets IS NOT NULL)::boolean AS publishes_files FROM deliveries WHERE id = $1;

-- SetDeliveryReason says why an ended look ended as it did: the drift it found, and repaired.
-- name: SetDeliveryReason :exec
UPDATE deliveries SET reason = @reason WHERE id = @id;

-- ForgetEnvironmentImages records that an environment holds no image roots a look can read: the delivery that
-- published them is gone, or recorded no digest.
-- name: ForgetEnvironmentImages :exec
UPDATE environments SET images_delivery_id = NULL WHERE id = @id;

-- EnvironmentBuckets reads the bucket roots an environment holds, as the delivery of a commit that last published
-- them planned them, each with the run it took its artifact from; no row when that delivery is gone.
-- name: EnvironmentBuckets :one
SELECT buckets FROM deliveries WHERE id = @buckets_delivery_id AND buckets IS NOT NULL;

-- ForgetEnvironmentBuckets records that an environment holds no bucket roots a look can read: the delivery that
-- published them is gone, or took no artifact.
-- name: ForgetEnvironmentBuckets :exec
UPDATE environments SET buckets_delivery_id = NULL WHERE id = @id;
