-- Branches drive the status: each branch linked to an issue has a stage, and the issue is as far as its least advanced
-- branch (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Branches
-- drive the status"). A branch keeps the facts its stage follows from: when its first review since its last merge came,
-- and when every environment that follows main held its last merge. It also keeps the stage its issues last saw, so
-- Cobranch can tell when the stage changes. An issue keeps who set its status last: a person, or its branches.
--
-- No issue moves here. Each moves when one of its branches next changes stage, or one of its links changes.
-- +goose Up

ALTER TABLE branches
    ADD COLUMN reviewed_at timestamptz,
    ADD COLUMN delivered_at timestamptz,
    ADD COLUMN stage text NOT NULL DEFAULT 'active' CHECK (stage IN ('active', 'reviewed', 'merged', 'delivered', 'abandoned'));

-- Until now nothing recorded who set a status. Every issue counts as set by a person. Only Canceled behaves
-- differently by who set it, and until now only a person canceled an issue.
ALTER TABLE issues ADD COLUMN status_origin text NOT NULL DEFAULT 'hand' CHECK (status_origin IN ('hand', 'branches'));

-- The merges that wait for their delivery, which every delivery of main and the hourly maintenance run look for.
CREATE INDEX branches_undelivered ON branches (repo_id) WHERE merged_head IS NOT NULL AND delivered_at IS NULL;

-- A branch was reviewed at the first review that counts since its last merge, as MarkReviewed records one: a review of
-- the commit that was the branch's head at the time, and isn't the head it merged. Main and a merge queue's candidates
-- are never reviewed. The branch's head at a time is where the last push before then moved it: a push moves its
-- branches in the transaction that records it, whose start is the push's committed_at. A review counts only while the
-- branch lived: a branch of the same name before or after it is another branch. A job's review doesn't count, and
-- neither does one by the commit's author or by the pusher who first brought it.
WITH heads AS (
    SELECT p.repo_id, substr(u ->> 'name', 12) AS name, u ->> 'new' AS sha, p.committed_at AS since,
        lead(p.committed_at) OVER (PARTITION BY p.repo_id, u ->> 'name' ORDER BY p.committed_at) AS until
    FROM pushes p, jsonb_array_elements(p.ref_updates) u
    WHERE starts_with(u ->> 'name', 'refs/heads/')
), first_reviews AS (
    SELECT b.id, min(rv.submitted_at) AS first_at
    FROM heads h
    JOIN branches b ON b.repo_id = h.repo_id AND b.name = h.name
    JOIN reviews rv ON rv.repo_id = h.repo_id AND rv.sha = h.sha AND rv.submitted_at >= h.since AND (h.until IS NULL OR rv.submitted_at < h.until)
    JOIN commits c ON c.repo_id = rv.repo_id AND c.sha = rv.sha
    JOIN principals p ON p.id = rv.reviewer_id
    LEFT JOIN pushes pu ON pu.id = c.first_push_id
    WHERE b.name <> 'main' AND NOT starts_with(b.name, 'cobranch/') AND b.head IS DISTINCT FROM b.merged_head
      AND rv.submitted_at >= b.created_at AND (b.archived_at IS NULL OR rv.submitted_at < b.archived_at)
      AND (b.merged_at IS NULL OR rv.submitted_at > b.merged_at) AND rv.sha IS DISTINCT FROM b.merged_head
      AND p.kind <> 'job' AND rv.reviewer_id IS DISTINCT FROM c.author_id AND rv.reviewer_id IS DISTINCT FROM pu.pusher_id
    GROUP BY b.id
)
UPDATE branches b SET reviewed_at = first_reviews.first_at FROM first_reviews WHERE b.id = first_reviews.id;

-- A merge was delivered when every live environment that follows main, and doesn't run dry, holds it, as
-- DeliverMerges works it out: the environment is Healthy, and the commit of its last delivery that succeeded is the
-- head merged, or has it as a later parent of a merge, or descends from one that does along main's first parents. An
-- environment that isn't Healthy holds none. A repository with no such environment delivered it at the merge. The time
-- it was delivered isn't recorded, so the time of the merge stands for it.
WITH RECURSIVE environments_of_main AS (
    SELECT e.id, e.repo_id, e.revision, e.health FROM environments e
    WHERE e.deleted_at IS NULL AND e.branch = 'main' AND NOT e.dry_run
), chain (environment_id, repo_id, sha, parents) AS (
    SELECT e.id, e.repo_id, c.sha, c.parents FROM environments_of_main e JOIN commits c ON c.repo_id = e.repo_id AND c.sha = e.revision
    WHERE e.health = 'healthy'
    UNION
    SELECT chain.environment_id, chain.repo_id, c.sha, c.parents FROM chain JOIN commits c ON c.repo_id = chain.repo_id AND c.sha = chain.parents[1]
)
UPDATE branches b SET delivered_at = b.merged_at
WHERE b.merged_head IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM environments_of_main e WHERE e.repo_id = b.repo_id
      AND NOT EXISTS (SELECT 1 FROM chain WHERE chain.environment_id = e.id AND (chain.sha = b.merged_head OR b.merged_head = ANY (chain.parents[2:]))));

-- Each branch's stage, from those facts, as issues.StageOf works it out.
WITH staged AS (
    SELECT b.id, CASE
        WHEN b.merged_head IS NOT NULL AND (b.archived_at IS NOT NULL OR b.head = b.merged_head) THEN
            CASE WHEN b.delivered_at IS NOT NULL THEN 'delivered' ELSE 'merged' END
        WHEN b.archived_at IS NOT NULL THEN 'abandoned'
        WHEN b.reviewed_at IS NOT NULL THEN 'reviewed'
        ELSE 'active'
    END AS stage
    FROM branches b
)
UPDATE branches b SET stage = staged.stage FROM staged WHERE b.id = staged.id AND staged.stage <> 'active';

-- +goose StatementBegin
-- webhook_issue is an issue as a webhook's event shows it: with its status, and who set it.
CREATE OR REPLACE FUNCTION webhook_issue(id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
SELECT jsonb_build_object('id', i.id, 'number', i.number, 'identifier', o.issue_key || '-' || i.number, 'title', i.title, 'status', i.status,
    'statusOrigin', i.status_origin)
FROM issues i JOIN organizations o ON o.id = i.org_id WHERE i.id = webhook_issue.id
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION webhook_issue(id uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
SELECT jsonb_build_object('id', i.id, 'number', i.number, 'identifier', o.issue_key || '-' || i.number, 'title', i.title)
FROM issues i JOIN organizations o ON o.id = i.org_id WHERE i.id = webhook_issue.id
$$;
-- +goose StatementEnd

DROP INDEX branches_undelivered;
ALTER TABLE issues DROP COLUMN status_origin;
ALTER TABLE branches DROP COLUMN stage, DROP COLUMN delivered_at, DROP COLUMN reviewed_at;
