-- A preview as a visitor: whoever may turn an organization or a repository public reads it as a visitor will once it
-- is, before anyone else can (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx,
-- "Preview as a visitor"). Their transaction is a visitor's, pinned by pin_visitor to cobranch_public, which only reads,
-- and pin_preview names the one scope it reads as public besides what is: the organization, or one repository of a
-- public organization. The policies that admit what is public admit what turning that scope public would make public
-- too, and anonymous_grants, which the authorizer's reads of what is public read, adds the grant turning it public would
-- write: the only one Anonymous may hold there (00094's grants_anonymous), so a preview and a publication can't hold
-- different permissions.
-- +goose Up

-- +goose StatementBegin
-- pin_preview has the transaction read repository repo as public, or with repo NULL organization org, until it ends.
-- It names the scope alone: previewed_organization and previewed_repositories say what turning it public would make
-- public.
CREATE FUNCTION pin_preview(org uuid, repo uuid) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM set_config('cobranch.preview_org_id', CASE WHEN repo IS NULL THEN coalesce(org::text, '') ELSE '' END, true);
    PERFORM set_config('cobranch.preview_repo_id', coalesce(repo::text, ''), true);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- previewed_organization is the organization the transaction previews, while it may turn public: it is the pinned one,
-- it isn't being deleted and the installation allows public access. It runs as the owner of the tables, since a
-- visitor reads none of installation_settings and policy public on organizations calls it.
CREATE FUNCTION previewed_organization() RETURNS uuid LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT o.id FROM organizations o
    WHERE o.id = nullif(current_setting('cobranch.preview_org_id', true), '')::uuid AND o.id = current_org()
      AND o.deleting_at IS NULL AND coalesce((SELECT s.public_access = 'allowed' FROM installation_settings s), false)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- previewed_repositories lists the repositories of the pinned organization that turning the previewed scope public
-- would make public: the previewed repository, while its organization is public, or for a previewed organization
-- those on which Anonymous holds Public reader already, which none does through Cobranch's API, since turning an
-- organization private takes every role Anonymous holds on its repositories. It runs as the owner of the tables, since
-- policy public on repositories calls it.
CREATE FUNCTION previewed_repositories() RETURNS SETOF uuid LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT rp.id FROM repositories rp JOIN organizations o ON o.id = rp.org_id
    WHERE rp.org_id = current_org()
      AND ((rp.id = nullif(current_setting('cobranch.preview_repo_id', true), '')::uuid AND o.public)
        OR (rp.org_id = previewed_organization() AND anonymous_holds('00000000-0000-7000-8000-000000000310', 'repository', rp.id)))
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION previewed_organization() FROM PUBLIC;
REVOKE ALL ON FUNCTION previewed_repositories() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION previewed_organization() TO cobranch_public, cobranch_tenant;
GRANT EXECUTE ON FUNCTION previewed_repositories() TO cobranch_public, cobranch_tenant;

-- +goose StatementBegin
-- anonymous_grants lists Anonymous's grants: those written, and those that turning the previewed scope public would
-- make count, Visitor at the organization or Public reader on the repository.
CREATE FUNCTION anonymous_grants() RETURNS TABLE (role_id uuid, scope text, scope_id uuid) LANGUAGE sql STABLE AS $$
    SELECT g.role_id, g.scope, g.scope_id FROM grants g WHERE g.principal_id = '00000000-0000-7000-8000-000000000001'
    UNION
    SELECT '00000000-0000-7000-8000-000000000205'::uuid, 'organization', p.id FROM (SELECT previewed_organization() AS id) p WHERE p.id IS NOT NULL
    UNION
    SELECT '00000000-0000-7000-8000-000000000310'::uuid, 'repository', p.id FROM previewed_repositories() p (id)
$$;
-- +goose StatementEnd

-- The organization and its repositories while public or previewed, and every row a visitor reads through them.
ALTER POLICY public ON organizations USING (id = (SELECT current_org()) AND (public OR id = (SELECT previewed_organization())));
ALTER POLICY public ON repositories USING (org_id = (SELECT current_org()) AND (public OR id IN (SELECT previewed_repositories())));
ALTER POLICY public ON organization_slugs USING (org_id = (SELECT current_org())
    AND org_id IN (SELECT id FROM organizations WHERE public OR id = (SELECT previewed_organization())));
ALTER POLICY public ON artifacts USING (org_id = (SELECT current_org())
    AND repo_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories())) AND public_access = 'view');
ALTER POLICY public ON principals USING ((SELECT public OR id = (SELECT previewed_organization()) FROM organizations WHERE id = (SELECT current_org()))
    AND (kind IN ('anonymous', 'installation', 'automation')
        OR (kind = 'user' AND member_of_current_org(id))
        OR (org_id = (SELECT current_org()) AND kind IN ('job', 'target', 'agent'))));
ALTER POLICY public ON grants USING (principal_id = '00000000-0000-7000-8000-000000000001'
    AND ((scope = 'organization' AND scope_id IN (SELECT id FROM organizations WHERE public OR id = (SELECT previewed_organization())))
        OR (scope = 'repository' AND scope_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories())))));
ALTER POLICY public ON roles USING ((org_id IS NULL OR org_id = (SELECT current_org())) AND id IN (SELECT role_id FROM anonymous_grants()));

-- +goose StatementBegin
DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['repository_slugs', 'refs', 'packs', 'pushes', 'commits', 'branches', 'annotations',
        'merge_requirements', 'settings_files', 'reviews', 'jobs', 'job_runs', 'delivery_targets', 'environments',
        'deliveries', 'issues'] LOOP
        EXECUTE format('ALTER POLICY public ON %I USING (org_id = (SELECT current_org())
            AND repo_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories())))', tbl);
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- open_to_visitors, as 00096 made it, with a default that admits the previewed repository's rows too.
CREATE OR REPLACE FUNCTION open_to_visitors(tbl regclass, visible text DEFAULT NULL) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF visible IS NULL THEN
        IF (SELECT count(*) FROM pg_attribute WHERE attrelid = tbl AND attname IN ('org_id', 'repo_id') AND NOT attisdropped) <> 2 THEN
            RAISE EXCEPTION 'table % has no org_id and repo_id: say which of its rows visitors read', tbl;
        END IF;
        visible := 'org_id = (SELECT current_org()) AND repo_id IN (SELECT id FROM repositories WHERE public OR id IN (SELECT previewed_repositories()))';
    END IF;
    IF NOT (SELECT relrowsecurity FROM pg_class WHERE oid = tbl) THEN
        EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('CREATE POLICY members ON %s TO cobranch_tenant USING (true) WITH CHECK (true)', tbl);
    END IF;
    EXECUTE format('GRANT SELECT ON %s TO cobranch_public', tbl);
    EXECUTE format('CREATE POLICY public ON %s FOR SELECT TO cobranch_public USING (%s)', tbl, visible);
END
$$;
-- +goose StatementEnd

-- +goose Down

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION open_to_visitors(tbl regclass, visible text DEFAULT NULL) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF visible IS NULL THEN
        IF (SELECT count(*) FROM pg_attribute WHERE attrelid = tbl AND attname IN ('org_id', 'repo_id') AND NOT attisdropped) <> 2 THEN
            RAISE EXCEPTION 'table % has no org_id and repo_id: say which of its rows visitors read', tbl;
        END IF;
        visible := 'org_id = (SELECT current_org()) AND repo_id IN (SELECT id FROM repositories WHERE public)';
    END IF;
    IF NOT (SELECT relrowsecurity FROM pg_class WHERE oid = tbl) THEN
        EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('CREATE POLICY members ON %s TO cobranch_tenant USING (true) WITH CHECK (true)', tbl);
    END IF;
    EXECUTE format('GRANT SELECT ON %s TO cobranch_public', tbl);
    EXECUTE format('CREATE POLICY public ON %s FOR SELECT TO cobranch_public USING (%s)', tbl, visible);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY['repository_slugs', 'refs', 'packs', 'pushes', 'commits', 'branches', 'annotations',
        'merge_requirements', 'settings_files', 'reviews', 'jobs', 'job_runs', 'delivery_targets', 'environments',
        'deliveries', 'issues'] LOOP
        EXECUTE format('ALTER POLICY public ON %I USING (org_id = (SELECT current_org())
            AND repo_id IN (SELECT id FROM repositories WHERE public))', tbl);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER POLICY public ON roles USING ((org_id IS NULL OR org_id = (SELECT current_org())) AND id IN (SELECT role_id FROM grants));
ALTER POLICY public ON grants USING (principal_id = '00000000-0000-7000-8000-000000000001'
    AND ((scope = 'organization' AND scope_id IN (SELECT id FROM organizations WHERE public))
        OR (scope = 'repository' AND scope_id IN (SELECT id FROM repositories WHERE public))));
ALTER POLICY public ON principals USING ((SELECT public FROM organizations WHERE id = (SELECT current_org()))
    AND (kind IN ('anonymous', 'installation', 'automation')
        OR (kind = 'user' AND member_of_current_org(id))
        OR (org_id = (SELECT current_org()) AND kind IN ('job', 'target', 'agent'))));
ALTER POLICY public ON artifacts USING (org_id = (SELECT current_org())
    AND repo_id IN (SELECT id FROM repositories WHERE public) AND public_access = 'view');
ALTER POLICY public ON organization_slugs USING (org_id = (SELECT current_org())
    AND org_id IN (SELECT id FROM organizations WHERE public));
ALTER POLICY public ON repositories USING (org_id = (SELECT current_org()) AND public);
ALTER POLICY public ON organizations USING (id = (SELECT current_org()) AND public);

DROP FUNCTION anonymous_grants();
DROP FUNCTION previewed_repositories();
DROP FUNCTION previewed_organization();
DROP FUNCTION pin_preview(uuid, uuid);
