-- Branch numbers: every branch has a running number in its repository, given when it is created and kept for good, live
-- or archived, whatever its name becomes: kfirs/website#412
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-numbers.mdx).
-- +goose Up

-- The last number a repository gave a branch, which the next one's transaction increments: numbers are never shared or
-- reused, a branch deleted for good keeping its own. Bookkeeping, so no trigger audit().
CREATE TABLE branch_numbers (
    repo_id uuid PRIMARY KEY REFERENCES repositories (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    last integer NOT NULL
);

ALTER TABLE branches ADD COLUMN number integer;

-- The branches there are take theirs in the order they were created. A live hidden branch, such as the merge queue's
-- candidate, has none: nobody cites it, and Cobranch keeps no archive of it.
UPDATE branches b SET number = n.number
FROM (SELECT id, row_number() OVER (PARTITION BY repo_id ORDER BY created_at, id) AS number FROM branches
    WHERE archived_at IS NOT NULL OR NOT starts_with(name, 'cobranch/')) n
WHERE n.id = b.id;
INSERT INTO branch_numbers (repo_id, org_id, last)
SELECT repo_id, org_id, max(number) FROM branches WHERE number IS NOT NULL GROUP BY repo_id, org_id;

-- The update queued the publication checks' deferred triggers, which a change of the table can't wait for.
SET CONSTRAINTS ALL IMMEDIATE;
ALTER TABLE branches ADD CONSTRAINT branches_number CHECK (number IS NOT NULL OR (archived_at IS NULL AND starts_with(name, 'cobranch/')));
CREATE UNIQUE INDEX branches_number_unique ON branches (repo_id, number);

-- +goose StatementBegin
-- number_branch gives a new branch its repository's next number, whoever inserts it: a server of the release before
-- this one, which a rolling upgrade keeps taking pushes, knows of no number. The counter's row stays locked until the
-- transaction ends, so branches created at once take numbers one after another.
CREATE FUNCTION number_branch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO branch_numbers (repo_id, org_id, last) VALUES (NEW.repo_id, NEW.org_id, 1)
    ON CONFLICT (repo_id) DO UPDATE SET last = branch_numbers.last + 1
    RETURNING last INTO NEW.number;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER number_branch BEFORE INSERT ON branches
    FOR EACH ROW WHEN (NOT starts_with(NEW.name, 'cobranch/')) EXECUTE FUNCTION number_branch();

SELECT isolate_organization('branch_numbers');
SELECT close_to_visitors('branch_numbers');

-- +goose Down
-- Rolling back forgets every number; migrating up again numbers the branches there are then, in the order they were
-- created, so a branch deleted for good meanwhile shifts those after it.
DROP TRIGGER number_branch ON branches;
DROP FUNCTION number_branch();
DROP INDEX branches_number_unique;
ALTER TABLE branches DROP CONSTRAINT branches_number;
ALTER TABLE branches DROP COLUMN number;
DROP TABLE branch_numbers;
