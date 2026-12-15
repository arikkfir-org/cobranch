-- LockModelCatalog holds the transaction's turn at replacing the installation's model catalog, so that maintenance's
-- sync and the Back-office's, at once, replace it one after the other.
-- name: LockModelCatalog :exec
SELECT pg_advisory_xact_lock(hashtextextended('cobranch.model_catalog', 0));

-- ModelCatalogSync reads where the catalog came from and its last failure.
-- name: ModelCatalogSync :one
SELECT source, litellm_commit, etag, synced_at, failed_at, failure FROM model_catalog_sync;

-- ModelCatalogCounts counts the catalog's models by provider: those LiteLLM lists and those it dropped.
-- name: ModelCatalogCounts :many
SELECT provider, count(*) FILTER (WHERE listed)::int AS listed_count, count(*) FILTER (WHERE NOT listed)::int AS unlisted_count
FROM model_catalog GROUP BY provider ORDER BY provider;

-- UpsertModelCatalog writes the models, a JSON array of rows, listed: a row whose fields change is marked updated.
-- name: UpsertModelCatalog :exec
INSERT INTO model_catalog (provider, model, input_price, output_price, prices, max_input_tokens, max_output_tokens, deprecation_date)
SELECT m->>'provider', m->>'model', (m->>'input_price')::bigint, (m->>'output_price')::bigint, m->'prices',
    (m->>'max_input_tokens')::bigint, (m->>'max_output_tokens')::bigint, (m->>'deprecation_date')::date
FROM jsonb_array_elements(@models::jsonb) AS m
ON CONFLICT (provider, model) DO UPDATE SET input_price = excluded.input_price, output_price = excluded.output_price,
    prices = excluded.prices, max_input_tokens = excluded.max_input_tokens, max_output_tokens = excluded.max_output_tokens,
    deprecation_date = excluded.deprecation_date, listed = true, updated_at = now()
WHERE (model_catalog.input_price, model_catalog.output_price, model_catalog.prices, model_catalog.max_input_tokens,
    model_catalog.max_output_tokens, model_catalog.deprecation_date, model_catalog.listed)
    IS DISTINCT FROM (excluded.input_price, excluded.output_price, excluded.prices, excluded.max_input_tokens,
    excluded.max_output_tokens, excluded.deprecation_date, true);

-- ClearDefaultsOffCatalog leaves every organization whose default model the JSON array of rows lacks, or the catalog
-- holds but doesn't list, with no default, so that the catalog listing it again doesn't make it the default with no
-- administrator picking it. An empty catalog, not seeded yet, clears only what the array lacks: migration 00122 copied
-- every default into it. It locks those organizations in order before a replace of the catalog takes the catalog, as
-- every change of a default takes the organization first.
-- name: ClearDefaultsOffCatalog :exec
UPDATE organizations SET default_provider = NULL, default_model = NULL
WHERE id IN (
    SELECT o.id FROM organizations o
    WHERE o.default_provider IS NOT NULL AND (
        NOT EXISTS (SELECT FROM jsonb_array_elements(@models::jsonb) AS m
            WHERE m->>'provider' = o.default_provider AND m->>'model' = o.default_model)
        OR (EXISTS (SELECT FROM model_catalog)
            AND NOT EXISTS (SELECT FROM model_catalog c WHERE c.provider = o.default_provider AND c.model = o.default_model AND c.listed)))
    ORDER BY o.id FOR NO KEY UPDATE);

-- DropUnlistedModels deletes the catalog's models the JSON array of rows lacks, unless an agent of any organization
-- runs on one, and marks those unlisted instead.
-- name: DropUnlistedModels :exec
WITH listed AS (
    SELECT m->>'provider' AS provider, m->>'model' AS model FROM jsonb_array_elements(@models::jsonb) AS m
), dropped AS (
    SELECT c.provider, c.model FROM model_catalog c
    WHERE NOT EXISTS (SELECT FROM listed l WHERE l.provider = c.provider AND l.model = c.model)
), deleted AS (
    DELETE FROM model_catalog c USING dropped d
    WHERE c.provider = d.provider AND c.model = d.model
      AND NOT EXISTS (SELECT FROM agents a WHERE a.provider = c.provider AND a.model = c.model)
)
UPDATE model_catalog c SET listed = false, updated_at = now() FROM dropped d
WHERE c.provider = d.provider AND c.model = d.model AND c.listed
  AND EXISTS (SELECT FROM agents a WHERE a.provider = c.provider AND a.model = c.model);

-- SetModelCatalogOrigin records where the catalog's content came from and when, and clears its failure.
-- name: SetModelCatalogOrigin :exec
UPDATE model_catalog_sync SET source = @source, litellm_commit = sqlc.narg(litellm_commit), etag = sqlc.narg(etag),
    synced_at = @synced_at, failed_at = NULL, failure = NULL;

-- ConfirmModelCatalog records that the source still serves what the catalog holds, and clears its failure.
-- name: ConfirmModelCatalog :exec
UPDATE model_catalog_sync SET synced_at = @synced_at, failed_at = NULL, failure = NULL;

-- FailModelCatalog records why a sync failed, leaving the catalog as it was.
-- name: FailModelCatalog :exec
UPDATE model_catalog_sync SET failed_at = @failed_at, failure = @failure;
