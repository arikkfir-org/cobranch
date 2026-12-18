-- IconsDue lists at most row_limit repositories whose main moved past the commit their icon was last worked out at,
-- or whose icon never was, each with its organization and main's head. It reads across organizations, for the Git
-- servers.
-- name: IconsDue :many
SELECT r.id AS repo_id, r.org_id, m.sha AS head
FROM repositories r
JOIN refs m ON m.repo_id = r.id AND m.name = 'refs/heads/main'
LEFT JOIN repository_icons i ON i.repo_id = r.id
WHERE i.sha IS DISTINCT FROM m.sha
ORDER BY r.id
LIMIT @row_limit;

-- SetRepositoryIcon records the icon found at sha, main's head, of the organization's repository: its path,
-- or '' for none.
-- name: SetRepositoryIcon :exec
INSERT INTO repository_icons (repo_id, org_id, sha, path) VALUES (@repo_id, @org_id, @sha, @path)
ON CONFLICT (repo_id) DO UPDATE SET sha = EXCLUDED.sha, path = EXCLUDED.path;
