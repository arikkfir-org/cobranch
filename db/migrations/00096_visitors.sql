-- The role a visitor's work runs as: a caller who holds nothing of their own in the organization they read, signed in
-- or not, reads through Anonymous what is public there, and PostgreSQL holds it to that under the services' checks
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/public-access.mdx). A transaction pinned
-- for a visitor (pin_visitor) works as cobranch_public, which may only SELECT, only from the tables visitors read, and
-- only, through policy public on each of them, rows of the pinned organization while it is public and of its public
-- repositories. Every other table it has no privilege on, so a query that reaches for one fails rather than leaks.
--
-- Two columns make the policies cheap: organizations.public and repositories.public, which triggers keep from what
-- makes them so, the grants to Anonymous of roles Visitor and Public reader (00094) and installation setting
-- public_access, so a policy reads a boolean instead of joining grants to roles on every row. The grants stay the
-- truth: the triggers set the columns whatever a write asks for.
--
-- Every table says whether visitors read it: open_to_visitors gives one policy public and the privilege to read it,
-- close_to_visitors a policy public that admits nothing and no privilege at all. A later migration that creates a
-- table ends with one of the two; a test fails the build of one that doesn't.
--
-- Like cobranch_tenant (00063), the role belongs to the server rather than the database, and the connecting role may
-- be one that can't make roles, when its operator made cobranch_public for it.

-- +goose Up

-- +goose StatementBegin
DO $$
DECLARE
    lend text := 'GRANT cobranch_public TO ' || quote_ident(current_user) || '; then migrate again.';
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'cobranch_public') THEN
        BEGIN
            CREATE ROLE cobranch_public NOLOGIN;
        EXCEPTION
            -- Another database's migration made it between the check and here.
            WHEN duplicate_object OR unique_violation THEN NULL;
            WHEN insufficient_privilege THEN
                RAISE EXCEPTION 'role % may not create role cobranch_public', current_user
                    USING HINT = 'As a role that may, run: CREATE ROLE cobranch_public NOLOGIN; ' || lend;
        END;
    END IF;
    -- A superuser switches to any role; any other needs to be a member of it.
    IF NOT pg_has_role(current_user, 'cobranch_public', 'SET') THEN
        BEGIN
            EXECUTE format('GRANT cobranch_public TO %I', current_user);
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE EXCEPTION 'role % may not work as role cobranch_public', current_user
                USING HINT = 'As a role that may, run: ' || lend;
        END;
    END IF;
END
$$;
-- +goose StatementEnd

-- No default privileges: a table a later migration creates is closed to visitors until it says otherwise.
GRANT USAGE ON SCHEMA public TO cobranch_public;

-- +goose StatementBegin
-- pin_visitor pins the transaction to one organization for a visitor: until it ends, it works as cobranch_public,
-- which reads what is public there and writes nothing.
CREATE FUNCTION pin_visitor(org uuid) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    PERFORM set_config('cobranch.org_id', org::text, true);
    PERFORM set_config('role', 'cobranch_public', true);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- pin_visitor_of pins the transaction for a visitor to the organization that owns the row with row_id of tbl, a table
-- with columns id and org_id, as pin_organization_of does for a member. A row that isn't there pins no organization,
-- so the transaction finds nothing.
CREATE FUNCTION pin_visitor_of(tbl regclass, row_id uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    org uuid;
BEGIN
    EXECUTE format('SELECT org_id FROM %s WHERE id = $1', tbl) INTO org USING row_id;
    PERFORM pin_visitor(coalesce(org, '00000000-0000-0000-0000-000000000000'));
END
$$;
-- +goose StatementEnd

-- organizations.public: the installation allows public access, Anonymous holds Visitor at the organization, and it
-- isn't being deleted. repositories.public: its organization is public and Anonymous holds Public reader on it, so a
-- private organization's repositories are private whatever they were granted.
ALTER TABLE organizations ADD COLUMN public boolean NOT NULL DEFAULT false;
ALTER TABLE repositories ADD COLUMN public boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
-- anonymous_holds is whether Anonymous holds role at scope scope_id: a grant to the public.
CREATE FUNCTION anonymous_holds(role uuid, scope text, scope_id uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (SELECT FROM grants g WHERE g.principal_id = '00000000-0000-7000-8000-000000000001'
        AND g.role_id = anonymous_holds.role AND g.scope = anonymous_holds.scope AND g.scope_id = anonymous_holds.scope_id)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- organization_public is whether organization org, being deleted since deleting_at if at all, is public.
CREATE FUNCTION organization_public(org uuid, deleting_at timestamptz) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT deleting_at IS NULL
        AND coalesce((SELECT s.public_access = 'allowed' FROM installation_settings s), false)
        AND anonymous_holds('00000000-0000-7000-8000-000000000205', 'organization', org)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- repository_public is whether repository repo, of organization org, is public.
CREATE FUNCTION repository_public(repo uuid, org uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT coalesce((SELECT o.public FROM organizations o WHERE o.id = org), false)
        AND anonymous_holds('00000000-0000-7000-8000-000000000310', 'repository', repo)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- keep_organization_public sets a written organization's public to what its grants and the installation make it,
-- whatever the write asked for.
CREATE FUNCTION keep_organization_public() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.public := organization_public(NEW.id, NEW.deleting_at);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- keep_repository_public sets a written repository's public to what its grants and its organization make it,
-- whatever the write asked for.
CREATE FUNCTION keep_repository_public() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.public := repository_public(NEW.id, NEW.org_id);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER keep_public BEFORE INSERT OR UPDATE OF public, deleting_at ON organizations
    FOR EACH ROW EXECUTE FUNCTION keep_organization_public();
CREATE TRIGGER keep_public BEFORE INSERT OR UPDATE OF public, org_id ON repositories
    FOR EACH ROW EXECUTE FUNCTION keep_repository_public();

-- +goose StatementBegin
-- refresh_public brings organization org's public, and its repositories', up to date with their grants and the
-- installation; NULL brings every organization's. It runs as the role that owns the tables, so a grant written in a
-- transaction pinned to one organization still updates the rows it makes public or private, which that
-- organization's policies might hide; it writes nothing but the two columns, and only those that changed.
CREATE FUNCTION refresh_public(org uuid) RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    UPDATE organizations o SET public = organization_public(o.id, o.deleting_at)
    WHERE (org IS NULL OR o.id = org) AND o.public IS DISTINCT FROM organization_public(o.id, o.deleting_at);
    UPDATE repositories r SET public = repository_public(r.id, r.org_id)
    WHERE (org IS NULL OR r.org_id = org) AND r.public IS DISTINCT FROM repository_public(r.id, r.org_id);
END
$$;
-- +goose StatementEnd
-- Only the triggers below call it, running as the owner too.
REVOKE ALL ON FUNCTION refresh_public(uuid) FROM PUBLIC;

-- +goose StatementBegin
-- refresh_public_of_grant refreshes what a grant to Anonymous that was written or removed makes public: the
-- organization it names, or a repository's.
CREATE FUNCTION refresh_public_of_grant() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
DECLARE
    g grants;
BEGIN
    FOREACH g IN ARRAY ARRAY[OLD, NEW] LOOP
        CONTINUE WHEN g IS NULL OR g.principal_id <> '00000000-0000-7000-8000-000000000001';
        IF g.scope = 'organization' THEN
            PERFORM refresh_public(g.scope_id);
        ELSIF g.scope = 'repository' THEN
            PERFORM refresh_public(r.org_id) FROM repositories r WHERE r.id = g.scope_id;
        END IF;
    END LOOP;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- refresh_public_of_organization refreshes an organization's repositories once it turned public or private.
CREATE FUNCTION refresh_public_of_organization() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    PERFORM refresh_public(NEW.id);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- refresh_public_of_installation refreshes every organization once the installation allows or forbids public access.
CREATE FUNCTION refresh_public_of_installation() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    PERFORM refresh_public(NULL);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER refresh_public AFTER INSERT OR UPDATE OR DELETE ON grants
    FOR EACH ROW EXECUTE FUNCTION refresh_public_of_grant();
CREATE TRIGGER refresh_public AFTER UPDATE ON organizations
    FOR EACH ROW WHEN (OLD.public IS DISTINCT FROM NEW.public) EXECUTE FUNCTION refresh_public_of_organization();
CREATE TRIGGER refresh_public AFTER INSERT OR UPDATE OF public_access ON installation_settings
    FOR EACH ROW EXECUTE FUNCTION refresh_public_of_installation();

-- The grants already written.
SELECT refresh_public(NULL);

-- +goose StatementBegin
-- open_to_visitors lets cobranch_public read tbl, through policy public: the rows for which visible holds. Its default
-- is the rows of the pinned organization's public repositories, for a table with columns org_id and repo_id; a table
-- whose rows are another's gives its own, such as through the parent row, whose own policy then holds the parent to
-- what a visitor reads. A table without row-level security gets it here, with policy members, which lets
-- cobranch_tenant reach every row as it did: such a table's rows belong to a parent that the queries reach them
-- through.
CREATE FUNCTION open_to_visitors(tbl regclass, visible text DEFAULT NULL) RETURNS void LANGUAGE plpgsql AS $$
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
-- close_to_visitors keeps tbl from cobranch_public: no privilege on it, so a visitor's query that reaches for it
-- fails, and a policy public that admits nothing, which says so to whoever reads the table's policies.
CREATE FUNCTION close_to_visitors(tbl regclass) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    EXECUTE format('REVOKE ALL ON %s FROM cobranch_public', tbl);
    EXECUTE format('CREATE POLICY public ON %s FOR SELECT TO cobranch_public USING (false)', tbl);
END
$$;
-- +goose StatementEnd

-- The organization, while it is public, and its public repositories: their names, slugs and what they hold.
CREATE POLICY public ON organizations FOR SELECT TO cobranch_public USING (id = (SELECT current_org()) AND public);
GRANT SELECT ON organizations TO cobranch_public;
SELECT open_to_visitors('repositories', 'org_id = (SELECT current_org()) AND public');
SELECT open_to_visitors('organization_slugs', 'org_id = (SELECT current_org()) AND org_id IN (SELECT id FROM organizations WHERE public)');
SELECT open_to_visitors('repository_slugs');
-- Code: refs, packs, pushes, commits, branches, annotations, merge requirements and the settings files read from them.
SELECT open_to_visitors('refs');
SELECT open_to_visitors('packs');
SELECT open_to_visitors('pushes');
SELECT open_to_visitors('commits');
SELECT open_to_visitors('branches');
SELECT open_to_visitors('annotations');
SELECT open_to_visitors('merge_requirements');
SELECT open_to_visitors('settings_files');
SELECT open_to_visitors('reviews');
-- Jobs, their runs and the runs' steps.
SELECT open_to_visitors('jobs');
SELECT open_to_visitors('job_runs');
SELECT open_to_visitors('job_run_steps', 'run_id IN (SELECT id FROM job_runs)');
-- Delivery: targets, environments and their objects, deliveries; never their rendered manifests.
SELECT open_to_visitors('delivery_targets');
SELECT open_to_visitors('environments');
SELECT open_to_visitors('environment_objects', 'environment_id IN (SELECT id FROM environments)');
SELECT open_to_visitors('deliveries');
-- Issues attached to a public repository, their labels and the branches they are linked to: never one attached to a
-- private repository or to none.
SELECT open_to_visitors('issues');
SELECT open_to_visitors('issue_labels', 'issue_id IN (SELECT id FROM issues)');
SELECT open_to_visitors('labels', 'org_id = (SELECT current_org()) AND id IN (SELECT label_id FROM issue_labels)');
SELECT open_to_visitors('branch_issues', 'org_id = (SELECT current_org()) AND branch_id IN (SELECT id FROM branches) AND issue_id IN (SELECT id FROM issues)');
-- Chats on branches, reviews and issues a visitor reads, and their messages: never a private conversation's.
SELECT open_to_visitors('chat_threads', 'org_id = (SELECT current_org()) AND conversation_id IS NULL
    AND (branch_id IN (SELECT id FROM branches) OR issue_id IN (SELECT id FROM issues))');
SELECT open_to_visitors('chat_messages', 'org_id = (SELECT current_org()) AND thread_id IN (SELECT id FROM chat_threads)');
-- Artifacts of a public repository whose owner made them public, and their versions.
SELECT open_to_visitors('artifacts', 'org_id = (SELECT current_org()) AND repo_id IN (SELECT id FROM repositories WHERE public)
    AND public_access = ''view''');
SELECT open_to_visitors('artifact_versions', 'artifact_id IN (SELECT id FROM artifacts)');
-- The activity of the issues a visitor reads, and the events of the chats they read, which a chat's live updates
-- follow: never the organization's own activity.
SELECT open_to_visitors('events', 'org_id = (SELECT current_org()) AND (
    (kind LIKE ''issue.%'' AND subject_id IN (SELECT id FROM issues))
    OR (kind LIKE ''chat.%'' AND (subject_id IN (SELECT id FROM branches) OR subject_id IN (SELECT id FROM issues))))');

-- +goose StatementBegin
-- member_of_current_org answers whether principal is a member of the pinned organization, for policy public on
-- principals: a visitor reads no membership.
CREATE FUNCTION member_of_current_org(principal uuid) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
    SELECT EXISTS (SELECT 1 FROM memberships WHERE org_id = current_org() AND user_id = principal)
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION member_of_current_org(uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION member_of_current_org(uuid) TO cobranch_public;

-- Who acted, by name, while the organization is public: its members, its jobs, targets and agents, and Cobranch's own
-- principals; never another organization's people, nor an API key or a mirror.
SELECT open_to_visitors('principals', '(SELECT public FROM organizations WHERE id = (SELECT current_org()))
    AND (kind IN (''anonymous'', ''installation'', ''automation'')
        OR (kind = ''user'' AND member_of_current_org(id))
        OR (org_id = (SELECT current_org()) AND kind IN (''job'', ''target'', ''agent'')))');

-- What is public, which is no secret: the grants to Anonymous at the organization while it is public and at its public
-- repositories, and the roles they hold, so that a visitor's read of an organization or a repository says it is public
-- as a member's does. Never a grant to anyone else, nor any other role.
SELECT open_to_visitors('grants', 'principal_id = ''00000000-0000-7000-8000-000000000001''
    AND ((scope = ''organization'' AND scope_id IN (SELECT id FROM organizations WHERE public))
        OR (scope = ''repository'' AND scope_id IN (SELECT id FROM repositories WHERE public)))');
SELECT open_to_visitors('roles', '(org_id IS NULL OR org_id = (SELECT current_org())) AND id IN (SELECT role_id FROM grants)');

-- Never a visitor's: who else has access, credentials and sessions, secrets, agents and their work, models, spend, limits,
-- settings, mirrors, publication checks, the audit trail, private conversations, a person's own records,
-- rendered manifests, the queues' and counters' bookkeeping, and the object store's blobs, which the servers read
-- for everyone alike.
SELECT close_to_visitors('memberships');
SELECT close_to_visitors('invitations');
SELECT close_to_visitors('join_requests');
SELECT close_to_visitors('principal_emails');
SELECT close_to_visitors('identities');
SELECT close_to_visitors('identity_providers');
SELECT close_to_visitors('credentials');
SELECT close_to_visitors('sessions');
SELECT close_to_visitors('sign_in_flows');
SELECT close_to_visitors('run_tokens');
SELECT close_to_visitors('delivery_tokens');
SELECT close_to_visitors('agent_task_tokens');
SELECT close_to_visitors('secrets');
SELECT close_to_visitors('agents');
SELECT close_to_visitors('agent_tasks');
SELECT close_to_visitors('agent_task_entries');
SELECT close_to_visitors('agent_task_pods');
SELECT close_to_visitors('task_kinds');
SELECT close_to_visitors('task_numbers');
SELECT close_to_visitors('task_spend');
SELECT close_to_visitors('model_providers');
SELECT close_to_visitors('models');
SELECT close_to_visitors('organization_limits');
SELECT close_to_visitors('installation_settings');
SELECT close_to_visitors('review_settings');
SELECT close_to_visitors('mirrors');
SELECT close_to_visitors('mirror_syncs');
SELECT close_to_visitors('github_installations');
SELECT close_to_visitors('publication_checks');
SELECT close_to_visitors('publication_findings');
SELECT close_to_visitors('audit_log');
SELECT close_to_visitors('conversations');
SELECT close_to_visitors('preferences');
SELECT close_to_visitors('viewed_files');
SELECT close_to_visitors('delivery_renders');
SELECT close_to_visitors('delivery_numbers');
SELECT close_to_visitors('run_numbers');
SELECT close_to_visitors('issue_numbers');
SELECT close_to_visitors('schedule_slots');
SELECT close_to_visitors('blobs');

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    p record;
BEGIN
    FOR p IN SELECT tablename FROM pg_policies WHERE schemaname = 'public' AND policyname = 'public' LOOP
        EXECUTE format('DROP POLICY public ON %I', p.tablename);
    END LOOP;
    FOR p IN SELECT tablename FROM pg_policies WHERE schemaname = 'public' AND policyname = 'members' LOOP
        EXECUTE format('DROP POLICY members ON %I', p.tablename);
        EXECUTE format('ALTER TABLE %I DISABLE ROW LEVEL SECURITY', p.tablename);
    END LOOP;
END
$$;
-- +goose StatementEnd
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM cobranch_public;
REVOKE USAGE ON SCHEMA public FROM cobranch_public;
DROP FUNCTION member_of_current_org(uuid);
DROP FUNCTION close_to_visitors(regclass);
DROP FUNCTION open_to_visitors(regclass, text);
DROP TRIGGER refresh_public ON installation_settings;
DROP TRIGGER refresh_public ON organizations;
DROP TRIGGER refresh_public ON grants;
DROP TRIGGER keep_public ON repositories;
DROP TRIGGER keep_public ON organizations;
DROP FUNCTION refresh_public_of_installation();
DROP FUNCTION refresh_public_of_organization();
DROP FUNCTION refresh_public_of_grant();
DROP FUNCTION refresh_public(uuid);
DROP FUNCTION keep_repository_public();
DROP FUNCTION keep_organization_public();
DROP FUNCTION repository_public(uuid, uuid);
DROP FUNCTION organization_public(uuid, timestamptz);
DROP FUNCTION anonymous_holds(uuid, text, uuid);
ALTER TABLE repositories DROP COLUMN public;
ALTER TABLE organizations DROP COLUMN public;
DROP FUNCTION pin_visitor_of(regclass, uuid);
DROP FUNCTION pin_visitor(uuid);
-- The role stays: it is the server's, and another database's Cobranch may use it.
