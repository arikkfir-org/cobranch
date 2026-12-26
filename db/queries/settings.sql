-- The installation's settings, one row: sign-up reads them, and the Back-office changes them.

-- InstallationSettings reads the settings.
-- name: InstallationSettings :one
SELECT * FROM installation_settings;

-- ChangeInstallationSettings writes every setting, by who, unless the row's version is no longer the one the change
-- read: then it changes no row.
-- name: ChangeInstallationSettings :one
UPDATE installation_settings
SET sign_up = sqlc.narg(sign_up), sign_up_domains = @sign_up_domains, self_serve = sqlc.narg(self_serve),
    organizations_per_user = sqlc.narg(organizations_per_user), repositories_per_organization = sqlc.narg(repositories_per_organization),
    git_data_per_organization = sqlc.narg(git_data_per_organization),
    artifacts_per_organization = sqlc.narg(artifacts_per_organization), artifact_file_size = sqlc.narg(artifact_file_size),
    run_artifacts_per_organization = sqlc.narg(run_artifacts_per_organization), run_artifacts_total = sqlc.narg(run_artifacts_total), mirrors = @mirrors, mirror_hosts = @mirror_hosts, public_access = @public_access,
    mirrors_per_repository = sqlc.narg(mirrors_per_repository), github_app_id = sqlc.narg(github_app_id),
    github_app_slug = sqlc.narg(github_app_slug), github_app_private_key = sqlc.narg(github_app_private_key),
    github_app_client_id = sqlc.narg(github_app_client_id), github_app_client_secret = sqlc.narg(github_app_client_secret),
    updated_at = @updated_at, updated_by = @updated_by
WHERE version = @version
RETURNING *;
