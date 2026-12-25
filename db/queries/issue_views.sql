-- name: InsertIssueView :exec
INSERT INTO issue_views (id, org_id, owner_id, shared, name, definition, created_at, updated_at)
VALUES (@id, @org_id, @owner_id, @shared, @name, @definition, @created_at, @created_at);

-- IssueViewByID finds one of an organization's saved views, with its owner's name, and whether the viewer pinned it.
-- name: IssueViewByID :one
SELECT sqlc.embed(v), p.display_name AS owner_name, p.username AS owner_username, p.kind AS owner_kind,
       EXISTS (SELECT 1 FROM issue_view_pins pin WHERE pin.view_id = v.id AND pin.principal_id = @viewer_id) AS pinned
FROM issue_views v LEFT JOIN principals p ON p.id = v.owner_id
WHERE v.org_id = @org_id AND v.id = @id;

-- ListIssueViews lists the saved views of an organization that the viewer reads: the shared ones and the viewer's own
-- personal ones, by name. Each comes with its owner's name, and whether the viewer pinned it.
-- name: ListIssueViews :many
SELECT sqlc.embed(v), p.display_name AS owner_name, p.username AS owner_username, p.kind AS owner_kind,
       EXISTS (SELECT 1 FROM issue_view_pins pin WHERE pin.view_id = v.id AND pin.principal_id = @viewer_id) AS pinned
FROM issue_views v LEFT JOIN principals p ON p.id = v.owner_id
WHERE v.org_id = @org_id AND (v.shared OR v.owner_id = @viewer_id)
ORDER BY lower(v.name), v.id;

-- CountIssueViews counts the views an organization's principal owns there.
-- name: CountIssueViews :one
SELECT count(*)::integer FROM issue_views WHERE org_id = @org_id AND owner_id = @owner_id;

-- UpdateIssueView writes a view's name, sharing and definition over the version it was read at: no row when it is at
-- another now.
-- name: UpdateIssueView :one
UPDATE issue_views SET name = @name, shared = @shared, definition = @definition, updated_at = now()
WHERE id = @id AND version = @version
RETURNING version, updated_at;

-- DeleteIssueView deletes a view at the version it was read at, with its pins: no row when it is at another now.
-- name: DeleteIssueView :execrows
DELETE FROM issue_views WHERE id = @id AND version = @version;

-- UnpinOthers takes a view off everyone's pins but its owner's: a view that becomes personal is its owner's alone.
-- name: UnpinOthers :exec
DELETE FROM issue_view_pins WHERE view_id = @view_id AND principal_id IS DISTINCT FROM sqlc.narg(owner_id)::uuid;

-- PinIssueView pins a view for a principal. Pinning it again changes nothing.
-- name: PinIssueView :exec
INSERT INTO issue_view_pins (principal_id, view_id, org_id) VALUES (@principal_id, @view_id, @org_id)
ON CONFLICT (principal_id, view_id) DO NOTHING;

-- UnpinIssueView takes a view off a principal's pins.
-- name: UnpinIssueView :exec
DELETE FROM issue_view_pins WHERE principal_id = @principal_id AND view_id = @view_id;
