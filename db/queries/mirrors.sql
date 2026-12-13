-- name: Mirrors :many
SELECT id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared
FROM mirrors WHERE org_id = @org_id AND repo_id = @repo_id ORDER BY created_at, id;

-- name: Mirror :one
SELECT id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared
FROM mirrors WHERE id = $1;

-- MirrorForUpdate locks a mirror to the end of the transaction.
-- name: MirrorForUpdate :one
SELECT id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared
FROM mirrors WHERE id = $1 FOR UPDATE;

-- LockMirroredRepository locks the organization's repository to the end of the transaction, so two mirrors added at
-- once are counted one after the other: no row when the repository isn't the organization's, or is being deleted.
-- name: LockMirroredRepository :one
SELECT id FROM repositories WHERE id = @repo_id AND org_id = @org_id AND deleting_at IS NULL FOR NO KEY UPDATE;

-- MirrorPolicy reads what the installation allows of mirrors: whether it allows them, the hosts their remotes may be on,
-- none for any, and the most a repository keeps, NULL for the default.
-- name: MirrorPolicy :one
SELECT mirrors, mirror_hosts, mirrors_per_repository FROM installation_settings;

-- LinkGitHubInstallation links an installation of the GitHub App to the organization, unless one has already: then it
-- keeps the one it is.
-- name: LinkGitHubInstallation :exec
INSERT INTO github_installations (id, org_id, account_id, account_login, account_type, linked_by)
VALUES (@id, @org_id, @account_id, @account_login, @account_type, @actor_id::uuid)
ON CONFLICT (id) DO NOTHING;

-- GitHubInstallationLinked reports whether the organization linked the installation of the GitHub App: as policy
-- organization shows it, the installation another organization linked isn't there.
-- name: GitHubInstallationLinked :one
SELECT EXISTS (SELECT 1 FROM github_installations WHERE id = @id AND org_id = @org_id);

-- GitHubApp reads the installation's GitHub App, its private key and its client's secret sealed.
-- name: GitHubApp :one
SELECT github_app_id, github_app_slug, github_app_client_id, github_app_client_secret, github_app_private_key FROM installation_settings;

-- name: CountMirrors :one
SELECT count(*) FROM mirrors WHERE repo_id = @repo_id;

-- MirrorCredential finds the secret a mirror of the organization's may name as its credential, with the repository
-- whose settings hold it, NULL for the organization's own.
-- name: MirrorCredential :one
SELECT id, repo_id FROM secrets WHERE id = @id AND org_id = @org_id;

-- InsertMirror makes a mirror a principal of its organization, named after its remote, and due its first sync at once.
-- A GitHub mirror names no secret, and the installation and the repository of GitHub's it pushes to.
-- name: InsertMirror :one
WITH principal AS (
    INSERT INTO principals (id, kind, display_name, created_at, org_id, created_by)
    VALUES (@principal_id, 'mirror', @display_name, now(), @org_id, @actor_id::uuid)
)
INSERT INTO mirrors (id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift,
    github_installation_id, github_repository_id, due_at, created_by, updated_by)
VALUES (@id, @org_id, @repo_id, @principal_id, @url, @host, @username, sqlc.narg(secret_id)::uuid, sqlc.narg(ssh_host_key),
    sqlc.narg(ca_certificate), @visibility, @on_drift, sqlc.narg(github_installation_id)::bigint, sqlc.narg(github_repository_id)::bigint,
    now(), @actor_id::uuid, @actor_id::uuid)
RETURNING id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared;

-- ChangeMirror writes what a person sets of a mirror. A stale mirror, one whose remote or credential changed, forgets
-- what it synced and is due at once; a paused one is due nothing, and one resumed behind its repository is due at once.
-- One on another remote also forgets what its last sync and inspection said of the remote it left.
-- A stale or paused one also drops the lease of a sync in flight, whose result is then of a mirror that no longer is.
-- A stale one forgets its plan and the one confirmed, which were of the remote it left, and waits no longer.
-- One resumed is due its check at once, whatever its repository did meanwhile.
-- name: ChangeMirror :one
UPDATE mirrors SET url = @url, username = @username, secret_id = sqlc.narg(secret_id)::uuid, ssh_host_key = sqlc.narg(ssh_host_key),
    ca_certificate = sqlc.narg(ca_certificate), visibility = @visibility, on_drift = @on_drift,
    state = CASE WHEN @stale::bool AND @state::text = 'waiting' THEN 'active' ELSE @state END,
    plan = CASE WHEN @stale::bool THEN NULL ELSE plan END,
    plan_id = CASE WHEN @stale::bool THEN NULL ELSE plan_id END,
    confirmed_plan_id = CASE WHEN @stale::bool THEN NULL ELSE confirmed_plan_id END,
    synced_generation = CASE WHEN @stale::bool THEN 0 ELSE synced_generation END,
    due_at = CASE WHEN @state::text = 'paused' THEN NULL
                  WHEN @stale::bool OR state = 'paused' THEN now()
                  ELSE due_at END,
    due_trigger = CASE WHEN @state::text <> 'paused' AND (@stale::bool OR state = 'paused') THEN 'change' ELSE due_trigger END,
    remote_refs = CASE WHEN url <> @url THEN NULL ELSE remote_refs END,
    behind_since = CASE WHEN @stale::bool THEN coalesce(behind_since, now()) ELSE behind_since END,
    lease_until = CASE WHEN @stale::bool OR @state::text = 'paused' THEN NULL ELSE lease_until END,
    attempts = CASE WHEN @stale::bool THEN 0 ELSE attempts END,
    sync = CASE WHEN @stale::bool THEN 'pending' ELSE sync END,
    sync_reason = CASE WHEN @stale::bool THEN NULL ELSE sync_reason END,
    synced_at = CASE WHEN url <> @url THEN NULL ELSE synced_at END,
    checked_at = CASE WHEN url <> @url THEN NULL ELSE checked_at END,
    protection = CASE WHEN url <> @url THEN 'unverified' ELSE protection END,
    protection_reason = CASE WHEN url <> @url THEN NULL ELSE protection_reason END,
    updated_by = @actor_id::uuid, updated_at = now()
WHERE id = @id
RETURNING id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared;

-- NameMirrorPrincipal names a mirror's principal after its remote.
-- name: NameMirrorPrincipal :exec
UPDATE principals SET display_name = @display_name WHERE id = @id AND kind = 'mirror';

-- DeleteMirror deletes a mirror; trigger delete_principal takes its principal and the grants it holds.
-- name: DeleteMirror :exec
DELETE FROM mirrors WHERE id = $1;

-- MarkMirrorDeleting turns a mirror deleting, as a person asks: it syncs no more, waits for nobody, and is due at once
-- for the mirror worker, which has its host's adapter undo what it applied to the remote, then deletes it. A sync in
-- flight keeps its lease, so the worker undoes what that sync applies too.
-- name: MarkMirrorDeleting :exec
UPDATE mirrors SET state = 'deleting', due_at = now(), due_trigger = 'change', attempts = 0, plan = NULL, plan_id = NULL,
    confirmed_plan_id = NULL, sync = CASE WHEN sync = 'syncing' THEN sync ELSE 'pending' END,
    sync_reason = CASE WHEN sync = 'syncing' THEN sync_reason ELSE NULL END,
    updated_by = @actor_id::uuid, updated_at = now()
WHERE id = @id AND state <> 'deleting';

-- RemoveMirror deletes a mirror being deleted, if the worker still holds it under the lease it claimed, once its
-- remote is let go; trigger delete_principal takes its principal and the grants it holds.
-- name: RemoveMirror :execrows
DELETE FROM mirrors WHERE id = @id AND lease_until = @lease_until AND state = 'deleting';

-- DeleteMirrorGrants takes every role a mirror's principal holds on secrets: a mirror aimed elsewhere keeps no
-- credential until someone who may grants it one again.
-- name: DeleteMirrorGrants :execrows
DELETE FROM grants WHERE principal_id = @principal_id AND scope = 'secret';

-- WantMirrors marks the repository's mirrors behind it, as its refs move: each wants one generation more, and an
-- active one is due two seconds on at the latest, so a burst of pushes is one sync. A paused mirror whose last sync
-- failed keeps saying why, which is what paused it when its remote turned public, until someone resumes it.
-- name: WantMirrors :exec
UPDATE mirrors SET wanted_generation = wanted_generation + 1, due_trigger = 'push', behind_since = coalesce(behind_since, now()),
    due_at = CASE WHEN state = 'active' THEN least(due_at, now() + interval '2 seconds') ELSE due_at END,
    sync = CASE WHEN sync = 'syncing' OR (state = 'paused' AND sync = 'failed') THEN sync ELSE 'pending' END,
    sync_reason = CASE WHEN sync = 'syncing' OR (state = 'paused' AND sync = 'failed') THEN sync_reason ELSE NULL END
WHERE repo_id = @repo_id;

-- ClaimMirror claims the mirror that has been due longest and that no worker holds, an active one or one being
-- deleted, for lease_seconds, and answers it with the generation its repository is at, which its sync will have
-- carried, the slugs that name the repository in the Console's paths, and whether its repository is being deleted, by
-- itself or with its organization. Mirrors other workers are claiming are skipped, and so are active ones while the
-- installation forbids mirrors or their repository is being deleted, and active public ones whose repository's newest publication check isn't clean:
-- they publish the repository. One being deleted is claimed all the same, to let its remote go.
-- name: ClaimMirror :one
UPDATE mirrors SET lease_until = now() + make_interval(secs => @lease_seconds::float8), sync = 'syncing', sync_reason = NULL
WHERE id = (
    SELECT m.id FROM mirrors m
    WHERE m.due_at <= now() AND (m.lease_until IS NULL OR m.lease_until < now())
        AND (m.state = 'deleting' OR (m.state = 'active' AND (SELECT s.mirrors FROM installation_settings s) = 'allowed'
            AND NOT EXISTS (SELECT 1 FROM organizations o WHERE o.id = m.org_id AND o.deleting_at IS NOT NULL)
            AND NOT EXISTS (SELECT 1 FROM repositories r WHERE r.id = m.repo_id AND r.deleting_at IS NOT NULL)
            AND (m.visibility = 'private' OR publication_check_clean(m.repo_id))))
    ORDER BY m.due_at, m.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared,
    wanted_generation, synced_generation, attempts, lease_until, confirmed_plan_id, due_trigger, remote_refs,
    (SELECT o.slug FROM organizations o WHERE o.id = mirrors.org_id)::text AS org_slug,
    (SELECT r.slug FROM repositories r WHERE r.id = mirrors.repo_id)::text AS repo_slug,
    (EXISTS (SELECT 1 FROM organizations o WHERE o.id = mirrors.org_id AND o.deleting_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM repositories r WHERE r.id = mirrors.repo_id AND r.deleting_at IS NOT NULL))::boolean AS repo_deleting;

-- FinishMirror records how a sync ended, if the worker still holds the mirror under the lease it claimed: one that
-- carried the generation it claimed is in sync, unless its repository moved on meanwhile, which makes it due at once;
-- otherwise it is due its next check at due_at, as the reconciler has it. One that failed is due again at due_at, or
-- not at all without one, until someone changes it. One that found a remote whose history its first sync would
-- overwrite, or what someone else wrote to the remote of a mirror that pauses on drift, leaves the mirror waiting,
-- with its plan, due nothing until someone confirms it. One that found a private mirror's remote made public pauses
-- the mirror, due nothing until someone resumes it. remote_refs, when the sync learned it, is what the remote holds
-- now, and protection, when the sync inspected it, what the host's adapter found of the remote's protection.
-- A sync of a mirror that turned deleting meanwhile leaves it deleting and due at once, so the worker undoes what the
-- sync applied too; a mirror being deleted whose remote couldn't be let go is due again at due_at, as a failed sync is.
-- name: FinishMirror :execrows
UPDATE mirrors SET lease_until = NULL,
    state = CASE WHEN @waiting::bool AND state <> 'deleting' THEN 'waiting' WHEN @paused::bool AND state <> 'deleting' THEN 'paused' ELSE state END,
    plan = CASE WHEN @waiting::bool THEN sqlc.narg(plan)::jsonb ELSE NULL END,
    plan_id = CASE WHEN @waiting::bool THEN sqlc.narg(plan_id)::text ELSE NULL END,
    confirmed_plan_id = CASE WHEN @synced::bool OR @waiting::bool THEN NULL ELSE confirmed_plan_id END,
    synced_generation = CASE WHEN @synced::bool THEN @generation::bigint ELSE synced_generation END,
    attempts = CASE WHEN state = 'deleting' AND NOT @claimed_deleting::bool THEN 0
                    WHEN @synced::bool OR @waiting::bool OR @paused::bool THEN 0 ELSE attempts + 1 END,
    sync = CASE WHEN @waiting::bool THEN 'pending' WHEN NOT @synced::bool THEN 'failed'
                WHEN wanted_generation > @generation::bigint THEN 'pending' ELSE 'in_sync' END,
    sync_reason = sqlc.narg(reason),
    synced_at = CASE WHEN @synced::bool THEN now() ELSE synced_at END,
    checked_at = CASE WHEN @checked::bool THEN now() ELSE checked_at END,
    due_at = CASE WHEN state = 'deleting' AND NOT @claimed_deleting::bool THEN now()
                  WHEN @synced::bool AND wanted_generation > @generation::bigint THEN now()
                  ELSE sqlc.narg(due_at)::timestamptz END,
    due_trigger = CASE WHEN state = 'deleting' THEN due_trigger
                       WHEN @synced::bool AND wanted_generation > @generation::bigint THEN 'push'
                       WHEN @synced::bool THEN 'reconcile' ELSE due_trigger END,
    remote_refs = coalesce(sqlc.narg(remote_refs)::jsonb, remote_refs),
    protection = coalesce(sqlc.narg(protection)::text, protection),
    protection_reason = CASE WHEN sqlc.narg(protection)::text IS NULL THEN protection_reason ELSE sqlc.narg(protection_reason)::text END,
    behind_since = CASE WHEN @synced::bool AND wanted_generation > @generation::bigint THEN now()
                        WHEN @synced::bool THEN NULL ELSE behind_since END
WHERE id = @id AND lease_until = @lease_until;

-- MirrorPlan reads what a mirror's first sync waits to do on its remote, as the worker last found it.
-- name: MirrorPlan :one
SELECT plan, plan_id, checked_at FROM mirrors WHERE id = $1;

-- SyncMirror makes a mirror due at once, as a person asks: an active one, or a waiting one whose plan they confirm by
-- its ID, which the mirror then carries out. It answers no row for a paused mirror, or a plan that is no longer the
-- mirror's.
-- name: SyncMirror :one
UPDATE mirrors SET state = 'active', due_at = now(), due_trigger = 'request', attempts = 0,
    confirmed_plan_id = CASE WHEN state = 'waiting' THEN plan_id ELSE confirmed_plan_id END,
    plan = NULL, plan_id = NULL,
    sync = CASE WHEN sync = 'syncing' THEN sync ELSE 'pending' END,
    sync_reason = CASE WHEN sync = 'syncing' THEN sync_reason ELSE NULL END,
    updated_by = @actor_id::uuid, updated_at = now()
WHERE id = @id AND (state = 'active' OR (state = 'waiting' AND plan_id = sqlc.narg(plan_id)::text))
RETURNING id, org_id, repo_id, principal_id, url, host, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state,
    sync, sync_reason, synced_at, protection, protection_reason, checked_at, github_installation_id, github_repository_id, version, created_by,
    created_at, updated_by, updated_at, (visibility = 'private' OR publication_check_clean(repo_id))::bool AS publication_cleared;

-- InsertMirrorSync keeps a sync in its mirror's history.
-- name: InsertMirrorSync :exec
INSERT INTO mirror_syncs (org_id, mirror_id, trigger, generation, started_at, created_count, moved_count, deleted_count, drift, result, reason)
VALUES (@org_id, @mirror_id, @trigger, @generation, @started_at, @created_count, @moved_count, @deleted_count, @drift, @result, sqlc.narg(reason));

-- DeleteOldMirrorSyncs drops the syncs of a mirror's history that ended before a time.
-- name: DeleteOldMirrorSyncs :exec
DELETE FROM mirror_syncs WHERE mirror_id = @mirror_id AND finished_at < @before;

-- MirrorSyncs lists a mirror's history, the newest sync first, from before the sync that before_at and before_id name,
-- or from the newest without one.
-- name: MirrorSyncs :many
SELECT id, trigger, generation, started_at, finished_at, created_count, moved_count, deleted_count, drift, result, reason
FROM mirror_syncs
WHERE mirror_id = @mirror_id
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (finished_at, id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY finished_at DESC, id DESC LIMIT @row_limit;

-- MirrorStandings counts every organization's mirrors by where they stand, a paused, waiting or deleting one by its
-- state, a public one whose repository's newest publication check isn't clean as checking, and any other active one
-- by its sync, with how long the one furthest behind its repository has been.
-- name: MirrorStandings :many
SELECT (CASE WHEN state = 'active' AND visibility = 'public' AND NOT publication_check_clean(repo_id) THEN 'checking'
             WHEN state = 'active' THEN sync ELSE state END)::text AS standing, count(*) AS mirror_count,
    coalesce(extract(epoch FROM now() - min(behind_since)), 0)::float8 AS lag_seconds
FROM mirrors GROUP BY 1;

-- StartPublicationChecks starts a publication check, pending and due at once, of each repository whose public mirror,
-- but one being deleted, waits for one that nothing started: a repository never checked, or whose newest check finished before the mirror
-- was added. Adding a public mirror starts its check or joins the unfinished one, so only a mirror a server older than
-- the checks added, while they rolled out, waits so. Each reads the sources a check of a repository reads, which the
-- store names, never the column's default. The checks are Cobranch's own, so they name nobody. It locks each
-- repository first, as LockCheckedRepository does, so a check someone starts meanwhile is made before or after it, never
-- between their read and write of the unfinished one; and it skips a repository whose check started while it waited
-- for the lock, which its snapshot, taken before, doesn't see.
-- name: StartPublicationChecks :execrows
WITH waiting AS (
    SELECT r.id, r.org_id FROM repositories r
    WHERE r.id IN (
        SELECT m.repo_id FROM mirrors m
        LEFT JOIN LATERAL (
            SELECT c.id, c.finished_at FROM publication_checks c WHERE c.repo_id = m.repo_id ORDER BY c.created_at DESC, c.id DESC LIMIT 1
        ) newest ON true
        WHERE m.visibility = 'public' AND m.state <> 'deleting' AND (newest.id IS NULL OR newest.finished_at < m.created_at))
    ORDER BY r.id FOR NO KEY UPDATE
)
INSERT INTO publication_checks (id, org_id, repo_id, sources)
SELECT uuidv7(), waiting.org_id, waiting.id, @sources::text[] FROM waiting
ON CONFLICT DO NOTHING;

-- MirrorProtections counts every organization's mirrors by their remotes' protection, but those being deleted, whose
-- protection is going.
-- name: MirrorProtections :many
SELECT protection, count(*) AS mirror_count FROM mirrors WHERE state <> 'deleting' GROUP BY protection;
