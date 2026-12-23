-- Remote mirrors: the exact, read-only copies a repository keeps of itself on other Git hosts, which Cobranch alone
-- pushes to (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx). A mirror is
-- data of its repository, a principal of its organization that holds Secret reader on its credential and nothing
-- else, and repo.mirrors.manage is what adds, changes and deletes one.
-- +goose Up

-- A mirror is a principal of its repository's organization, as a job and a target are. The kinds are 00029's, and
-- mirror.
ALTER TABLE principals DROP CONSTRAINT principals_kind_check;
ALTER TABLE principals ADD CONSTRAINT principals_kind_check
    CHECK (kind IN ('user', 'anonymous', 'agent', 'automation', 'installation', 'api_key', 'job', 'target', 'mirror'));
ALTER TABLE principals DROP CONSTRAINT principals_org_kind;
ALTER TABLE principals ADD CONSTRAINT principals_org_kind
    CHECK ((kind IN ('api_key', 'job', 'agent', 'target', 'mirror')) = (org_id IS NOT NULL));

-- A mirror of a repository: the remote it pushes to (url, which holds no credentials, over HTTPS or SSH as username),
-- the secret that holds its token or its private key, which its principal must hold secrets.read on to sync, the SSH
-- host key or the certificate authority it trusts the remote by, whether the remote is public, and what it does with
-- what others write there. wanted_generation counts the changes to the repository's refs since the mirror was added,
-- synced_generation those its last sync carried, and due_at is when its next sync may start, NULL while none is due.
-- sync and protection are what its last sync and its host's last inspection left, each with its reason. The pushes and
-- the mirror worker keep the generations and those, so only what people set is audited; each change bumps its
-- version, its ETag.
CREATE TABLE mirrors (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    principal_id uuid NOT NULL UNIQUE REFERENCES principals (id) ON DELETE CASCADE,
    url text NOT NULL,
    host text NOT NULL DEFAULT 'git' CHECK (host IN ('git')),
    username text NOT NULL,
    secret_id uuid REFERENCES secrets (id) ON DELETE SET NULL,
    ssh_host_key text,
    ca_certificate text,
    visibility text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'public')),
    on_drift text NOT NULL DEFAULT 'repair' CHECK (on_drift IN ('repair', 'pause')),
    state text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'paused')),
    wanted_generation bigint NOT NULL DEFAULT 1,
    synced_generation bigint NOT NULL DEFAULT 0,
    due_at timestamptz,
    sync text NOT NULL DEFAULT 'pending' CHECK (sync IN ('pending', 'syncing', 'in_sync', 'failed')),
    sync_reason text,
    synced_at timestamptz,
    protection text NOT NULL DEFAULT 'unverified' CHECK (protection IN ('enforced', 'unverified', 'broken')),
    protection_reason text,
    checked_at timestamptz,
    version bigint NOT NULL DEFAULT 1,
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (repo_id, url)
);
CREATE INDEX mirrors_due ON mirrors (due_at) WHERE due_at IS NOT NULL;
CREATE INDEX mirrors_secret ON mirrors (secret_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON mirrors FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR DELETE
    OR UPDATE OF url, username, secret_id, ssh_host_key, ca_certificate, visibility, on_drift, state ON mirrors
    FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON mirrors
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

-- +goose StatementBegin
-- delete_mirror_principal takes a mirror's principal, and the grants it holds, with the mirror, however it goes:
-- deleted, or with its repository.
CREATE FUNCTION delete_mirror_principal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM principals WHERE id = OLD.principal_id AND kind = 'mirror';
    RETURN NULL;
END
$$;
-- +goose StatementEnd
CREATE TRIGGER delete_principal AFTER DELETE ON mirrors FOR EACH ROW EXECUTE FUNCTION delete_mirror_principal();

-- repo.mirrors.manage joins the built-in roles that manage a repository: Owner and Maintainer. Appended, never set,
-- so other slices' additions stay.
UPDATE roles SET permissions = permissions || '{repo.mirrors.manage}'
WHERE id IN ('00000000-0000-7000-8000-000000000201', '00000000-0000-7000-8000-000000000303')
  AND NOT permissions @> '{repo.mirrors.manage}';

SELECT isolate_organization('mirrors');

-- +goose Down
-- Rolling back forgets every mirror, its principal and repo.mirrors.manage in every role; the remotes keep what they
-- hold.
DROP TABLE mirrors;
DROP FUNCTION delete_mirror_principal();
DELETE FROM principals WHERE kind = 'mirror';
UPDATE roles SET permissions = array_remove(permissions, 'repo.mirrors.manage');
ALTER TABLE principals DROP CONSTRAINT principals_org_kind;
ALTER TABLE principals ADD CONSTRAINT principals_org_kind
    CHECK ((kind IN ('api_key', 'job', 'agent', 'target')) = (org_id IS NOT NULL));
ALTER TABLE principals DROP CONSTRAINT principals_kind_check;
ALTER TABLE principals ADD CONSTRAINT principals_kind_check
    CHECK (kind IN ('user', 'anonymous', 'agent', 'automation', 'installation', 'api_key', 'job', 'target'));
