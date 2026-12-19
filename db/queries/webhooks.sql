-- name: Webhooks :many
SELECT id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at
FROM webhooks WHERE org_id = @org_id AND repo_id IS NOT DISTINCT FROM sqlc.narg(repo_id)::uuid ORDER BY created_at, id;

-- name: Webhook :one
SELECT id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at
FROM webhooks WHERE id = $1;

-- WebhookCount counts the webhooks of the organization's own (repo_id NULL) or of one of its repositories.
-- name: WebhookCount :one
SELECT count(*)::int FROM webhooks WHERE org_id = @org_id AND repo_id IS NOT DISTINCT FROM sqlc.narg(repo_id)::uuid;

-- InsertWebhook writes a webhook where it lives, a repository's only if the repository is the organization's: no row
-- otherwise.
-- name: InsertWebhook :one
INSERT INTO webhooks (id, org_id, repo_id, url, events, branches, issues, body_format, header_names, sealed_headers, sealed_signing_secret,
    signing_secret_hint, created_by, updated_by)
SELECT @id, @org_id, sqlc.narg(repo_id)::uuid, @url, @events::text[], @branches::text[], @issues::integer[], @body_format, @header_names::text[],
    sqlc.narg(sealed_headers)::bytea, @sealed_signing_secret, @signing_secret_hint, @actor_id::uuid, @actor_id::uuid
WHERE sqlc.narg(repo_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM repositories WHERE id = sqlc.narg(repo_id)::uuid AND org_id = @org_id)
RETURNING id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at;

-- WebhookForUpdate locks a webhook to the end of the transaction.
-- name: WebhookForUpdate :one
SELECT id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at
FROM webhooks WHERE id = $1 FOR UPDATE;

-- WebhookSealedHeaders reads a webhook's header names with their values, sealed together; NULL without headers.
-- name: WebhookSealedHeaders :one
SELECT header_names, sealed_headers FROM webhooks WHERE id = $1;

-- ReplaceWebhook replaces what a manager sets of a webhook: its receiver, its events, the branches and issues it
-- watches, its body's format and its headers, sealed together.
-- name: ReplaceWebhook :one
UPDATE webhooks SET url = @url, events = @events::text[], branches = @branches::text[], issues = @issues::integer[], body_format = @body_format,
    header_names = @header_names::text[],
    sealed_headers = sqlc.narg(sealed_headers)::bytea, updated_by = @actor_id::uuid, updated_at = now()
WHERE id = @id
RETURNING id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at;

-- ReplaceWebhookSigningSecret gives a webhook a new signing secret, sealed, and its hint.
-- name: ReplaceWebhookSigningSecret :one
UPDATE webhooks SET sealed_signing_secret = @sealed_signing_secret, signing_secret_hint = @signing_secret_hint, updated_by = @actor_id::uuid,
    updated_at = now()
WHERE id = @id
RETURNING id, org_id, repo_id, url, events, branches, issues, body_format, header_names, signing_secret_hint, version, created_by, created_at, updated_by, updated_at;

-- DeleteWebhook deletes a webhook and, with it, its deliveries.
-- name: DeleteWebhook :exec
DELETE FROM webhooks WHERE id = $1;

-- WebhookDeliveries reads a page of a webhook's deliveries, newest first, from the one queued before
-- (before_queued_at, before_id), or from the newest when before_id is NULL.
-- name: WebhookDeliveries :many
SELECT d.id, d.event_id, d.event_kind, d.event, d.state, d.queued_at, d.due_at, d.attempt_count, d.attempted_at, d.status_code, d.reason, d.ended_at
FROM webhook_deliveries d
WHERE d.webhook_id = @webhook_id
  AND (sqlc.narg(before_id)::uuid IS NULL OR (d.queued_at, d.id) < (@before_queued_at::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY d.queued_at DESC, d.id DESC
LIMIT @limit_count;

-- ClaimWebhookDelivery claims the pending delivery due first, whichever webhook's, that no replica holds: it holds it
-- until lease_until, and answers it with its webhook's receiver, body format and sealed headers and signing secret.
-- name: ClaimWebhookDelivery :one
WITH due AS (
    SELECT d.id FROM webhook_deliveries d
    WHERE d.state = 'pending' AND d.due_at <= now() AND (d.lease_until IS NULL OR d.lease_until < now())
    ORDER BY d.due_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE webhook_deliveries d SET lease_until = @lease_until::timestamptz
FROM due, webhooks w
WHERE d.id = due.id AND w.id = d.webhook_id
RETURNING d.id, d.org_id, d.webhook_id, d.event_id, d.event_kind, d.event, d.queued_at, d.attempt_count, w.url, w.body_format,
    w.header_names, w.sealed_headers, w.sealed_signing_secret;

-- EndWebhookDelivery ends a pending delivery's try, which the receiver answered status_code (NULL for none), as state:
-- delivered or failed for good, or pending again, due at due_at, after it failed with reason.
-- name: EndWebhookDelivery :execrows
UPDATE webhook_deliveries SET state = @state, due_at = @due_at::timestamptz, lease_until = NULL, attempt_count = attempt_count + 1,
    attempted_at = now(), status_code = sqlc.narg(status_code)::int, reason = @reason,
    ended_at = CASE WHEN @state = 'pending' THEN NULL ELSE now() END
WHERE id = @id AND state = 'pending';

-- DeleteWebhookDeliveriesBefore deletes the deliveries queued before before, of every organization.
-- name: DeleteWebhookDeliveriesBefore :execrows
DELETE FROM webhook_deliveries WHERE queued_at < @before::timestamptz;
