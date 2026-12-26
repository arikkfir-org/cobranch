-- LockCheckedRepository locks the organization's repository to the end of the transaction, so two checks started at
-- once are made one after the other: no row when the repository isn't the organization's, or is being deleted.
-- name: LockCheckedRepository :one
SELECT id FROM repositories WHERE id = @repo_id AND org_id = @org_id AND deleting_at IS NULL FOR NO KEY UPDATE;

-- LockCheckedOrganization locks the organization to the end of the transaction, so two checks of its own content
-- started at once are made one after the other.
-- name: LockCheckedOrganization :one
SELECT id FROM organizations WHERE id = @org_id FOR NO KEY UPDATE;

-- UnfinishedPublicationCheck finds the repository's check that is pending or being scanned, or the organization's
-- own when repo_id is NULL, which each has one of at most.
-- name: UnfinishedPublicationCheck :one
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.annotation_count, c.run_count, c.log_count, c.skipped_log_count, c.issue_count,
    c.label_count, c.comment_count, c.review_count, c.delivery_count, c.environment_count, c.artifact_count, c.reader_version, c.scanned_at, c.truncated, c.created_by, c.created_at,
    c.started_at, c.finished_at, c.version,
    0::bigint AS finding_count, 0::bigint AS open_finding_count, false AS stale
FROM publication_checks c
WHERE c.org_id = @org_id AND (c.repo_id = sqlc.narg(repo_id)::uuid OR (sqlc.narg(repo_id)::uuid IS NULL AND c.repo_id IS NULL)) AND c.state IN ('pending', 'scanning');

-- InsertPublicationCheck writes a check, pending and due at once.
-- name: InsertPublicationCheck :one
INSERT INTO publication_checks (id, org_id, repo_id, sources, created_by)
VALUES (@id, @org_id, @repo_id, @sources, @actor_id::uuid)
RETURNING id, org_id, repo_id, state, reason, sources, refs, file_count, skipped_file_count, commit_count, tag_count,
    searched_secret_count, unsearched_secret_count, annotation_count, run_count, log_count, skipped_log_count, issue_count, label_count,
    comment_count, review_count, delivery_count, environment_count, artifact_count, reader_version, scanned_at, truncated, created_by, created_at, started_at,
    finished_at, version,
    0::bigint AS finding_count, 0::bigint AS open_finding_count, false AS stale;

-- PublicationCheck reads a check with how many findings it has, how many of them nobody decided, and whether what it
-- read changed after it began to read (publication_changes).
-- name: PublicationCheck :one
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.annotation_count, c.run_count, c.log_count, c.skipped_log_count, c.issue_count,
    c.label_count, c.comment_count, c.review_count, c.delivery_count, c.environment_count, c.artifact_count, c.reader_version, c.scanned_at, c.truncated, c.created_by, c.created_at,
    c.started_at, c.finished_at, c.version,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id) AS finding_count,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id AND f.decision IS NULL) AS open_finding_count,
    EXISTS (SELECT 1 FROM publication_changes ch WHERE ch.org_id = c.org_id AND ch.repo_id IS NOT DISTINCT FROM c.repo_id
        AND ch.changed_at > c.scanned_at) AS stale
FROM publication_checks c WHERE c.id = $1;

-- PublicationChecks lists a repository's checks, or the organization's own when repo_id is NULL, the newest first,
-- from before the check that before_at and before_id name, or from the newest without one, each with how many findings
-- it has, how many nobody decided, and whether it is stale.
-- name: PublicationChecks :many
SELECT c.id, c.org_id, c.repo_id, c.state, c.reason, c.sources, c.refs, c.file_count, c.skipped_file_count, c.commit_count, c.tag_count,
    c.searched_secret_count, c.unsearched_secret_count, c.annotation_count, c.run_count, c.log_count, c.skipped_log_count, c.issue_count,
    c.label_count, c.comment_count, c.review_count, c.delivery_count, c.environment_count, c.artifact_count, c.reader_version, c.scanned_at, c.truncated, c.created_by, c.created_at,
    c.started_at, c.finished_at, c.version,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id) AS finding_count,
    (SELECT count(*) FROM publication_findings f WHERE f.check_id = c.id AND f.decision IS NULL) AS open_finding_count,
    EXISTS (SELECT 1 FROM publication_changes ch WHERE ch.org_id = c.org_id AND ch.repo_id IS NOT DISTINCT FROM c.repo_id
        AND ch.changed_at > c.scanned_at) AS stale
FROM publication_checks c
WHERE c.org_id = @org_id AND (c.repo_id = sqlc.narg(repo_id)::uuid OR (sqlc.narg(repo_id)::uuid IS NULL AND c.repo_id IS NULL))
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (c.created_at, c.id) < (sqlc.narg(before_at)::timestamptz, @before_id::uuid))
ORDER BY c.created_at DESC, c.id DESC LIMIT @row_limit;

-- PublicationFindings lists a check's findings in the order it found them, each with its secret's name as it is now,
-- or as the check found it once the secret is gone.
-- name: PublicationFindings :many
SELECT f.id, f.check_id, f.kind, f.rule, f.secret_id, coalesce(s.name, f.secret_name, '')::text AS secret_name, f.object_kind, f.object_sha,
    f.object_id, f.object_number, f.commit_sha, f.path, f.field, f.line, f.occurrence_count, f.decision, f.decided_by, f.decided_at, f.version
FROM publication_findings f LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.check_id = $1 ORDER BY f.id;

-- PublicationFinding reads a finding.
-- name: PublicationFinding :one
SELECT f.id, f.check_id, f.kind, f.rule, f.secret_id, coalesce(s.name, f.secret_name, '')::text AS secret_name, f.object_kind, f.object_sha,
    f.object_id, f.object_number, f.commit_sha, f.path, f.field, f.line, f.occurrence_count, f.decision, f.decided_by, f.decided_at, f.version
FROM publication_findings f LEFT JOIN secrets s ON s.id = f.secret_id
WHERE f.id = $1;

-- PublicationFindingVersion locks a finding to the end of the transaction and reads its version, with its check and
-- organization, for the event of its decision.
-- name: PublicationFindingVersion :one
SELECT f.version, f.check_id, c.org_id, c.repo_id FROM publication_findings f JOIN publication_checks c ON c.id = f.check_id
WHERE f.id = $1 FOR UPDATE OF f;

-- DecidePublicationFinding records what a person decided of a finding, or takes the decision back with none.
-- name: DecidePublicationFinding :exec
UPDATE publication_findings SET decision = sqlc.narg(decision)::text,
    decided_by = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE @actor_id::uuid END,
    decided_at = CASE WHEN sqlc.narg(decision)::text IS NULL THEN NULL ELSE now() END
WHERE id = @id;

-- ClaimPublicationCheck claims the check that has been due longest and that no worker holds, for lease_seconds: a
-- pending one, or one a worker that stopped was scanning, whose scan counts as a failed attempt. Checks other workers
-- are claiming are skipped.
-- name: ClaimPublicationCheck :one
UPDATE publication_checks SET state = 'scanning', lease_until = now() + make_interval(secs => @lease_seconds::float8), started_at = now(),
    attempts = attempts + CASE WHEN state = 'scanning' THEN 1 ELSE 0 END
WHERE id = (
    SELECT c.id FROM publication_checks c
    WHERE c.state IN ('pending', 'scanning') AND c.due_at <= now() AND (c.lease_until IS NULL OR c.lease_until < now())
    ORDER BY c.due_at, c.id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING id, org_id, repo_id, state, reason, sources, refs, file_count, skipped_file_count, commit_count, tag_count,
    searched_secret_count, unsearched_secret_count, annotation_count, run_count, log_count, skipped_log_count, issue_count, label_count,
    comment_count, review_count, delivery_count, environment_count, artifact_count, reader_version, scanned_at, truncated, created_by, created_at, started_at,
    finished_at, version,
    attempts, lease_until;

-- FinishPublicationCheck records how a scan ended, if the worker still holds the check under the lease it claimed: a
-- check done or failed is due nothing more, and one whose attempt failed is pending again until due_at. A check done
-- names the sources its scan read, and the version of what its worker reads.
-- name: FinishPublicationCheck :execrows
UPDATE publication_checks SET state = @state, reason = sqlc.narg(reason), lease_until = NULL,
    due_at = sqlc.narg(due_at)::timestamptz,
    attempts = CASE WHEN @state::text = 'done' THEN attempts ELSE attempts + 1 END,
    finished_at = CASE WHEN @state::text IN ('done', 'failed') THEN now() ELSE NULL END,
    refs = coalesce(sqlc.narg(refs)::jsonb, refs),
    file_count = @file_count, skipped_file_count = @skipped_file_count, commit_count = @commit_count, tag_count = @tag_count,
    searched_secret_count = @searched_secret_count, unsearched_secret_count = @unsearched_secret_count,
    annotation_count = @annotation_count, run_count = @run_count, log_count = @log_count, skipped_log_count = @skipped_log_count,
    issue_count = @issue_count, label_count = @label_count, comment_count = @comment_count, review_count = @review_count,
    delivery_count = @delivery_count, environment_count = @environment_count, artifact_count = @artifact_count,
    scanned_at = sqlc.narg(scanned_at)::timestamptz,
    reader_version = CASE WHEN @state::text = 'done' THEN @reader_version::integer ELSE 0 END,
    sources = CASE WHEN @state::text = 'done' THEN coalesce(sqlc.narg(sources)::text[], sources) ELSE sources END,
    truncated = @truncated
WHERE id = @id AND lease_until = @lease_until;

-- InsertPublicationFindings writes a check's findings, one for each element of the arrays, in their order: an empty
-- rule, secret ID, secret name, object SHA, object ID, commit, path or field, and a zero object number or line, is none.
-- name: InsertPublicationFindings :exec
INSERT INTO publication_findings (id, org_id, check_id, kind, rule, secret_id, secret_name, object_kind, object_sha, object_id, object_number,
    commit_sha, path, field, line, occurrence_count)
SELECT unnest(@ids::uuid[]), @org_id::uuid, @check_id::uuid, unnest(@kinds::text[]), nullif(unnest(@rules::text[]), ''),
    nullif(unnest(@secret_ids::text[]), '')::uuid, nullif(unnest(@secret_names::text[]), ''), unnest(@object_kinds::text[]),
    nullif(unnest(@object_shas::text[]), ''), nullif(unnest(@object_ids::text[]), '')::uuid, nullif(unnest(@object_numbers::bigint[]), 0),
    nullif(unnest(@commit_shas::text[]), ''), nullif(unnest(@paths::text[]), ''), nullif(unnest(@fields::text[]), ''),
    nullif(unnest(@lines::int[]), 0), unnest(@occurrence_counts::int[]);

-- PublishedOrganization reads what the organization says of itself, all a check of its own content reads.
-- name: PublishedOrganization :one
SELECT slug, name FROM organizations WHERE id = @org_id;

-- PublishedRepository reads what the repository says of itself. It and the queries after it read the rows of a
-- repository's that a check reads beyond its history, what making the repository public publishes, each a page of
-- them at a time in a stable order, from after the last row of the page before.
-- name: PublishedRepository :one
SELECT slug, name, description FROM repositories WHERE id = @repo_id;

-- PublishedArchivedBranches lists a page of the repository's archived branches, by ID: no ref names them any more,
-- and a visitor reads their names as a live branch's.
-- name: PublishedArchivedBranches :many
SELECT id, name FROM branches WHERE repo_id = @repo_id AND archived_at IS NOT NULL AND id > @after_id ORDER BY id LIMIT @row_limit;

-- PublishedBranchDescriptions lists a page of the repository's branches, live and archived, that have a description,
-- by ID, each with its name and whether it is archived.
-- name: PublishedBranchDescriptions :many
SELECT id, name, (archived_at IS NOT NULL)::boolean AS archived, description FROM branches
WHERE repo_id = @repo_id AND description <> '' AND id > @after_id ORDER BY id LIMIT @row_limit;

-- PublishedAnnotations lists a page of the annotations on the repository's commits, by ID.
-- name: PublishedAnnotations :many
SELECT id, sha, name, summary, link FROM annotations WHERE repo_id = @repo_id AND id > @after_id ORDER BY id LIMIT @row_limit;

-- PublishedRuns lists a page of the repository's runs, by number, each with what triggered it, its job's definition
-- then, why it ended, and its steps, one line each: the step's name and, if the cluster said one, why it ended.
-- name: PublishedRuns :many
SELECT r.id, r.number, r.job_id, r.trigger, r.definition, r.reason,
    coalesce((SELECT string_agg(s.name || coalesce(': ' || nullif(s.reason, ''), ''), E'\n' ORDER BY s.position)
        FROM job_run_steps s WHERE s.run_id = r.id), '')::text AS steps
FROM job_runs r WHERE r.repo_id = @repo_id AND r.number > @after_number ORDER BY r.number LIMIT @row_limit;

-- PublishedRunJobs lists the repository's runs, each with its job.
-- name: PublishedRunJobs :many
SELECT id, number, job_id FROM job_runs WHERE repo_id = @repo_id;

-- PublishedIssues lists a page of the issues attached to the repository, by number, each with its activity, whose
-- events keep what its title was before.
-- name: PublishedIssues :many
SELECT i.id, i.number, i.title, i.description,
    coalesce((SELECT jsonb_agg(e.details ORDER BY e.seq) FROM events e WHERE e.subject_id = i.id AND e.kind LIKE 'issue.%'), '[]')::jsonb AS activity
FROM issues i WHERE i.repo_id = @repo_id AND i.number > @after_number ORDER BY i.number LIMIT @row_limit;

-- PublishedLabels lists the organization's labels that the issues attached to the repository bear.
-- name: PublishedLabels :many
SELECT l.id, l.name, l.description FROM labels l
WHERE l.id IN (SELECT il.label_id FROM issue_labels il JOIN issues i ON i.id = il.issue_id WHERE i.repo_id = @repo_id)
ORDER BY l.id;

-- PublishedIssueComments lists a page of the messages on the chats of the issues attached to the repository, by ID,
-- each with its issue's number; never deleted ones.
-- name: PublishedIssueComments :many
SELECT m.id, m.body, i.number AS issue_number
FROM chat_messages m JOIN chat_threads t ON t.id = m.thread_id JOIN issues i ON i.id = t.issue_id
WHERE i.repo_id = @repo_id AND m.id > @after_id AND m.deleted_at IS NULL
ORDER BY m.id LIMIT @row_limit;

-- PublishedBranchComments lists a page of the messages on the chats of the repository's branches, its reviews' threads
-- among them, by ID, each with its branch's name and the commit its thread points at; never deleted ones. A person's
-- private conversation about the repository isn't a branch's.
-- name: PublishedBranchComments :many
SELECT m.id, m.body, t.sha, b.name AS branch_name
FROM chat_messages m JOIN chat_threads t ON t.id = m.thread_id JOIN branches b ON b.id = t.branch_id
WHERE t.repo_id = @repo_id AND m.id > @after_id AND m.deleted_at IS NULL
ORDER BY m.id LIMIT @row_limit;

-- PublishedReviews lists a page of the repository's reviews, by ID.
-- name: PublishedReviews :many
SELECT id, sha, body FROM reviews WHERE repo_id = @repo_id AND id > @after_id ORDER BY id LIMIT @row_limit;

-- PublishedDeliveries lists a page of the repository's deliveries, by number.
-- name: PublishedDeliveries :many
SELECT id, number, trigger, reason FROM deliveries WHERE repo_id = @repo_id AND number > @after_number ORDER BY number LIMIT @row_limit;

-- PublishedEnvironments lists a page of the repository's environments, by ID, but those deleted, which nobody reads,
-- each with its objects, one line each: the object's kind, namespace and name, and what the cluster says of it.
-- name: PublishedEnvironments :many
SELECT e.id, e.branch, e.namespace, coalesce(e.revision, '')::text AS revision,
    coalesce((SELECT string_agg(concat_ws(' ', o.kind, concat_ws('/', nullif(o.namespace, ''), o.name), nullif(o.message, '')), E'\n' ORDER BY o.position)
        FROM environment_objects o WHERE o.environment_id = e.id), '')::text AS objects
FROM environments e WHERE e.repo_id = @repo_id AND e.deleted_at IS NULL AND e.id > @after_id ORDER BY e.id LIMIT @row_limit;

-- PublishedArtifacts lists a page of the artifacts that turning the repository public publishes, by ID: those of the
-- repository that its owners marked public, and those open on its issues.
-- name: PublishedArtifacts :many
SELECT a.id, a.title, a.summary FROM artifacts a
WHERE ((a.repo_id = @repo_id AND a.public_access = 'view')
    OR a.id IN (SELECT ia.artifact_id FROM issue_artifacts ia JOIN issues i ON i.id = ia.issue_id WHERE i.repo_id = @repo_id AND ia.open_to_readers))
  AND a.id > @after_id ORDER BY a.id LIMIT @row_limit;

-- PublishedArtifactVersions lists a page of the versions of those artifacts, every one of which a visitor reads, by
-- their IDs.
-- name: PublishedArtifactVersions :many
SELECT v.id, v.artifact_id, v.number, v.body, v.object_key, v.size, v.note FROM artifact_versions v JOIN artifacts a ON a.id = v.artifact_id
WHERE ((a.repo_id = @repo_id AND a.public_access = 'view')
    OR a.id IN (SELECT ia.artifact_id FROM issue_artifacts ia JOIN issues i ON i.id = ia.issue_id WHERE i.repo_id = @repo_id AND ia.open_to_readers))
  AND v.id > @after_id ORDER BY v.id LIMIT @row_limit;
