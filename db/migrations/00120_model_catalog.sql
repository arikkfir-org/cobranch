-- The installation's model catalog: every chat model of the providers Cobranch has adapters for, with what its tokens
-- cost, read from LiteLLM's catalog file
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.mdx). Each release carries a
-- snapshot of it, which cobranch migrate seeds; maintenance syncs it from the chart's models.catalog.url every hour, and
-- the Back-office's Sync at once. It belongs to no organization, and Cobranch alone writes it, so it isn't audited.

-- +goose Up

-- A provider's model: its name as the provider's API takes it, its prices, its token limits and the date its provider
-- retires it. Prices are millionths of a US dollar per million tokens, as models' are; prices holds every price field of
-- LiteLLM's entry verbatim, for pricing each kind of token apart. A model LiteLLM no longer lists stays, unlisted, while
-- an agent runs on it.
CREATE TABLE model_catalog (
    provider text NOT NULL,
    model text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
    input_price bigint NOT NULL CHECK (input_price BETWEEN 0 AND 10000000000),
    output_price bigint NOT NULL CHECK (output_price BETWEEN 0 AND 10000000000),
    prices jsonb NOT NULL CHECK (jsonb_typeof(prices) = 'object'),
    max_input_tokens bigint CHECK (max_input_tokens > 0),
    max_output_tokens bigint CHECK (max_output_tokens > 0),
    deprecation_date date,
    listed boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, model)
);
CREATE TRIGGER bump_version BEFORE UPDATE ON model_catalog FOR EACH ROW EXECUTE FUNCTION bump_version();
SELECT close_to_visitors('model_catalog');

-- Where the catalog last came from and when: one row. source is the URL it synced from, or 'bundled' for the release's
-- snapshot, whose LiteLLM commit litellm_commit names; etag is the URL's ETag for what the catalog holds, which the next
-- sync sends; synced_at is when its content was read from LiteLLM. A sync that failed records why, until one succeeds.
CREATE TABLE model_catalog_sync (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    source text,
    litellm_commit text,
    etag text,
    synced_at timestamptz,
    failed_at timestamptz,
    failure text,
    version bigint NOT NULL DEFAULT 1,
    CHECK ((source IS NULL) = (synced_at IS NULL)),
    CHECK ((failed_at IS NULL) = (failure IS NULL))
);
CREATE TRIGGER bump_version BEFORE UPDATE ON model_catalog_sync FOR EACH ROW EXECUTE FUNCTION bump_version();
INSERT INTO model_catalog_sync DEFAULT VALUES;
SELECT close_to_visitors('model_catalog_sync');

-- Organizations read the catalog; only Cobranch's own work, which no organization pins, writes it.
REVOKE INSERT, UPDATE, DELETE ON model_catalog, model_catalog_sync FROM cobranch_tenant;

-- +goose Down

DROP TABLE model_catalog_sync;
DROP TABLE model_catalog;
