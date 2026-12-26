-- Access to an issue follows its repository
-- (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-access.mdx): the repository roles hold the
-- issues' permissions, on the issues of the repository where they are granted, and Member holds none.
-- +goose Up

-- Appended and removed, never set, so that other migrations' additions stay. A custom role keeps what it holds.
UPDATE roles SET permissions = permissions || '{issues.read}'
WHERE id IN ('00000000-0000-7000-8000-000000000301', '00000000-0000-7000-8000-000000000302', '00000000-0000-7000-8000-000000000303')
    AND NOT permissions @> '{issues.read}';
UPDATE roles SET permissions = permissions || '{issues.write}'
WHERE id IN ('00000000-0000-7000-8000-000000000302', '00000000-0000-7000-8000-000000000303') AND NOT permissions @> '{issues.write}';
UPDATE roles SET permissions = permissions || '{issues.manage}'
WHERE id = '00000000-0000-7000-8000-000000000303' AND NOT permissions @> '{issues.manage}';
UPDATE roles SET permissions = array_remove(array_remove(permissions, 'issues.read'), 'issues.write')
WHERE id = '00000000-0000-7000-8000-000000000202' AND permissions && '{issues.read,issues.write}';

-- +goose Down
UPDATE roles SET permissions = permissions || '{issues.read,issues.write}'
WHERE id = '00000000-0000-7000-8000-000000000202' AND NOT permissions && '{issues.read,issues.write}';
UPDATE roles SET permissions = array_remove(array_remove(array_remove(permissions, 'issues.read'), 'issues.write'), 'issues.manage')
WHERE id IN ('00000000-0000-7000-8000-000000000301', '00000000-0000-7000-8000-000000000302', '00000000-0000-7000-8000-000000000303')
    AND permissions && '{issues.read,issues.write,issues.manage}';
