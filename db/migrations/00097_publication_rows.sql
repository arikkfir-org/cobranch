-- The publication check reads everything a repository would publish, not its Git history alone
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx, "What a check reads"):
-- what the repository says of itself, its annotations, its runs and the logs kept of them, its issues with their labels
-- and comments, its reviews and branch chats, and its deliveries and environments. A finding in one of those names the
-- row that holds it and the field, never the value.
-- +goose Up

-- scanned_at is when a scan began to read: what changed in the repository after it isn't in the check. The counts are
-- how many of each kind of row it read, and how many logs it skipped, larger than a check reads.
ALTER TABLE publication_checks
    ADD COLUMN scanned_at timestamptz,
    ADD COLUMN annotation_count integer NOT NULL DEFAULT 0,
    ADD COLUMN run_count integer NOT NULL DEFAULT 0,
    ADD COLUMN log_count integer NOT NULL DEFAULT 0,
    ADD COLUMN skipped_log_count integer NOT NULL DEFAULT 0,
    ADD COLUMN issue_count integer NOT NULL DEFAULT 0,
    ADD COLUMN label_count integer NOT NULL DEFAULT 0,
    ADD COLUMN comment_count integer NOT NULL DEFAULT 0,
    ADD COLUMN review_count integer NOT NULL DEFAULT 0,
    ADD COLUMN delivery_count integer NOT NULL DEFAULT 0,
    ADD COLUMN environment_count integer NOT NULL DEFAULT 0;

-- A finding in a row names it by its ID (object_id), and by the number people know it by (object_number: a run's, an
-- issue's or a delivery's, or a comment's issue's), the field that holds it, and where in the row (path: a log's
-- container, an annotation's name, a comment's or an environment's branch). The row isn't a reference: a finding
-- outlives the comment someone deleted to fix it. An object of the history keeps its SHA, and a row has none.
ALTER TABLE publication_findings
    ADD COLUMN object_id uuid,
    ADD COLUMN object_number bigint,
    ADD COLUMN field text,
    ALTER COLUMN object_sha DROP NOT NULL,
    DROP CONSTRAINT publication_findings_object_kind_check,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag', 'repository', 'annotation', 'run', 'log',
        'issue', 'label', 'comment', 'review', 'delivery', 'environment')),
    ADD CONSTRAINT publication_findings_object CHECK ((object_kind IN ('file', 'commit', 'tag')) = (object_sha IS NOT NULL)
        AND (object_sha IS NULL) = (object_id IS NOT NULL));

-- +goose Down
-- Rolling back forgets the findings in rows, which have no SHA, and what the checks read of them.
DELETE FROM publication_findings WHERE object_sha IS NULL;
ALTER TABLE publication_findings
    DROP CONSTRAINT publication_findings_object,
    DROP CONSTRAINT publication_findings_object_kind_check,
    ADD CONSTRAINT publication_findings_object_kind_check CHECK (object_kind IN ('file', 'commit', 'tag')),
    ALTER COLUMN object_sha SET NOT NULL,
    DROP COLUMN field,
    DROP COLUMN object_number,
    DROP COLUMN object_id;
ALTER TABLE publication_checks
    DROP COLUMN environment_count,
    DROP COLUMN delivery_count,
    DROP COLUMN review_count,
    DROP COLUMN comment_count,
    DROP COLUMN label_count,
    DROP COLUMN issue_count,
    DROP COLUMN skipped_log_count,
    DROP COLUMN log_count,
    DROP COLUMN run_count,
    DROP COLUMN annotation_count,
    DROP COLUMN scanned_at;
