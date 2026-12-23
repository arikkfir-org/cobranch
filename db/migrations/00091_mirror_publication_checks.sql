-- A mirror on a public remote publishes its repository, so it waits for a clean publication check of it
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx, "Who asks for one"):
-- the mirror worker claims a public mirror only while its repository's newest check is clean. It follows the newest,
-- so a check that failed, or found more than it records, gives way to the next one someone starts.
-- +goose Up

-- publication_check_clean says whether the repository's newest publication check is clean: done, complete, and with
-- every finding decided, as publication.Check.Clean has it. A repository never checked is not.
CREATE FUNCTION publication_check_clean(repo uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT coalesce((
        SELECT c.state = 'done' AND NOT c.truncated
            AND NOT EXISTS (SELECT 1 FROM publication_findings f WHERE f.check_id = c.id AND f.decision IS NULL)
        FROM publication_checks c WHERE c.repo_id = repo ORDER BY c.created_at DESC, c.id DESC LIMIT 1
    ), false)
$$;

-- The public mirrors added before there were checks wait for one: their repository's unfinished check, or a new one,
-- which the mirror worker scans as any other. It locks each repository first, as a check's start does, and skips one
-- whose check a server started while it waited.
WITH waiting AS (
    SELECT r.id, r.org_id FROM repositories r
    WHERE r.id IN (SELECT repo_id FROM mirrors WHERE visibility = 'public')
    ORDER BY r.id FOR NO KEY UPDATE
)
INSERT INTO publication_checks (id, org_id, repo_id)
SELECT uuidv7(), waiting.org_id, waiting.id FROM waiting
WHERE NOT EXISTS (SELECT 1 FROM publication_checks c WHERE c.repo_id = waiting.id AND c.state IN ('pending', 'scanning'))
ON CONFLICT DO NOTHING;

-- +goose Down
DROP FUNCTION publication_check_clean(uuid);
