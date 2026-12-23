-- An organization's reviewers: any number of them, each one of its own agents, the pushes it reviews, picked by
-- repository, branch and path patterns and anti-patterns, and instructions of its own for those reviews
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "In the organization").
-- org.manage adds, changes and removes them. A repository's own reviewers live in its main /cobranch.yaml.
-- +goose Up

-- A reviewer of the organization's: its agent, one of the organization's own, whose deletion deletes the reviewer;
-- whether that agent's approval is required wherever the reviewer reviews; the lists of patterns of repositories'
-- slugs, branches' names and paths it reviews, a pattern that starts with ! excluding; the instructions it adds to
-- its agent's own; the paths, or their patterns, of main's files it reads as instructions; and the most changed lines a
-- review reads. Its version is its ETag.
CREATE TABLE org_reviewers (
    id uuid PRIMARY KEY,
    org_id uuid NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    agent_id uuid NOT NULL REFERENCES agents (principal_id) ON DELETE CASCADE,
    required boolean NOT NULL DEFAULT false,
    repositories text[] NOT NULL DEFAULT '{**}' CHECK (cardinality(repositories) BETWEEN 1 AND 100),
    branches text[] NOT NULL DEFAULT '{**}' CHECK (cardinality(branches) BETWEEN 1 AND 100),
    paths text[] NOT NULL DEFAULT '{**}' CHECK (cardinality(paths) BETWEEN 1 AND 100),
    instructions text NOT NULL DEFAULT '' CHECK (char_length(instructions) <= 20000),
    include text[] NOT NULL DEFAULT '{}' CHECK (cardinality(include) <= 20),
    max_diff_lines integer NOT NULL DEFAULT 5000 CHECK (max_diff_lines BETWEEN 1 AND 20000),
    version bigint NOT NULL DEFAULT 1,
    created_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES principals (id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX org_reviewers_organization ON org_reviewers (org_id, created_at, id);
CREATE INDEX org_reviewers_agent ON org_reviewers (agent_id);
CREATE TRIGGER bump_version BEFORE UPDATE ON org_reviewers FOR EACH ROW EXECUTE FUNCTION bump_version();
CREATE TRIGGER audit AFTER INSERT OR UPDATE OR DELETE ON org_reviewers FOR EACH ROW EXECUTE FUNCTION audit();
CREATE TRIGGER notify_changes AFTER INSERT OR UPDATE OR DELETE ON org_reviewers
    FOR EACH ROW EXECUTE FUNCTION notify_changes('org_id');

SELECT isolate_organization('org_reviewers');
SELECT close_to_visitors('org_reviewers');

-- +goose Down
-- Rolling back forgets every organization's reviewers; their agents stay.
DROP TABLE org_reviewers;
