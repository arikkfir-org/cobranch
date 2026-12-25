-- Links with verbs: a branch links to any number of issues, one row for each, and each link says whether the branch
-- fixes the issue or is part of it. A link records what made it: the branch's name, its description or a person. It
-- also records who set its verb: the text or a person. It keeps the issue key that the text was last read with: a
-- link that the text made under an older key stays as it is, until the text names the issue under the current key. A
-- row a person unlinked stays, so the text never links it again
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Branches link to
-- issues").
--
-- The table's key changes in place, from the branch alone to the branch and the issue. A server of the release before
-- this one names the old column, so its link queries fail from this migration until that server is replaced, as with
-- 00160's rename. Rolling this release back needs this migration's Down first
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/architecture.mdx).
-- +goose Up

ALTER TABLE branch_issues
    DROP CONSTRAINT branch_issues_pkey,
    DROP CONSTRAINT branch_issues_check,
    ADD COLUMN verb text NOT NULL DEFAULT 'fixes' CHECK (verb IN ('fixes', 'part-of')),
    ADD COLUMN link_origin text,
    ADD COLUMN verb_origin text NOT NULL DEFAULT 'text' CHECK (verb_origin IN ('text', 'hand')),
    ADD COLUMN unlinked boolean NOT NULL DEFAULT false,
    ADD COLUMN issue_key text;
UPDATE branch_issues l SET link_origin = l.link_method, issue_key = o.issue_key FROM organizations o WHERE o.id = l.org_id;

-- Until now a row without an issue was a branch a person unlinked. The row doesn't say from which issue. It becomes
-- one unlinked row for each issue that the branch's name or description holds, so neither links it again. The name
-- holds its first key. The description holds every key, which this reads as plain text: a key in code counts too, and
-- leaves one more issue unlinked.
INSERT INTO branch_issues (branch_id, org_id, issue_id, link_method, link_origin, unlinked, issue_key, linked_at)
SELECT DISTINCT l.branch_id, l.org_id, i.id, 'hand', 'hand', true, o.issue_key, l.linked_at
FROM branch_issues l
    JOIN branches b ON b.id = l.branch_id
    JOIN organizations o ON o.id = l.org_id
    CROSS JOIN LATERAL (
        SELECT substring(b.name FROM '(?i)(?:^|[^[:alnum:]])' || o.issue_key || '-([0-9]+)(?:$|[^[:alnum:]])') AS number
        UNION
        SELECT m[1] FROM regexp_matches(b.description, '(?:^|[^[:alnum:]])' || o.issue_key || '-([0-9]+)(?![[:alnum:]])', 'gi') AS m
    ) k
    JOIN issues i ON i.org_id = l.org_id AND i.number = CASE WHEN length(k.number) <= 10 THEN k.number::bigint END
WHERE l.issue_id IS NULL;
DELETE FROM branch_issues WHERE issue_id IS NULL;

ALTER TABLE branch_issues
    DROP COLUMN link_method,
    ALTER COLUMN issue_id SET NOT NULL,
    ALTER COLUMN link_origin SET NOT NULL,
    ALTER COLUMN issue_key SET NOT NULL,
    ADD CONSTRAINT branch_issues_link_origin_check CHECK (link_origin IN ('name', 'description', 'hand')),
    ADD PRIMARY KEY (branch_id, issue_id);

-- +goose Down
-- Rolling back keeps one row for each branch: its newest link, or an unlink by hand when it has no link left. The
-- other links and every verb are lost. A link that the name made stays one by the name. Any other link becomes one by
-- hand, which the release before this one never undoes.
ALTER TABLE branch_issues
    DROP CONSTRAINT branch_issues_pkey,
    ADD COLUMN link_method text,
    ALTER COLUMN issue_id DROP NOT NULL;
DELETE FROM branch_issues l
USING (SELECT branch_id, issue_id, row_number() OVER (PARTITION BY branch_id ORDER BY unlinked, linked_at DESC, issue_id) AS n
       FROM branch_issues) k
WHERE l.branch_id = k.branch_id AND l.issue_id = k.issue_id AND k.n > 1;
UPDATE branch_issues SET
    issue_id = CASE WHEN unlinked THEN NULL ELSE issue_id END,
    link_method = CASE WHEN NOT unlinked AND link_origin = 'name' THEN 'name' ELSE 'hand' END;
ALTER TABLE branch_issues
    DROP COLUMN verb,
    DROP COLUMN link_origin,
    DROP COLUMN verb_origin,
    DROP COLUMN unlinked,
    DROP COLUMN issue_key,
    ALTER COLUMN link_method SET NOT NULL,
    ADD CONSTRAINT branch_issues_linked_by_check CHECK (link_method IN ('name', 'hand')),
    ADD CONSTRAINT branch_issues_check CHECK (issue_id IS NOT NULL OR link_method = 'hand'),
    ADD PRIMARY KEY (branch_id);
