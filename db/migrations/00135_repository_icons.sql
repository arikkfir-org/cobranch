-- Repository icons: a repository's icon is the first image its root README on main shows from the repository itself
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repository-icons.mdx). The Git servers
-- work it out again whenever main's head moves past the commit they last looked at.
-- +goose Up

-- What the Git servers last found for a repository: the commit of main it looked at (sha), and the path of the
-- icon there, '' when that commit's README shows no image of the repository's own. Rows are Cobranch's own findings,
-- not data people manage, so they aren't audited.
CREATE TABLE repository_icons (
    repo_id uuid PRIMARY KEY REFERENCES repositories (id) ON DELETE CASCADE,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    sha text NOT NULL,
    path text NOT NULL
);
-- A new icon shows in the organization's lists, which follow their changes. An update that finds the same icon at a
-- later commit notifies too: the icon's address names the commit, and the image there may have changed. An update
-- that still finds none changes nothing they show.
CREATE TRIGGER notify_changes AFTER INSERT OR DELETE ON repository_icons
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id', 'repo_id');
CREATE TRIGGER notify_icon_changes AFTER UPDATE ON repository_icons
    FOR EACH ROW WHEN (OLD.path IS DISTINCT FROM NEW.path OR (NEW.path <> '' AND OLD.sha IS DISTINCT FROM NEW.sha))
    EXECUTE FUNCTION notify_changes('org_id', 'repo_id');

SELECT isolate_organization('repository_icons');
SELECT open_to_visitors('repository_icons');

-- +goose Down
DROP TABLE repository_icons;
