-- Reviews by the agents that organizations and repositories name, with no built-in reviewer
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "The built-in reviewer
-- goes"). Each organization's former reviewer stays an ordinary agent of its own, keeping its name, model, grants and
-- history, and reviews only where a reviewer names it; no reviewer is defined here, so no agent reviews by itself until
-- an organization or a repository defines one, while people review as before. agents.purpose, merge_requirements.requires_ai_review and review_settings
-- stay while the release before this one reads them, and go with a later release.
-- +goose Up

UPDATE agents SET built_in = false, purpose = NULL,
    description = CASE WHEN description = 'Reviews every push of a branch, as main''s /cobranch-review.yaml says, once it has a model.' THEN ''
        ELSE description END
WHERE purpose = 'review';

UPDATE roles SET description = 'Reads, annotates, reviews and posts in every repository.'
WHERE id = '00000000-0000-7000-8000-000000000204';

-- No requirement names the built-in reviewer any more: main's file names the agents whose approval a merge needs.
UPDATE merge_requirements SET requires_ai_review = false WHERE requires_ai_review;

-- The agents, by name as main's /cobranch.yaml writes them, whose own approval of the incoming head a merge into the
-- branch needs.
ALTER TABLE merge_requirements ADD COLUMN reviewers text[] NOT NULL DEFAULT '{}' CHECK (cardinality(reviewers) <= 20);

-- The paths the branch's change against main touches at its head, from their merge base, which the reviewers that
-- take the head read by: NULL while unknown, for more than 1,000 paths, or without a main to diff against.
ALTER TABLE branches ADD COLUMN changed_paths text[];

-- Stored statuses lose the checks Cobranch no longer works out: the built-in reviewer's approval (ai), and any change
-- request (changes_requested), which blocks now only as a required reviewer's check. An approvals check keeps the
-- state of the open review task it waited for, under its new key, and each status changed is worked out again from the
-- checks left, as code.Evaluate does, rather than wait for the branch's next push.
WITH kept AS (
    SELECT b.id, COALESCE((
        SELECT jsonb_agg(CASE WHEN c->>'kind' = 'approvals' AND c->>'ai' IN ('waiting', 'queued', 'running')
            THEN (c - 'ai') || jsonb_build_object('reviewer', c->>'ai') ELSE c - 'ai' END ORDER BY i)
        FROM jsonb_array_elements(b.checks) WITH ORDINALITY AS e (c, i)
        WHERE c->>'kind' NOT IN ('ai', 'changes_requested')), '[]') AS checks
    FROM branches b
    WHERE jsonb_typeof(b.checks) = 'array'
      AND jsonb_path_exists(b.checks, '$[*] ? (@.kind == "ai" || @.kind == "changes_requested" || exists (@.ai))')
)
UPDATE branches b SET checks = k.checks, status = CASE
    WHEN b.status NOT IN ('processing', 'blocked', 'ready') OR b.pending_push_id IS NOT NULL THEN b.status
    WHEN jsonb_path_exists(k.checks, '$[*] ? ((@.kind == "annotation" && (@.status == "pending" || @.status == "in_progress"))
        || (@.kind == "approvals" && (@.reviewer == "waiting" || @.reviewer == "queued" || @.reviewer == "running")))') THEN 'processing'
    WHEN COALESCE(b.ahead, 0) > 0 AND jsonb_path_exists(k.checks, '$[*] ? (@.met == false)') THEN 'blocked'
    WHEN COALESCE(b.ahead, 0) = 0 THEN 'empty'
    ELSE 'ready' END
FROM kept k
WHERE b.id = k.id;

-- An organization that made a reviewer required before this release has branches whose stored status leaves it out:
-- the reviewer's agent's approval, which merges into the branches it takes now need. Which branches it takes, its
-- patterns say, and SQL can't match them, so each Ready branch of such an organization is Processing instead, which no
-- merge goes through, until its next push, a review of its head, or a change to the organization's reviewers or agents
-- works its status out again.
UPDATE branches b SET status = 'processing'
WHERE b.status = 'ready' AND b.archived_at IS NULL
  AND EXISTS (SELECT 1 FROM org_reviewers r WHERE r.org_id = b.org_id AND r.required);

-- +goose Down

-- The former reviewers stay ordinary agents: which they were is no longer known. The statuses stay as worked out here,
-- until each branch's next push.

ALTER TABLE branches DROP COLUMN changed_paths;
ALTER TABLE merge_requirements DROP COLUMN reviewers;
UPDATE roles SET description = 'Reads, annotates, reviews and posts in every repository, as the AI reviewer does.'
WHERE id = '00000000-0000-7000-8000-000000000204';
