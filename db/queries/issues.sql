-- NextIssueNumber counts on the organization's issues: the number its next one takes, never one it gave before. Its
-- row stays locked until the transaction ends, so issues created at once take numbers one after another.
-- name: NextIssueNumber :one
INSERT INTO issue_numbers (org_id, last) VALUES ($1, 1)
ON CONFLICT (org_id) DO UPDATE SET last = issue_numbers.last + 1
RETURNING last;

-- AdvanceIssueNumber counts the organization's issues on to number at least, so its next issue takes a number after it.
-- Its row stays locked until the transaction ends, as NextIssueNumber's does.
-- name: AdvanceIssueNumber :exec
INSERT INTO issue_numbers (org_id, last) VALUES (@org_id, @number)
ON CONFLICT (org_id) DO UPDATE SET last = greatest(issue_numbers.last, excluded.last);

-- name: InsertIssue :exec
INSERT INTO issues (id, org_id, number, kind, epic_id, title, description, status, priority, estimate, assignee_id, repo_id, created_by, created_at, updated_at, closed_at)
VALUES (@id, @org_id, @number, @kind, sqlc.narg(epic_id), @title, @description, @status, @priority, sqlc.narg(estimate), sqlc.narg(assignee_id),
        sqlc.narg(repo_id), sqlc.narg(created_by), @created_at, @updated_at, sqlc.narg(closed_at));

-- IssueByNumber finds one of an organization's issues, with its organization's slug and issue key, the names of who it
-- is assigned to, who created it and the repository it is about, and its labels by name and the branches linked to it,
-- each with its stage, the live ones first and the one linked last before the others. It lists the open issues that block it, each with the repository it is about, null for none.
-- It names the epic the issue is in. For an epic, it tallies the issues in it that aren't Canceled or Duplicate, by the
-- repository they are about, null for none: how many they are, and how many of them are Delivered.
-- name: IssueByNumber :one
SELECT sqlc.embed(i), o.slug AS org_slug, o.issue_key, a.display_name AS assignee_name, a.username AS assignee_username, a.kind AS assignee_kind,
       c.display_name AS creator_name, c.username AS creator_username, r.slug AS repo_slug, r.name AS repo_name,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) ORDER BY lower(l.name), l.id), '[]')
        FROM issue_labels il JOIN labels l ON l.id = il.label_id WHERE il.issue_id = i.id)::jsonb AS labels,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('repo', b.repo_id, 'slug', br.slug, 'name', b.name, 'deleted', b.archived_at IS NOT NULL, 'stage', b.stage)
                                  ORDER BY b.archived_at IS NOT NULL, bl.linked_at DESC, b.name, b.id), '[]')
        FROM branch_issues bl JOIN branches b ON b.id = bl.branch_id JOIN repositories br ON br.id = b.repo_id
        WHERE bl.issue_id = i.id AND NOT bl.unlinked)::jsonb AS branches,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', b.id, 'number', b.number, 'repo', b.repo_id) ORDER BY b.number), '[]')
        FROM issue_relations ir JOIN issues b ON b.id = ir.from_issue_id
        WHERE ir.to_issue_id = i.id AND ir.kind = 'blocks' AND b.closed_at IS NULL)::jsonb AS blockers,
       e.number AS epic_number, e.title AS epic_title, e.status AS epic_status, e.repo_id AS epic_repo_id,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('repo', t.repo_id, 'issues', t.issue_count, 'delivered', t.delivered_count)), '[]')
        FROM (SELECT t.repo_id, count(*) AS issue_count, count(*) FILTER (WHERE t.status = 'delivered') AS delivered_count
              FROM issues t WHERE t.epic_id = i.id AND t.status NOT IN ('canceled', 'duplicate') GROUP BY t.repo_id) t)::jsonb AS tallies
FROM issues i
    JOIN organizations o ON o.id = i.org_id
    LEFT JOIN principals a ON a.id = i.assignee_id
    LEFT JOIN principals c ON c.id = i.created_by
    LEFT JOIN repositories r ON r.id = i.repo_id
    LEFT JOIN issues e ON e.id = i.epic_id
WHERE i.org_id = $1 AND i.number = $2;

-- ListIssues lists a page of an organization's issues that a filter matches, as IssueByNumber answers each. Each one
-- comes with the groups it is listed under, ordered by the groups' ranks, then by up to three sort keys, then newest
-- first. An issue with several labels comes once for each of its label groups. The filter is data for issue_matches.
-- The viewer reads the repositories in readable_repo_ids, which the filter, the groups and the sort keys go by. With
-- issue_scope_ids, repositories and single issues, only those issues and the ones attached to those repositories come, and
-- a condition on relations counts only the others of them. An issue's epic counts for the filter, the groups and the sort as those do. Epics come only
-- with epics_listed. With repo_id, only the issues about that one come. With a group value, only the issues listed under
-- that group come.
-- name: ListIssues :many
SELECT sqlc.embed(i), o.slug AS org_slug, o.issue_key, a.display_name AS assignee_name, a.username AS assignee_username, a.kind AS assignee_kind,
       c.display_name AS creator_name, c.username AS creator_username, r.slug AS repo_slug, r.name AS repo_name,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', l.id, 'name', l.name, 'color', l.color) ORDER BY lower(l.name), l.id), '[]')
        FROM issue_labels il JOIN labels l ON l.id = il.label_id WHERE il.issue_id = i.id)::jsonb AS labels,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('repo', b.repo_id, 'slug', br.slug, 'name', b.name, 'deleted', b.archived_at IS NOT NULL, 'stage', b.stage)
                                  ORDER BY b.archived_at IS NOT NULL, bl.linked_at DESC, b.name, b.id), '[]')
        FROM branch_issues bl JOIN branches b ON b.id = bl.branch_id JOIN repositories br ON br.id = b.repo_id
        WHERE bl.issue_id = i.id AND NOT bl.unlinked)::jsonb AS branches,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('id', b.id, 'number', b.number, 'repo', b.repo_id) ORDER BY b.number), '[]')
        FROM issue_relations ir JOIN issues b ON b.id = ir.from_issue_id
        WHERE ir.to_issue_id = i.id AND ir.kind = 'blocks' AND b.closed_at IS NULL)::jsonb AS blockers,
       e.number AS epic_number, e.title AS epic_title, e.status AS epic_status, e.repo_id AS epic_repo_id,
       (SELECT coalesce(jsonb_agg(jsonb_build_object('repo', t.repo_id, 'issues', t.issue_count, 'delivered', t.delivered_count)), '[]')
        FROM (SELECT t.repo_id, count(*) AS issue_count, count(*) FILTER (WHERE t.status = 'delivered') AS delivered_count
              FROM issues t WHERE t.epic_id = i.id AND t.status NOT IN ('canceled', 'duplicate') GROUP BY t.repo_id) t)::jsonb AS tallies,
       g1.value::text AS group_value_1, g2.value::text AS group_value_2
FROM issues i
    JOIN organizations o ON o.id = i.org_id
    LEFT JOIN principals a ON a.id = i.assignee_id
    LEFT JOIN principals c ON c.id = i.created_by
    LEFT JOIN repositories r ON r.id = i.repo_id
    LEFT JOIN issues e ON e.id = i.epic_id
    LEFT JOIN epic_orders eo ON @ordered_by_hand::boolean AND eo.epic_id = i.epic_id
    CROSS JOIN LATERAL issue_groups(i, @group_by_1::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) AS g1 (value, rank)
    CROSS JOIN LATERAL issue_groups(i, @group_by_2::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) AS g2 (value, rank)
WHERE i.org_id = @org_id
  AND (@epics_listed::boolean OR i.kind = 'issue')
  AND (sqlc.narg(issue_scope_ids)::uuid[] IS NULL OR i.repo_id = ANY (sqlc.narg(issue_scope_ids)::uuid[]) OR i.id = ANY (sqlc.narg(issue_scope_ids)::uuid[]))
  AND (sqlc.narg(repo_id)::uuid IS NULL OR i.repo_id = sqlc.narg(repo_id)::uuid)
  AND (sqlc.narg(epic_id)::uuid IS NULL OR i.epic_id = sqlc.narg(epic_id)::uuid)
  AND issue_matches(i, @filter::jsonb, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[])
  AND (sqlc.narg(group_1)::text IS NULL OR g1.value = sqlc.narg(group_1)::text)
  AND (sqlc.narg(group_2)::text IS NULL OR g2.value = sqlc.narg(group_2)::text)
ORDER BY g1.rank NULLS LAST, g1.value, g2.rank NULLS LAST, g2.value,
    CASE WHEN @descending_1::boolean THEN issue_sort_key(i, @sort_1::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END DESC NULLS LAST,
    CASE WHEN NOT @descending_1::boolean THEN issue_sort_key(i, @sort_1::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END ASC NULLS LAST,
    CASE WHEN @descending_2::boolean THEN issue_sort_key(i, @sort_2::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END DESC NULLS LAST,
    CASE WHEN NOT @descending_2::boolean THEN issue_sort_key(i, @sort_2::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END ASC NULLS LAST,
    CASE WHEN @descending_3::boolean THEN issue_sort_key(i, @sort_3::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END DESC NULLS LAST,
    CASE WHEN NOT @descending_3::boolean THEN issue_sort_key(i, @sort_3::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) END ASC NULLS LAST,
    array_position(eo.issue_ids, i.id) NULLS LAST, CASE WHEN @ordered_by_hand::boolean THEN i.number END,
    i.number DESC
LIMIT @lim::integer OFFSET @skip::integer;

-- IssueGroups counts the issues that ListIssues' filters match, but its group values, in the groups ListIssues lists
-- them under: every issue (level 0), each group of the first grouping (level 1), and each group of the second within
-- it (level 2). A count counts each issue once, though it may fall in several label groups. Each group comes with its
-- rank and what it names, ordered as ListIssues orders them, each group of the first grouping before its own. Only
-- groups that hold issues come.
-- name: IssueGroups :many
SELECT (CASE GROUPING(g1.value, g2.value) WHEN 3 THEN 0 WHEN 1 THEN 1 ELSE 2 END)::integer AS level,
       coalesce(g1.value, '')::text AS value_1, coalesce(g2.value, '')::text AS value_2, count(DISTINCT i.id)::integer AS issue_count,
       issue_group_info(@group_by_1::text, g1.value, @org_id) AS info_1, issue_group_info(@group_by_2::text, g2.value, @org_id) AS info_2
FROM issues i
    CROSS JOIN LATERAL issue_groups(i, @group_by_1::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) AS g1 (value, rank)
    CROSS JOIN LATERAL issue_groups(i, @group_by_2::text, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[]) AS g2 (value, rank)
WHERE i.org_id = @org_id
  AND (@epics_listed::boolean OR i.kind = 'issue')
  AND (sqlc.narg(issue_scope_ids)::uuid[] IS NULL OR i.repo_id = ANY (sqlc.narg(issue_scope_ids)::uuid[]) OR i.id = ANY (sqlc.narg(issue_scope_ids)::uuid[]))
  AND (sqlc.narg(repo_id)::uuid IS NULL OR i.repo_id = sqlc.narg(repo_id)::uuid)
  AND (sqlc.narg(epic_id)::uuid IS NULL OR i.epic_id = sqlc.narg(epic_id)::uuid)
  AND issue_matches(i, @filter::jsonb, @readable_repo_ids::uuid[], sqlc.narg(issue_scope_ids)::uuid[])
GROUP BY GROUPING SETS ((), (g1.value, g1.rank), (g1.value, g1.rank, g2.value, g2.rank))
ORDER BY g1.rank NULLS LAST, g1.value NULLS FIRST, GROUPING(g2.value) DESC, g2.rank NULLS LAST, g2.value;

-- TalliedIssues tallies those of issue_ids that are in epics and aren't Canceled or Duplicate, by epic and by the
-- repository they are about, null for none, as IssueByNumber tallies every issue of an epic.
-- name: TalliedIssues :many
SELECT epic_id::uuid AS epic_id, repo_id, count(*)::integer AS issue_count, count(*) FILTER (WHERE status = 'delivered')::integer AS delivered_count
FROM issues WHERE id = ANY (@issue_ids::uuid[]) AND epic_id IS NOT NULL AND status NOT IN ('canceled', 'duplicate')
GROUP BY epic_id, repo_id;

-- UpdateIssue writes an issue's fields over the version it was read at: no row when it is at another now.
-- name: UpdateIssue :one
UPDATE issues SET title = @title, description = @description, status = @status, status_origin = @status_origin, priority = @priority, estimate = sqlc.narg(estimate),
    assignee_id = sqlc.narg(assignee_id), repo_id = sqlc.narg(repo_id), epic_id = sqlc.narg(epic_id), closed_at = sqlc.narg(closed_at), updated_at = now()
WHERE id = @id AND version = @version
RETURNING version, updated_at;

-- DeleteIssue deletes an issue at the version it was read at: no row when it is at another now.
-- name: DeleteIssue :execrows
DELETE FROM issues WHERE id = @id AND version = @version;

-- DeleteIssueEvents deletes an issue's activity and its chat's events, which go with it.
-- name: DeleteIssueEvents :exec
DELETE FROM events WHERE subject_id = @issue_id AND (kind LIKE 'issue.%' OR kind LIKE 'chat.%');

-- IssueTasks finds the newest task each issue of issue_ids gave its assignee, an agent, on it, with its number, its
-- state and the repository it works in: issues without one have none.
-- name: IssueTasks :many
SELECT DISTINCT ON (i.id) i.id AS issue_id, t.number, t.state, t.repo_id
FROM issues i JOIN agent_tasks t ON t.issue_id = i.id AND t.agent_id = i.assignee_id
WHERE i.id = ANY (@issue_ids::uuid[])
ORDER BY i.id, t.created_at DESC, t.id DESC;

-- IssueEvents lists an issue's activity, oldest first, with the display names of those who acted and the apps they
-- acted through.
-- name: IssueEvents :many
SELECT e.id, e.kind, e.at, e.details, e.actor_id, p.display_name AS actor_name, p.username AS actor_username, e.client_id, e.client_name
FROM events e LEFT JOIN principals p ON p.id = e.actor_id
WHERE e.subject_id = @issue_id AND e.kind LIKE 'issue.%'
ORDER BY e.seq;

-- IssueTaskStarts lists the tasks an issue's assignments gave agents that have started, oldest first: each with its
-- number, its agent and the agent's display name, when it started, the repository it works in and its branch's name.
-- name: IssueTaskStarts :many
SELECT t.id, t.number, t.started_at::timestamptz AS started_at, t.agent_id, p.display_name AS agent_name, p.username AS agent_username, t.repo_id, b.name AS branch_name
FROM agent_tasks t
JOIN principals p ON p.id = t.agent_id
LEFT JOIN branches b ON b.id = t.branch_id
WHERE t.issue_id = @issue_id AND t.kind = 'issue' AND t.started_at IS NOT NULL
ORDER BY t.started_at, t.id;

-- IssueAssignee finds whom an organization's issue may be assigned to, by their principal, with their display name and
-- kind: one of its members, or one of its agents.
-- name: IssueAssignee :one
SELECT p.id, p.display_name, p.username, p.kind FROM principals p
WHERE p.id = @principal_id
  AND (EXISTS (SELECT 1 FROM memberships m WHERE m.org_id = @org_id AND m.user_id = p.id)
       OR EXISTS (SELECT 1 FROM agents ag WHERE ag.org_id = @org_id AND ag.principal_id = p.id));

-- OrganizationRepository finds one of an organization's repositories.
-- name: OrganizationRepository :one
SELECT id, slug, name FROM repositories WHERE org_id = $1 AND id = $2;

-- IssuesNumbered finds the issues, epics included, that a text of an organization cites by their keys: each of the
-- numbers that an issue has, with the organization's key.
-- name: IssuesNumbered :many
SELECT i.number::integer AS number, o.issue_key
FROM issues i
JOIN organizations o ON o.id = i.org_id
WHERE i.org_id = @org_id AND i.number = ANY (@numbers::integer[]);
