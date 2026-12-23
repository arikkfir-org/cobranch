-- The ServiceAccount each environment delivers as in the installation's own cluster, which Cobranch makes in the
-- environment's namespace there (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx,
-- "This installation's cluster"): its target's serviceAccount, or its repository's slug as ${branch.slug} makes a
-- branch's, kept as the default branch's file names it. An environment that exists takes its repository's slug, until
-- the file says otherwise.
-- +goose Up
ALTER TABLE environments ADD COLUMN service_account text NOT NULL DEFAULT '';

WITH slugs AS (
    SELECT id, slug, trim(BOTH '-' FROM regexp_replace(lower(slug), '[^a-z0-9]+', '-', 'g')) AS cleaned FROM repositories
)
UPDATE environments e SET service_account = CASE
        WHEN slugs.cleaned = '' THEN 'branch'
        WHEN length(slugs.cleaned) > 40
            THEN rtrim(left(slugs.cleaned, 33), '-') || '-' || left(encode(sha256(convert_to(slugs.slug, 'UTF8')), 'hex'), 6)
        ELSE slugs.cleaned
    END
FROM slugs WHERE slugs.id = e.repo_id;

-- The update leaves publication_changed's deferred events pending, and a table with pending events can't be altered.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE environments ALTER COLUMN service_account DROP DEFAULT;

-- +goose Down
ALTER TABLE environments DROP COLUMN service_account;
