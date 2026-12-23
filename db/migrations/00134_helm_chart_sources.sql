-- A Helm root whose chart isn't the commit's names it by its chart repository's name for it and the repository's
-- address, or by its oci:// address, and by its version, which may be a range of versions
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Charts from repositories
-- and registries"). A delivery's Helm root keeps the chart as its claim planned it, and an environment's release keeps
-- it as the delivery that recorded the release planned it. Every look, the controller reads which version a release's
-- range admits now and compares it with the version the release was made from.

-- +goose Up

-- The chart as the root names it: empty for a chart of the commit, and for a root that isn't a Helm root.
ALTER TABLE delivery_roots ADD COLUMN source_chart text NOT NULL DEFAULT '',
    ADD COLUMN source_repository text NOT NULL DEFAULT '',
    ADD COLUMN source_version text NOT NULL DEFAULT '';

-- The chart as the root that delivered the release names it. A release recorded before this has none, until its
-- next delivery records it.
ALTER TABLE environment_releases ADD COLUMN source_chart text NOT NULL DEFAULT '',
    ADD COLUMN source_repository text NOT NULL DEFAULT '',
    ADD COLUMN source_version text NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE environment_releases DROP COLUMN source_version, DROP COLUMN source_repository, DROP COLUMN source_chart;
ALTER TABLE delivery_roots DROP COLUMN source_version, DROP COLUMN source_repository, DROP COLUMN source_chart;
