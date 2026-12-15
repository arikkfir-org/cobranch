-- An organization's own models go: its agents run on the installation's catalog, and its default model is its own
-- (00122_default_model.sql), so nothing has read models since
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.md, "Data model").
-- +goose Up
DROP TABLE models;

-- +goose Down

-- The table as 00050_spend_and_caps.sql made it and later migrations kept it, isolated, closed to visitors and followed.
-- Its rows are the models the organization's agents run on and its default, without prices, as 00050 filled it: what
-- the release before 00122, which reads it, needs to keep its agents running.
CREATE TABLE models (
    org_id uuid NOT NULL,
    provider text NOT NULL,
    model text NOT NULL CHECK (char_length(model) BETWEEN 1 AND 200),
    input_price bigint NOT NULL DEFAULT 0 CHECK (input_price BETWEEN 0 AND 10000000000),
    output_price bigint NOT NULL DEFAULT 0 CHECK (output_price BETWEEN 0 AND 10000000000),
    is_default boolean NOT NULL DEFAULT false,
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    version bigint NOT NULL DEFAULT 1,
    PRIMARY KEY (org_id, provider, model),
    FOREIGN KEY (org_id, provider) REFERENCES model_providers (org_id, provider) ON DELETE CASCADE
);
CREATE UNIQUE INDEX models_default ON models (org_id) WHERE is_default;
CREATE INDEX models_created_by ON models (created_by) WHERE created_by IS NOT NULL;
CREATE TRIGGER bump_version BEFORE UPDATE ON models FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON models FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON models
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');
SELECT isolate_organization('models');
SELECT close_to_visitors('models');

INSERT INTO models (org_id, provider, model)
SELECT DISTINCT org_id, provider, model FROM agents WHERE provider IS NOT NULL;
INSERT INTO models (org_id, provider, model, is_default)
SELECT o.id, o.default_provider, o.default_model, true FROM organizations o
JOIN model_providers p ON p.org_id = o.id AND p.provider = o.default_provider
WHERE o.default_provider IS NOT NULL
ON CONFLICT (org_id, provider, model) DO UPDATE SET is_default = true;
