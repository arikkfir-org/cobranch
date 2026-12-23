-- Public access, the model (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/public-access.mdx,
-- "How a read is answered"): permission org.view, which sees an organization without its members and principals and
-- which every role that reads the organization holds too; the built-in roles Visitor and Public reader, which
-- Anonymous alone holds, at an organization and on a repository; and the installation setting that allows public
-- access, forbidden unless an administrator allows it. Anonymous holds those two roles and no other, so its grants
-- read and never write. An artifact's public audience, none or view, is its own beside its repository's and its
-- organization's; nothing reads it yet.
-- +goose Up

UPDATE roles SET permissions = permissions || '{org.view}' WHERE 'org.read' = ANY (permissions) AND NOT 'org.view' = ANY (permissions);
ALTER TABLE roles ADD CONSTRAINT roles_org_view CHECK (NOT 'org.read' = ANY (permissions) OR 'org.view' = ANY (permissions));

INSERT INTO roles (id, scope, name, description, permissions, built_in) VALUES
    ('00000000-0000-7000-8000-000000000205', 'organization', 'Visitor', 'Sees the organization and its public repositories: what Anonymous holds at a public organization.',
     '{org.view}', true),
    ('00000000-0000-7000-8000-000000000310', 'repository', 'Public reader', 'Reads the repository and its issues: what Anonymous holds on a public repository.',
     '{repo.read,issues.read}', true);

ALTER TABLE grants ADD CONSTRAINT grants_anonymous CHECK (
    (principal_id = '00000000-0000-7000-8000-000000000001')
        = (role_id IN ('00000000-0000-7000-8000-000000000205', '00000000-0000-7000-8000-000000000310'))
    AND (role_id <> '00000000-0000-7000-8000-000000000205' OR scope = 'organization')
    AND (role_id <> '00000000-0000-7000-8000-000000000310' OR scope = 'repository'));

ALTER TABLE installation_settings
    ADD COLUMN public_access text NOT NULL DEFAULT 'forbidden' CHECK (public_access IN ('forbidden', 'allowed'));

ALTER TABLE artifacts ADD COLUMN public_access text NOT NULL DEFAULT 'none' CHECK (public_access IN ('none', 'view'));

-- +goose Down
-- Rolling back forgets the setting, and every grant to Anonymous with its roles: whatever was public turns private.
ALTER TABLE artifacts DROP COLUMN public_access;
ALTER TABLE installation_settings DROP COLUMN public_access;
ALTER TABLE grants DROP CONSTRAINT grants_anonymous;
DELETE FROM roles WHERE id IN ('00000000-0000-7000-8000-000000000205', '00000000-0000-7000-8000-000000000310');
ALTER TABLE roles DROP CONSTRAINT roles_org_view;
UPDATE roles SET permissions = array_remove(permissions, 'org.view');
