-- A Helm root is a Helm release, which Helm installs, upgrades and uninstalls in the root's pod through the cluster
-- route (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Helm releases"). A
-- delivery's Helm root keeps its release, as its claim planned it, and what its pod reported of it; an environment
-- keeps each release its deliveries installed, which the controller compares with the cluster and a teardown
-- uninstalls.

-- +goose Up

-- A Helm root's release and the release's namespace, how long Helm waits for it, whether it is a release the commit
-- dropped, which the delivery uninstalls, and what its pod reported of the release.
ALTER TABLE delivery_roots ADD COLUMN release_name text,
    ADD COLUMN release_namespace text,
    ADD COLUMN timeout_seconds integer CHECK (timeout_seconds > 0),
    ADD COLUMN dropped boolean NOT NULL DEFAULT false,
    ADD COLUMN report jsonb,
    ADD CONSTRAINT delivery_roots_release CHECK ((kind = 'helm') = (release_name IS NOT NULL AND release_namespace IS NOT NULL
        AND timeout_seconds IS NOT NULL));

-- One release an environment holds: the root that delivers it, the revision Cobranch last made or found deployed,
-- the digests of the chart and the merged values it was made with, and how long Helm waits for it, which its
-- uninstall takes too.
CREATE TABLE environment_releases (
    environment_id uuid NOT NULL REFERENCES environments (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    namespace text NOT NULL,
    name text NOT NULL,
    root text NOT NULL,
    revision integer NOT NULL CHECK (revision > 0),
    chart_digest text NOT NULL,
    values_digest text NOT NULL,
    timeout_seconds integer NOT NULL CHECK (timeout_seconds > 0),
    delivery_id uuid REFERENCES deliveries (id) ON DELETE SET NULL,
    PRIMARY KEY (environment_id, namespace, name)
);
CREATE INDEX environment_releases_org ON environment_releases (org_id);

SELECT isolate_organization('environment_releases');
SELECT close_to_visitors('environment_releases');

-- Today's Helm roots rendered their charts; from now on a delivery's claim plans each as a release, and its first
-- delivery installs it, taking the objects the render applied.

-- +goose Down

DROP TABLE environment_releases;
ALTER TABLE delivery_roots DROP CONSTRAINT delivery_roots_release, DROP COLUMN report, DROP COLUMN dropped,
    DROP COLUMN timeout_seconds, DROP COLUMN release_namespace, DROP COLUMN release_name;
