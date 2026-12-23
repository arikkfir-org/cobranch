-- name: TargetPrincipal :one
SELECT principal_id FROM delivery_targets WHERE repo_id = @repo_id AND name = @name;

-- InsertTarget makes a target of a repository a principal of its organization.
-- name: InsertTarget :exec
WITH principal AS (
    INSERT INTO principals (id, kind, display_name, created_at, org_id) VALUES (@id, 'target', @name, now(), @org_id)
)
INSERT INTO delivery_targets (principal_id, org_id, repo_id, name) VALUES (@id, @org_id, @repo_id, @name);

-- LockDeliveryQueue locks the repository's delivery counter, making it first, to the end of the transaction:
-- deliveries are queued for one repository at a time, so two changes can't both find no environment of a target and
-- branch, or no delivery at a commit.
-- name: LockDeliveryQueue :exec
INSERT INTO delivery_numbers (repo_id, last) VALUES (@repo_id, 0)
ON CONFLICT (repo_id) DO UPDATE SET last = delivery_numbers.last;

-- NextDeliveryNumber counts a repository's deliveries on by one.
-- name: NextDeliveryNumber :one
INSERT INTO delivery_numbers (repo_id, last) VALUES (@repo_id, 1)
ON CONFLICT (repo_id) DO UPDATE SET last = delivery_numbers.last + 1
RETURNING last;

-- LiveEnvironment finds a target's live environment of a branch, or its one environment when it delivers tags and the
-- branch is null.
-- name: LiveEnvironment :one
SELECT * FROM environments WHERE target_id = @target_id AND branch IS NOT DISTINCT FROM sqlc.narg(branch)::text AND deleted_at IS NULL;

-- SetEnvironmentTag gives an environment that delivers tags the tag its next delivery runs: its name, the commit it
-- names and the /cobranch.yaml there, none with a null blob.
-- name: SetEnvironmentTag :one
UPDATE environments SET tag = @tag::text, tag_commit = @tag_commit::text, tag_settings_blob = sqlc.narg(tag_settings_blob)::text
WHERE id = @id
RETURNING *;

-- EnvironmentTagSettings finds the tag an environment that delivers tags was last given, the commit it named and the
-- /cobranch.yaml there: what it says or why it doesn't parse, both null without one.
-- name: EnvironmentTagSettings :one
SELECT e.tag, e.tag_commit, f.settings, f.error
FROM environments e LEFT JOIN settings_files f ON f.repo_id = e.repo_id AND f.blob = e.tag_settings_blob
WHERE e.id = @id;

-- BranchReaches reports whether a live branch's head reaches a commit through its history: the commit is the head or
-- one of its ancestors. The walk stops once it finds the commit.
-- name: BranchReaches :one
WITH RECURSIVE history (sha, parents) AS (
    SELECT c.sha, c.parents FROM branches b JOIN commits c ON c.repo_id = b.repo_id AND c.sha = b.head
    WHERE b.repo_id = @repo_id AND b.name = @branch AND b.archived_at IS NULL
    UNION
    SELECT p.sha, p.parents FROM history JOIN commits p ON p.repo_id = @repo_id AND p.sha = ANY (history.parents)
)
SELECT EXISTS (SELECT 1 FROM history WHERE sha = @sha::text)::boolean;

-- name: InsertEnvironment :one
INSERT INTO environments (id, org_id, repo_id, target_id, branch, cluster_secret_id, namespace, namespace_labels, service_account,
    drift_interval_seconds, terraform_drift_interval_seconds, images_drift_interval_seconds, buckets_drift_interval_seconds)
VALUES (@id, @org_id, @repo_id, @target_id, sqlc.narg(branch), @cluster_secret_id, @namespace, @namespace_labels, @service_account,
    sqlc.narg(drift_interval_seconds), sqlc.narg(terraform_drift_interval_seconds), sqlc.narg(images_drift_interval_seconds),
    sqlc.narg(buckets_drift_interval_seconds))
RETURNING *;

-- SetNamespaceLabels keeps a target's live environments' namespace labels as the default branch now sets them.
-- name: SetNamespaceLabels :exec
UPDATE environments SET namespace_labels = @namespace_labels
WHERE target_id = @target_id AND deleted_at IS NULL AND namespace_labels <> @namespace_labels;

-- SetEnvironmentNamespace gives an environment that has no namespace, made while its target had Terraform roots alone,
-- the cluster and namespace its target now names: nothing of it is anywhere to move. No row for one that has a
-- namespace, which keeps it for its life.
-- name: SetEnvironmentNamespace :one
UPDATE environments SET cluster_secret_id = sqlc.narg(cluster_secret_id), namespace = @namespace
WHERE id = @id AND namespace = '' AND deleted_at IS NULL
RETURNING *;

-- SetServiceAccounts keeps the account a target's live environments deliver as in the installation's own cluster, as
-- the default branch now names it.
-- name: SetServiceAccounts :exec
UPDATE environments SET service_account = @service_account
WHERE target_id = @target_id AND deleted_at IS NULL AND service_account <> @service_account;

-- SetDriftIntervals keeps how often a target's live environments are compared with their clusters, their
-- Terraform roots planned for drift, and their published images and files looked at, as the default branch now sets them: null
-- leaves any to the installation.
-- name: SetDriftIntervals :exec
UPDATE environments SET drift_interval_seconds = sqlc.narg(drift_interval_seconds),
    terraform_drift_interval_seconds = sqlc.narg(terraform_drift_interval_seconds),
    images_drift_interval_seconds = sqlc.narg(images_drift_interval_seconds),
    buckets_drift_interval_seconds = sqlc.narg(buckets_drift_interval_seconds)
WHERE target_id = @target_id AND deleted_at IS NULL
  AND (drift_interval_seconds IS DISTINCT FROM sqlc.narg(drift_interval_seconds)
    OR terraform_drift_interval_seconds IS DISTINCT FROM sqlc.narg(terraform_drift_interval_seconds)
    OR images_drift_interval_seconds IS DISTINCT FROM sqlc.narg(images_drift_interval_seconds)
    OR buckets_drift_interval_seconds IS DISTINCT FROM sqlc.narg(buckets_drift_interval_seconds));

-- SetEnvironmentTerraform keeps what a delivery that may apply an environment's Terraform roots runs: what its drift
-- looks plan again and its teardown destroys.
-- name: SetEnvironmentTerraform :exec
UPDATE environments SET terraform = @terraform WHERE id = @id;

-- MarkLookQueued records that a look at an environment was just queued: at its Terraform roots, at the images it
-- published, at the files it published, or at several of them.
-- name: MarkLookQueued :exec
UPDATE environments SET
    terraform_observed_at = CASE WHEN @runs_terraform::boolean THEN now() ELSE terraform_observed_at END,
    images_observed_at = CASE WHEN @copies_images::boolean THEN now() ELSE images_observed_at END,
    buckets_observed_at = CASE WHEN @publishes_files::boolean THEN now() ELSE buckets_observed_at END
WHERE id = @id;

-- NamespaceHolder finds the live environment, of any organization, in a cluster's namespace: the installation's own
-- cluster with a null cluster.
-- name: NamespaceHolder :one
SELECT e.id, e.repo_id, e.branch, t.name AS target_name
FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE e.cluster_secret_id IS NOT DISTINCT FROM sqlc.narg(cluster_secret_id)::uuid AND e.namespace = @namespace AND e.deleted_at IS NULL;

-- ForgetEnvironmentCluster has an environment that delivers through a cluster secret deliver into the installation's
-- own cluster from now on, in the namespace it has. It answers that namespace; no row for one that has no secret.
-- name: ForgetEnvironmentCluster :one
UPDATE environments SET cluster_secret_id = NULL WHERE id = @id AND cluster_secret_id IS NOT NULL AND deleted_at IS NULL
RETURNING namespace;

-- EnvironmentNamespace reads a live environment's cluster secret and namespace, locking the environment.
-- name: EnvironmentNamespace :one
SELECT cluster_secret_id, namespace FROM environments WHERE id = @id AND deleted_at IS NULL FOR UPDATE;

-- MarkOutOfSync turns a paused environment Out of sync while a newer commit waits.
-- name: MarkOutOfSync :exec
UPDATE environments SET sync_status = 'out_of_sync' WHERE id = @id AND sync_status <> 'out_of_sync';

-- StartReconciling turns an environment Out of sync as a delivery is queued for it, which leaves error too, with no
-- retry due: the delivery is the next try. One a commit or a member queued (fresh) forgets the failures before it;
-- a retry counts on from them.
-- name: StartReconciling :exec
UPDATE environments e SET sync_status = 'out_of_sync', retry_at = NULL, failure_count = kept.failure_count, failure_reason = kept.failure_reason
FROM (SELECT f.id, CASE WHEN @fresh::boolean THEN 0 ELSE f.failure_count END AS failure_count,
        CASE WHEN @fresh::boolean THEN '' ELSE f.failure_reason END AS failure_reason
    FROM environments f WHERE f.id = @id) kept
WHERE e.id = kept.id;

-- FailEnvironment counts a delivery of an environment that failed, with why: the next try is due after the initial
-- delay, doubled for each failure before it, and once it has been tried again retry_count times the environment is in
-- error, which gives up until a commit or a member queues a delivery.
-- name: FailEnvironment :exec
UPDATE environments e SET failure_count = e.failure_count + 1, failure_reason = @reason,
    sync_status = CASE WHEN tried.gave_up THEN 'error' ELSE 'out_of_sync' END,
    retry_at = CASE WHEN tried.gave_up THEN NULL ELSE now() + tried.delay END
FROM (SELECT f.id, f.failure_count >= sqlc.arg(retry_count)::int AS gave_up,
        make_interval(secs => sqlc.arg(initial_seconds)::float8 * power(2, f.failure_count)::float8) AS delay
    FROM environments f WHERE f.id = sqlc.arg(id)) tried
WHERE e.id = tried.id;

-- MarkEnvironmentError puts an environment in error at once, with why: a delivery of it failed for what no retry
-- changes, as its commit's /cobranch.yaml doesn't parse or plan.
-- name: MarkEnvironmentError :exec
UPDATE environments SET sync_status = 'error', failure_count = failure_count + 1, failure_reason = @reason, retry_at = NULL WHERE id = @id;

-- MarkObserved records that an environment was just compared with its cluster, or looked at by the schedule.
-- name: MarkObserved :exec
UPDATE environments SET observed_at = now() WHERE id = @id;

-- SetEnvironmentPaused pauses or resumes an environment.
-- name: SetEnvironmentPaused :exec
UPDATE environments SET paused = @paused WHERE id = @id;

-- SupersedeDeliveries cancels an environment's deliveries that haven't started applying, with the reason, but its
-- queued teardown unless @include_teardowns, and answers the kind and commit of each. A delivery of a commit whose
-- pod runs Terraform roots may be applying them, so it is left to end: ClaimDelivery holds the next until it does.
-- name: SupersedeDeliveries :many
UPDATE deliveries SET state = 'cancelled', reason = @reason, ended_at = now(), lease_until = NULL
WHERE environment_id = @environment_id AND state IN ('waiting', 'queued', 'rendering') AND (kind <> 'teardown' OR @include_teardowns::boolean)
  AND NOT (state = 'rendering' AND kind = 'deliver' AND terraform IS NOT NULL)
RETURNING id, kind, sha;

-- ActiveDeliveryAt finds an environment's newest delivery of a commit, and of a tag when it delivers tags, that hasn't
-- ended, locked until the transaction ends.
-- name: ActiveDeliveryAt :one
SELECT id, state FROM deliveries
WHERE environment_id = @environment_id AND sha = @sha AND tag IS NOT DISTINCT FROM sqlc.narg(tag)::text AND state IN ('waiting', 'queued', 'rendering', 'applying')
ORDER BY number DESC LIMIT 1
FOR UPDATE;

-- HasActiveDelivery reports whether any of an environment's deliveries hasn't ended.
-- name: HasActiveDelivery :one
SELECT EXISTS (SELECT 1 FROM deliveries WHERE environment_id = @environment_id
    AND state IN ('waiting', 'queued', 'rendering', 'applying', 'deleting'))::boolean;

-- HasActiveTeardown reports whether an environment's teardown is queued or deleting.
-- name: HasActiveTeardown :one
SELECT EXISTS (SELECT 1 FROM deliveries WHERE environment_id = @environment_id AND kind = 'teardown'
    AND state IN ('queued', 'deleting'))::boolean;

-- HasLiveEnvironments reports whether a repository has a live environment.
-- name: HasLiveEnvironments :one
SELECT EXISTS (SELECT 1 FROM environments WHERE repo_id = @repo_id AND deleted_at IS NULL)::boolean;

-- LiveBranchHeads lists a repository's live branches and their heads, by name.
-- name: LiveBranchHeads :many
SELECT name, head FROM branches WHERE repo_id = @repo_id AND archived_at IS NULL ORDER BY name;

-- name: InsertDelivery :exec
INSERT INTO deliveries (id, org_id, repo_id, number, environment_id, kind, sha, tag, trigger, push_id, state, reason, started_by, ended_at,
    terraform, images, buckets)
VALUES (@id, @org_id, @repo_id, @number, @environment_id, @kind, @sha, sqlc.narg(tag), @trigger, @push_id, @state, @reason, @started_by,
        CASE WHEN @state::text IN ('succeeded', 'failed', 'cancelled') THEN now() END, sqlc.narg(terraform), sqlc.narg(images), sqlc.narg(buckets));

-- EnvironmentsOf lists a repository's live environments, by target and then branch, of one branch when it is named,
-- with their targets' names.
-- name: EnvironmentsOf :many
SELECT sqlc.embed(e), t.name AS target_name
FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE e.repo_id = @repo_id AND e.deleted_at IS NULL AND (@branch::text = '' OR e.branch = @branch::text)
ORDER BY t.name, e.branch;

-- name: EnvironmentByID :one
SELECT sqlc.embed(e), t.name AS target_name
FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE e.repo_id = @repo_id AND e.id = @id AND e.deleted_at IS NULL;

-- EnvironmentForUpdate finds a live environment with its target's name, and locks it until the transaction ends.
-- name: EnvironmentForUpdate :one
SELECT sqlc.embed(e), t.name AS target_name
FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE e.repo_id = @repo_id AND e.id = @id AND e.deleted_at IS NULL
FOR UPDATE OF e;

-- LatestDeliveries finds the newest delivery of each of some environments, with its environment's target and branch,
-- the name of who started it and its commit's subject.
-- name: LatestDeliveries :many
SELECT DISTINCT ON (d.environment_id) sqlc.embed(d), t.name AS target_name, e.branch, p.display_name AS started_by_name, p.username AS started_by_username,
    coalesce(split_part(c.message, E'\n', 1), '')::text AS subject
FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
    LEFT JOIN principals p ON p.id = d.started_by LEFT JOIN commits c ON c.repo_id = d.repo_id AND c.sha = d.sha
WHERE d.environment_id = ANY (@ids::uuid[])
ORDER BY d.environment_id, d.number DESC;

-- DeliveriesOf lists a page of an environment's deliveries, newest first, from before a number (0 for the newest), of
-- the kinds named, or of every kind when none is, each with its commit's subject.
-- name: DeliveriesOf :many
SELECT sqlc.embed(d), t.name AS target_name, e.branch, p.display_name AS started_by_name, p.username AS started_by_username,
    coalesce(split_part(c.message, E'\n', 1), '')::text AS subject
FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
    LEFT JOIN principals p ON p.id = d.started_by LEFT JOIN commits c ON c.repo_id = d.repo_id AND c.sha = d.sha
WHERE d.environment_id = @environment_id AND (@before::bigint = 0 OR d.number < @before::bigint)
    AND (cardinality(@kinds::text[]) = 0 OR d.kind = ANY (@kinds::text[]))
ORDER BY d.number DESC
LIMIT @lim;

-- InventoryOf lists what an environment holds, in the order its last apply applied it, each with the root that applied
-- it and the number of the delivery whose apply recorded it.
-- name: InventoryOf :many
SELECT o.api_group, o.version, o.kind, o.namespace, o.name, o.health, o.message, o.readiness, o.created_at, o.root, d.number AS delivery_number
FROM environment_objects o LEFT JOIN deliveries d ON d.id = o.delivery_id
WHERE o.environment_id = @environment_id
ORDER BY o.position;

-- ClusterSecrets finds those of the secrets of ids, which a repository's targets name as their clusters, that are its
-- organization's, with the repository each belongs to, if any.
-- name: ClusterSecrets :many
SELECT s.id, s.org_id, s.repo_id, s.name
FROM secrets s JOIN repositories r ON r.org_id = s.org_id
WHERE r.id = @repo_id AND s.id = ANY (@ids::uuid[]);

-- ArchivedBranchDeliveries lists a page of an archived branch's deliveries, newest first, from before a number (0 for
-- the newest), of the kinds named, or of every kind when none is, each with its commit's subject: those of its name's
-- environments, torn down since or not, queued since its creation and before another branch took the name, so the
-- teardown its archiving queued is among them.
-- name: ArchivedBranchDeliveries :many
SELECT sqlc.embed(d), t.name AS target_name, e.branch, p.display_name AS started_by_name, p.username AS started_by_username,
    coalesce(split_part(c.message, E'\n', 1), '')::text AS subject
FROM branches b JOIN environments e ON e.repo_id = b.repo_id AND e.branch = b.name
    JOIN deliveries d ON d.environment_id = e.id JOIN delivery_targets t ON t.principal_id = e.target_id
    LEFT JOIN principals p ON p.id = d.started_by LEFT JOIN commits c ON c.repo_id = d.repo_id AND c.sha = d.sha
WHERE b.repo_id = @repo_id AND b.id = @branch_id AND b.archived_at IS NOT NULL
    AND d.queued_at >= b.created_at AND NOT EXISTS (SELECT 1 FROM branches n
        WHERE n.repo_id = b.repo_id AND n.name = b.name AND n.created_at > b.created_at AND n.created_at <= d.queued_at)
    AND (@before::bigint = 0 OR d.number < @before::bigint)
    AND (cardinality(@kinds::text[]) = 0 OR d.kind = ANY (@kinds::text[]))
ORDER BY d.number DESC
LIMIT @lim;

-- name: DeliveryByNumber :one
SELECT sqlc.embed(d), t.name AS target_name, e.branch, p.display_name AS started_by_name, p.username AS started_by_username,
    coalesce(split_part(c.message, E'\n', 1), '')::text AS subject
FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
    LEFT JOIN principals p ON p.id = d.started_by LEFT JOIN commits c ON c.repo_id = d.repo_id AND c.sha = d.sha
WHERE d.repo_id = @repo_id AND d.number = @number;

-- DeliveryRootsByNumber lists the roots of a repository's delivery, in the order it planned them, each Helm root with
-- its release and what its pod reported of it, but the objects.
-- name: DeliveryRootsByNumber :many
SELECT r.id, r.org_id, r.name, r.kind, r.depends_on, r.state, r.reason, r.started_at, r.ended_at, r.release_name, r.release_namespace,
    r.dropped, (r.report - 'objects')::jsonb AS report, r.objects, r.start_failed_at, r.start_attempt_count, r.start_retry_at, r.start_stalled_at
FROM delivery_roots r JOIN deliveries d ON d.id = r.delivery_id
WHERE d.repo_id = @repo_id AND d.number = @number
ORDER BY r.position;

-- ReleasesOf lists the Helm releases an environment holds, each with the number of the delivery that last installed
-- or upgraded it.
-- name: ReleasesOf :many
SELECT e.name, e.namespace, e.root, e.revision, e.status, e.chart, e.chart_version, e.notes, d.number AS delivery_number
FROM environment_releases e LEFT JOIN deliveries d ON d.id = e.delivery_id
WHERE e.environment_id = @environment_id
ORDER BY e.namespace, e.name;

-- DeliveryForUpdate finds a delivery by number with its environment's target, and locks it until the transaction ends.
-- name: DeliveryForUpdate :one
SELECT sqlc.embed(d), e.target_id, t.name AS target_name
FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
WHERE d.repo_id = @repo_id AND d.number = @number
FOR UPDATE OF d;

-- StartWaitingDelivery queues a waiting delivery for whoever started it.
-- name: StartWaitingDelivery :exec
UPDATE deliveries SET state = 'queued', reason = '', started_by = @started_by, queued_at = now()
WHERE id = @id AND state = 'waiting';

-- EndDelivery ends a delivery that hasn't ended: cancelled or failed, with the reason.
-- name: EndDelivery :exec
UPDATE deliveries SET state = @state::text, reason = @reason, ended_at = now(), lease_until = NULL WHERE id = @id;
