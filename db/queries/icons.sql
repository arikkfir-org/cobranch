-- IconsDue lists at most row_limit repositories whose icon is due to be picked again, each with its organization,
-- main's head, what was last found for it and its organization's default model now, as provider/model, '' for none. A
-- default model counts only while the organization has its provider and the catalog lists it, as for new agents. An
-- icon is due when main moved past the commit it was last picked at, or never was, and when its README was read but the
-- model that picked its icon, or the lack of one, is no longer the organization's default. A repository whose last pick
-- failed waits an hour. It reads across organizations, for the Git servers.
-- name: IconsDue :many
WITH defaults AS (
    SELECT o.id AS org_id, o.default_provider || '/' || o.default_model AS model
    FROM organizations o
    JOIN model_providers p ON p.org_id = o.id AND p.provider = o.default_provider
    JOIN model_catalog c ON c.provider = o.default_provider AND c.model = o.default_model AND c.listed
)
SELECT r.id AS repo_id, r.org_id, m.sha AS head, coalesce(i.readme, '')::text AS readme, coalesce(i.icon, '')::text AS icon,
    coalesce(i.picked_by, '')::text AS picked_by, coalesce(d.model, '')::text AS default_model
FROM repositories r
JOIN refs m ON m.repo_id = r.id AND m.name = 'refs/heads/main'
LEFT JOIN defaults d ON d.org_id = r.org_id
LEFT JOIN repository_icons i ON i.repo_id = r.id
WHERE (i.sha IS DISTINCT FROM m.sha OR (i.readme <> '' AND i.picked_by <> coalesce(d.model, '')))
    AND (i.failed_at IS NULL OR i.failed_at < now() - interval '1 hour')
ORDER BY r.id
LIMIT @row_limit;

-- SetRepositoryIcon records what was found at sha, main's head, of the organization's repository: its README's blob,
-- '' for none, the icon picked, '' for the folder, and the model that picked it, '' for none.
-- name: SetRepositoryIcon :exec
INSERT INTO repository_icons (repo_id, org_id, sha, readme, icon, picked_by)
VALUES (@repo_id, @org_id, @sha, @readme, @icon, @picked_by)
ON CONFLICT (repo_id) DO UPDATE SET sha = EXCLUDED.sha, readme = EXCLUDED.readme, icon = EXCLUDED.icon,
    picked_by = EXCLUDED.picked_by, failed_at = NULL;

-- MarkIconFailed records that asking the model for the organization's repository's icon failed now, so it waits an
-- hour; a repository without a row gets one that is due again then.
-- name: MarkIconFailed :exec
INSERT INTO repository_icons (repo_id, org_id, sha, readme, icon, picked_by, failed_at)
VALUES (@repo_id, @org_id, '', '', '', '', now())
ON CONFLICT (repo_id) DO UPDATE SET failed_at = now();

-- IconModel answers the organization's default model, by provider and name, the secret that holds its provider's
-- API key, null once that secret is deleted, and the model's prices in the catalog. No row when the organization has no
-- default model that counts: none, or one of a provider it doesn't have or that the catalog doesn't list.
-- name: IconModel :one
SELECT o.default_provider::text AS provider, o.default_model::text AS model, p.secret_id, c.prices
FROM organizations o
JOIN model_providers p ON p.org_id = o.id AND p.provider = o.default_provider
JOIN model_catalog c ON c.provider = o.default_provider AND c.model = o.default_model AND c.listed
WHERE o.id = @org_id;

-- InsertIconSpend records a call of the organization's default model that picked the icon of one of its repositories.
-- name: InsertIconSpend :exec
INSERT INTO icon_spend (id, org_id, repo_id, provider, model, input_tokens, output_tokens, cache_read_tokens,
    cache_write_tokens, cost)
VALUES (@id, @org_id, @repo_id, @provider, @model, @input_tokens, @output_tokens, @cache_read_tokens,
    @cache_write_tokens, @cost);
