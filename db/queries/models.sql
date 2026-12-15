-- ModelProviders lists the providers an organization added, by name, with the names of their secrets.
-- name: ModelProviders :many
SELECT sqlc.embed(p), s.name AS secret_name, c.display_name AS creator_name, c.username AS creator_username
FROM model_providers p LEFT JOIN secrets s ON s.id = p.secret_id LEFT JOIN principals c ON c.id = p.created_by
WHERE p.org_id = @org_id ORDER BY p.provider;

-- ModelProvider finds a provider an organization added, with the name of its secret.
-- name: ModelProvider :one
SELECT sqlc.embed(p), s.name AS secret_name, c.display_name AS creator_name, c.username AS creator_username
FROM model_providers p LEFT JOIN secrets s ON s.id = p.secret_id LEFT JOIN principals c ON c.id = p.created_by
WHERE p.org_id = @org_id AND p.provider = @provider;

-- LockModelProvider holds a provider an organization added until the transaction ends, and answers its version.
-- name: LockModelProvider :one
SELECT version FROM model_providers WHERE org_id = @org_id AND provider = @provider FOR UPDATE;

-- ShareModelProvider holds a provider an organization added against removal until the transaction ends.
-- name: ShareModelProvider :one
SELECT version FROM model_providers WHERE org_id = @org_id AND provider = @provider FOR SHARE;

-- ShareDefaultModelProvider holds the provider of an organization's default model against removal until the
-- transaction ends, when it has one.
-- name: ShareDefaultModelProvider :exec
SELECT p.version FROM model_providers p JOIN organizations o ON o.id = p.org_id AND p.provider = o.default_provider
WHERE o.id = @org_id FOR SHARE OF p;

-- InsertModelProvider adds a provider to an organization, unless it has it.
-- name: InsertModelProvider :execrows
INSERT INTO model_providers (org_id, provider, secret_id, created_by) VALUES (@org_id, @provider, @secret_id, sqlc.narg(created_by))
ON CONFLICT (org_id, provider) DO NOTHING;

-- UpdateModelProvider names another secret for a provider an organization added.
-- name: UpdateModelProvider :exec
UPDATE model_providers SET secret_id = @secret_id, updated_at = now() WHERE org_id = @org_id AND provider = @provider;

-- DeleteModelProvider removes a provider from an organization.
-- name: DeleteModelProvider :exec
DELETE FROM model_providers WHERE org_id = @org_id AND provider = @provider;

-- CountProviderAgents counts an organization's agents that run on a provider.
-- name: CountProviderAgents :one
SELECT count(*) FROM agents WHERE org_id = @org_id AND provider = @provider;

-- SecretRepository finds one of an organization's secrets and answers the repository whose settings hold it: null for
-- the organization's own.
-- name: SecretRepository :one
SELECT repo_id FROM secrets WHERE id = @id AND org_id = @org_id;

-- SetAgentModel puts an agent on a model of a provider, or on none with nulls, when it is at version, or at any
-- version when version is negative, and answers its version: none otherwise.
-- name: SetAgentModel :one
UPDATE agents SET provider = sqlc.narg(provider), model = sqlc.narg(model), updated_at = now()
WHERE principal_id = @id AND org_id = @org_id AND (@version::bigint < 0 OR version = @version::bigint)
RETURNING version;

-- SetAgentImage names the image an agent's tasks run in, or the installation's with an empty one, when it is at
-- version, or at any version when version is negative: none otherwise.
-- name: SetAgentImage :one
UPDATE agents SET image = @image, updated_at = now()
WHERE principal_id = @id AND org_id = @org_id AND (@version::bigint < 0 OR version = @version::bigint)
RETURNING version;

-- SetAgentSecrets names the secrets an agent's tasks receive, when it is at version, or at any version when version
-- is negative: none otherwise.
-- name: SetAgentSecrets :one
UPDATE agents SET secrets = @secrets, updated_at = now()
WHERE principal_id = @id AND org_id = @org_id AND (@version::bigint < 0 OR version = @version::bigint)
RETURNING version;

-- Models lists the catalog's models of the providers an organization connected: those the catalog lists, and those its
-- agents run on that it no longer does, by provider and name, each with whether it is the organization's default.
-- name: Models :many
SELECT c.provider, c.model, c.prices, c.max_input_tokens, c.max_output_tokens, c.deprecation_date, c.listed, c.updated_at,
    c.version, (c.listed AND o.default_provider IS NOT DISTINCT FROM c.provider AND o.default_model IS NOT DISTINCT FROM c.model)::boolean AS is_default
FROM model_catalog c JOIN model_providers p ON p.org_id = @org_id AND p.provider = c.provider JOIN organizations o ON o.id = p.org_id
WHERE c.listed OR EXISTS (SELECT FROM agents a WHERE a.org_id = p.org_id AND a.provider = c.provider AND a.model = c.model)
ORDER BY c.provider, c.model;

-- Model finds one of the models Models lists.
-- name: Model :one
SELECT c.provider, c.model, c.prices, c.max_input_tokens, c.max_output_tokens, c.deprecation_date, c.listed, c.updated_at,
    c.version, (c.listed AND o.default_provider IS NOT DISTINCT FROM c.provider AND o.default_model IS NOT DISTINCT FROM c.model)::boolean AS is_default
FROM model_catalog c JOIN model_providers p ON p.org_id = @org_id AND p.provider = c.provider JOIN organizations o ON o.id = p.org_id
WHERE c.provider = @provider AND c.model = @name
    AND (c.listed OR EXISTS (SELECT FROM agents a WHERE a.org_id = p.org_id AND a.provider = c.provider AND a.model = c.model));

-- ModelAgents lists the agents of an organization that run on its models, by name, with the model each runs on.
-- name: ModelAgents :many
SELECT a.principal_id, a.name, p.username, a.provider::text AS provider, a.model::text AS model
FROM agents a JOIN principals p ON p.id = a.principal_id
WHERE a.org_id = @org_id AND a.provider IS NOT NULL ORDER BY lower(a.name), a.principal_id;

-- ShareModelCatalog holds the installation's model catalog against a sync's replacing it until the transaction ends, so
-- that a model the transaction puts an agent on stays in the catalog: a sync keeps the models agents run on.
-- name: ShareModelCatalog :exec
SELECT pg_advisory_xact_lock_shared(hashtextextended('cobranch.model_catalog', 0));

-- CatalogModel answers whether the catalog lists a model of a provider: no row for a model it doesn't hold.
-- name: CatalogModel :one
SELECT listed FROM model_catalog WHERE provider = @provider AND model = @model;

-- SetDefaultModel makes a model of a provider the organization's default, which a new agent starts on.
-- name: SetDefaultModel :exec
UPDATE organizations SET default_provider = @provider, default_model = @model WHERE id = @org_id;

-- UnsetDefaultModel leaves the organization with no default model, if the model of a provider is its default.
-- name: UnsetDefaultModel :exec
UPDATE organizations SET default_provider = NULL, default_model = NULL
WHERE id = @org_id AND default_provider = @provider AND default_model = @model;

-- UnsetDefaultProvider leaves the organization with no default model, if its default is a model of a provider.
-- name: UnsetDefaultProvider :exec
UPDATE organizations SET default_provider = NULL, default_model = NULL WHERE id = @org_id AND default_provider = @provider;

-- StartOnDefaultModel puts a new agent of an organization on the organization's default model, when it has one that the
-- catalog lists, of a provider it has.
-- name: StartOnDefaultModel :exec
UPDATE agents a SET provider = o.default_provider, model = o.default_model
FROM organizations o JOIN model_providers p ON p.org_id = o.id AND p.provider = o.default_provider
    JOIN model_catalog c ON c.provider = o.default_provider AND c.model = o.default_model AND c.listed
WHERE a.principal_id = @id AND o.id = a.org_id;
