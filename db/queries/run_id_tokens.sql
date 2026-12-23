-- ID tokens for runs and deliveries (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/run-id-tokens.mdx).

-- RunIdentity finds what a run's ID token says of it, by the run's number, and locks the run until the transaction
-- ends, so that its tokens are counted one at a time.
-- name: RunIdentity :one
SELECT r.id, r.org_id, r.repo_id, r.job_id, r.number, r.sha, r.ref, r.trigger, r.definition, r.state, r.attempt,
    j.name AS job_name, o.slug AS org_slug, p.slug AS repo_slug
FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id JOIN organizations o ON o.id = r.org_id
    JOIN repositories p ON p.id = r.repo_id
WHERE r.repo_id = @repo_id AND r.number = @number
FOR UPDATE OF r;

-- RunIDTokensSince counts the ID tokens a run was issued since a time.
-- name: RunIDTokensSince :one
SELECT count(*) FROM events WHERE subject_id = @run_id::uuid AND kind = 'run.id_token_issued' AND at > @since;

-- name: CountRunIDToken :exec
UPDATE job_runs SET id_tokens_issued = id_tokens_issued + 1 WHERE id = $1;

-- RunIDTokenAudiences lists the audiences a run was issued ID tokens for, in order.
-- name: RunIDTokenAudiences :many
SELECT DISTINCT (details ->> 'audience')::text AS audience FROM events
WHERE subject_id = @run_id::uuid AND kind = 'run.id_token_issued'
ORDER BY audience;

-- DeliveryIdentity finds what a delivery's ID token says of it, by the delivery's number, while it runs Terraform
-- roots, image roots or bucket roots, and locks the delivery until the transaction ends, so that its tokens are counted one at a
-- time; no row for one that ended or runs none of them.
-- name: DeliveryIdentity :one
SELECT d.id, d.org_id, d.repo_id, d.number, d.kind, d.environment_id, d.terraform, d.images, d.buckets, e.branch, d.tag, e.target_id, t.name AS target_name,
    o.slug AS org_slug, p.slug AS repo_slug, d.dry_run
FROM deliveries d JOIN environments e ON e.id = d.environment_id JOIN delivery_targets t ON t.principal_id = e.target_id
    JOIN organizations o ON o.id = d.org_id JOIN repositories p ON p.id = d.repo_id
WHERE d.repo_id = @repo_id AND d.number = @number AND (d.terraform IS NOT NULL OR d.images IS NOT NULL OR d.buckets IS NOT NULL)
    AND d.state IN ('queued', 'rendering', 'deleting')
FOR UPDATE OF d;

-- DeliveryIDTokensSince counts the ID tokens a delivery was issued since a time.
-- name: DeliveryIDTokensSince :one
SELECT count(*) FROM events WHERE subject_id = @delivery_id::uuid AND kind = 'delivery.id_token_issued' AND at > @since;
