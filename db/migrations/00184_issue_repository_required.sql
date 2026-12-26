-- Every issue and every epic belongs to a repository, and a deleted repository takes its issues with it
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-access.mdx, "Rollout").
-- +goose Up

-- A server of the release before may still make one without: it waits, so that the count below holds.
LOCK TABLE issues IN ACCESS EXCLUSIVE MODE;

-- Nothing can guess where an old issue belongs, so this stops while one has no repository, and changes nothing.
-- +goose StatementBegin
DO $$
DECLARE
    unattached_count bigint;
BEGIN
    SELECT count(*) INTO unattached_count FROM issues WHERE repo_id IS NULL;
    IF unattached_count > 0 THEN
        RAISE EXCEPTION '% issues and epics have no repository', unattached_count
            USING HINT = 'Run the release you came from, give each of them a repository or delete it, then upgrade again.';
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE issues ALTER COLUMN repo_id SET NOT NULL,
    DROP CONSTRAINT issues_repo_id_fkey,
    ADD CONSTRAINT issues_repo_id_fkey FOREIGN KEY (repo_id) REFERENCES repositories (id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE issues ALTER COLUMN repo_id DROP NOT NULL,
    DROP CONSTRAINT issues_repo_id_fkey,
    ADD CONSTRAINT issues_repo_id_fkey FOREIGN KEY (repo_id) REFERENCES repositories (id) ON DELETE SET NULL;
