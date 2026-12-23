-- Repository icons from the README's text: a repository's icon is one of the Console's icons, which its organization's
-- default model picks from what main's README says
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repository-icons.mdx). It replaces the
-- first image the README showed (00135_repository_icons.sql). The Git servers work every icon out again, so the old
-- rows go.
-- +goose Up
DROP TABLE repository_icons;

-- What the Git servers last found for a repository: the commit of main they looked at (sha); the README there, by its
-- blob's ID, '' for none; the icon, by its name in the Console, '' for the folder; and the model that picked it, as
-- provider/model, '' when no model was asked. failed_at is when asking the model last failed: the repository waits an
-- hour before it is asked again. Rows are Cobranch's own findings, not data people manage, so they aren't audited.
CREATE TABLE repository_icons (
    repo_id uuid PRIMARY KEY REFERENCES repositories (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    sha text NOT NULL,
    readme text NOT NULL,
    icon text NOT NULL,
    picked_by text NOT NULL,
    failed_at timestamptz
);
-- A new icon shows in the organization's lists, which follow their changes. An update that keeps the icon changes
-- nothing they show.
CREATE TRIGGER notify_changes AFTER INSERT OR DELETE ON repository_icons
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');
CREATE TRIGGER notify_icon_changes AFTER UPDATE ON repository_icons
    FOR EACH ROW WHEN (OLD.icon IS DISTINCT FROM NEW.icon)
    EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

SELECT isolate_organization('repository_icons');
SELECT open_to_visitors('repository_icons');

-- What each call of an organization's default model that picked a repository's icon read, wrote and cost, at the
-- catalog's prices: Settings · Spend counts it under that model, beside its tasks' calls. repo_id is the repository it
-- picked for, null once that repository is gone.
CREATE TABLE icon_spend (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    repo_id uuid REFERENCES repositories (id) ON DELETE SET NULL,
    provider text NOT NULL,
    model text NOT NULL,
    input_tokens bigint NOT NULL CHECK (input_tokens >= 0),
    output_tokens bigint NOT NULL CHECK (output_tokens >= 0),
    cache_read_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_read_tokens >= 0),
    cache_write_tokens bigint NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
    cost bigint NOT NULL CHECK (cost >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (cache_read_tokens + cache_write_tokens <= input_tokens)
);
CREATE INDEX icon_spend_org ON icon_spend (org_id, created_at);

-- A pick's spend wakes the organization's open Overview, as a task's does.
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON icon_spend
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('icon_spend');
SELECT close_to_visitors('icon_spend');

-- +goose Down
DROP TABLE icon_spend;
DROP TABLE repository_icons;
CREATE TABLE repository_icons (
    repo_id uuid PRIMARY KEY REFERENCES repositories (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    sha text NOT NULL,
    path text NOT NULL
);
CREATE TRIGGER notify_changes AFTER INSERT OR DELETE ON repository_icons
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');
CREATE TRIGGER notify_icon_changes AFTER UPDATE ON repository_icons
    FOR EACH ROW WHEN (OLD.path IS DISTINCT FROM NEW.path OR (NEW.path <> '' AND OLD.sha IS DISTINCT FROM NEW.sha))
    EXECUTE FUNCTION notify_changes('org_id', 'repo_id');
SELECT isolate_organization('repository_icons');
SELECT open_to_visitors('repository_icons');
