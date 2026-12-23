-- Organizations on the installation's model catalog: an organization's agents run on the catalog's models of the
-- providers it connected, at the catalog's prices, so its own models and their prices go
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.mdx, "What organizations get").
-- What stays the organization's own is its default model, which a new agent starts on: it moves from models to the
-- organization. Nothing reads models any more; the release after this one drops it, once no pod of the release before
-- this one, which still reads it, runs.
-- +goose Up

-- The model a new agent of the organization starts on, by its provider and its name in the catalog, or none. It counts
-- only while the organization has that provider and the catalog lists the model.
ALTER TABLE organizations
    ADD COLUMN default_provider text,
    ADD COLUMN default_model text,
    ADD CONSTRAINT organizations_default_model CHECK ((default_provider IS NULL) = (default_model IS NULL));

-- A default moves only while the catalog lists it, as one that counts (a model of the organization's is always of a
-- provider it has): one the catalog doesn't list would come back to life once the catalog lists it again, which no
-- administrator picked. An installation whose catalog is still empty, as one that skipped the release that brought it
-- is, keeps every default: migrate seeds the catalog after this, which clears the defaults it doesn't list.
UPDATE organizations o SET default_provider = m.provider, default_model = m.model
FROM models m WHERE m.org_id = o.id AND m.is_default
    AND (NOT EXISTS (SELECT FROM model_catalog)
        OR EXISTS (SELECT FROM model_catalog c WHERE c.provider = m.provider AND c.model = m.model AND c.listed));

-- Settings · Models shows which model is the default as it changes, as it showed models' changes
-- (00066_change_notifications.sql).
CREATE TRIGGER notify_changes AFTER UPDATE OF default_provider, default_model ON organizations FOR EACH ROW
    WHEN (OLD.default_provider IS DISTINCT FROM NEW.default_provider OR OLD.default_model IS DISTINCT FROM NEW.default_model)
    EXECUTE FUNCTION notify_changes('id');

-- +goose Down
DROP TRIGGER notify_changes ON organizations;
ALTER TABLE organizations DROP CONSTRAINT organizations_default_model, DROP COLUMN default_model, DROP COLUMN default_provider;
