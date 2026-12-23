-- Mentions: an @username in what someone writes in an organization names one of its members or agents
-- (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mentions.mdx). A member's request finds
-- them as a visitor's does, through member_of_current_org, since a visitor reads no membership; the function answers
-- only for the pinned organization, whose memberships a member's transaction reads already.
-- +goose Up
GRANT EXECUTE ON FUNCTION member_of_current_org(uuid) TO cobranch_tenant;

-- +goose Down
REVOKE EXECUTE ON FUNCTION member_of_current_org(uuid) FROM cobranch_tenant;
