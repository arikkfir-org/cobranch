-- The branch that brought each commit: the one the push that first brought it brought it to, live or archived, which a
-- commit's page, a file's blame and a line's history link, so a line of code leads to the conversation and the reviews
-- behind it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Finding
-- archived work"). The Git server writes it with the commit from now on; commits pushed before take it from their
-- pushes here. A commit only a tag brought has none, and so does one whose branch is deleted for good.

-- +goose Up

ALTER TABLE commits ADD COLUMN first_branch_id uuid REFERENCES branches (id) ON DELETE SET NULL;
CREATE INDEX commits_first_branch ON commits (first_branch_id);

-- Each push that moved a branch to a commit brought it the commits it recorded that the move reaches, walking parents
-- among them, as the Git server works it out. A commit a push brought to several branches came with the default
-- branch, if it was one of them, and otherwise with the first of them the push moved. The branch is the one live when
-- the push was recorded: of the branches of its name, the first created among those not archived by then. A push that
-- recreates a name follows the push that archived it, which committed before the client read the refs it pushes
-- against.
WITH RECURSIVE moves AS (
    SELECT p.id AS push_id, p.repo_id, u.u ->> 'new' AS head, b.id AS branch_id,
        CASE WHEN u.u ->> 'name' = 'refs/heads/main' THEN 0 ELSE u.n END AS rank
    FROM pushes p
    CROSS JOIN LATERAL jsonb_array_elements(p.ref_updates) WITH ORDINALITY AS u (u, n)
    JOIN LATERAL (
        SELECT b.id FROM branches b
        WHERE b.repo_id = p.repo_id AND b.name = substr(u.u ->> 'name', length('refs/heads/') + 1)
            AND (b.archived_at IS NULL OR b.archived_at > p.committed_at)
        ORDER BY b.created_at, b.id
        LIMIT 1
    ) b ON true
    WHERE starts_with(u.u ->> 'name', 'refs/heads/') AND u.u ->> 'new' <> '0000000000000000000000000000000000000000'
),
brought (push_id, repo_id, sha, parents, branch_id, rank) AS (
    SELECT m.push_id, m.repo_id, c.sha, c.parents, m.branch_id, m.rank
    FROM moves m JOIN commits c ON c.repo_id = m.repo_id AND c.sha = m.head AND c.first_push_id = m.push_id
    UNION
    SELECT b.push_id, b.repo_id, c.sha, c.parents, b.branch_id, b.rank
    FROM brought b JOIN commits c ON c.repo_id = b.repo_id AND c.sha = ANY (b.parents) AND c.first_push_id = b.push_id
)
UPDATE commits c SET first_branch_id = f.branch_id
FROM (SELECT DISTINCT ON (repo_id, sha) repo_id, sha, branch_id FROM brought ORDER BY repo_id, sha, rank) f
WHERE c.repo_id = f.repo_id AND c.sha = f.sha;

-- +goose Down
-- Rolling back forgets which branch brought each commit; the push that first brought it stays.
DROP INDEX commits_first_branch;
ALTER TABLE commits DROP COLUMN first_branch_id;
