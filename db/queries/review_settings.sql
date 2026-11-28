-- SetReviewSettings replaces a repository's AI review settings with those of /cobranch-review.yaml at its default
-- branch's new tip.
-- name: SetReviewSettings :exec
INSERT INTO review_settings (repo_id, org_id, enabled, branches, ignored_paths, instructions, instruction_paths, max_diff_lines)
VALUES (@repo_id, @org_id, @enabled, @branches, @ignored_paths, @instructions, @instruction_paths, @max_diff_lines)
ON CONFLICT (repo_id) DO UPDATE SET enabled = EXCLUDED.enabled, branches = EXCLUDED.branches, ignored_paths = EXCLUDED.ignored_paths,
    instructions = EXCLUDED.instructions, instruction_paths = EXCLUDED.instruction_paths, max_diff_lines = EXCLUDED.max_diff_lines;

-- ReviewSettingsOf finds a repository's AI review settings: none until a push moves its default branch.
-- name: ReviewSettingsOf :one
SELECT enabled, branches, ignored_paths, instructions, instruction_paths, max_diff_lines FROM review_settings WHERE repo_id = $1;
