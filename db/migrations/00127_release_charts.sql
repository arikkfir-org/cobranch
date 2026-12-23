-- An environment's Helm release keeps, beside its revision, Helm's status of that revision, the name and version of
-- the chart it was made from and the notes Helm rendered from the chart's NOTES.txt, as its delivery's pod reported
-- them, which the environment's page shows
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Helm releases").

-- +goose Up

ALTER TABLE environment_releases ADD COLUMN status text NOT NULL DEFAULT '',
    ADD COLUMN chart text NOT NULL DEFAULT '',
    ADD COLUMN chart_version text NOT NULL DEFAULT '',
    ADD COLUMN notes text NOT NULL DEFAULT '';

-- A release recorded before this takes its status from its delivery's report, which held no chart or notes: those come
-- with its next delivery.
UPDATE environment_releases e SET status = coalesce(r.report ->> 'status', '')
FROM delivery_roots r
WHERE r.delivery_id = e.delivery_id AND r.name = e.root AND r.kind = 'helm';

-- +goose Down

ALTER TABLE environment_releases DROP COLUMN notes, DROP COLUMN chart_version, DROP COLUMN chart, DROP COLUMN status;
