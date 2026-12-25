-- BranchDescription reads the description of the repository's live branch of a name, with its version and the
-- branch's head, which its relative links resolve at.
-- name: BranchDescription :one
SELECT description, description_version, head FROM branches WHERE repo_id = @repo_id AND name = @name AND archived_at IS NULL;

-- ArchivedBranchDescription reads the description of one of the repository's archived branches by its ID, as
-- BranchDescription reads a live one's.
-- name: ArchivedBranchDescription :one
SELECT description, description_version, head FROM branches WHERE repo_id = @repo_id AND id = @id AND archived_at IS NOT NULL;

-- DescribeBranch replaces the description of the repository's live branch of a name, while its version is
-- @description_version or for @any_version whatever it is, and counts the change; none when the branch has another
-- version, or there is no such branch.
-- name: DescribeBranch :one
UPDATE branches SET description = @description, description_version = description_version + 1
WHERE repo_id = @repo_id AND name = @name AND archived_at IS NULL AND (@any_version::boolean OR description_version = @description_version)
RETURNING id, description, description_version, head;
