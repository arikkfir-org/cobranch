package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
)

// installationSettings is the domain's view of the installation_settings row.
func installationSettings(row queries.InstallationSetting) auth.InstallationSettings {
	out := auth.InstallationSettings{SignUpDomains: row.SignUpDomains, SelfServe: row.SelfServe, Version: row.Version,
		UpdatedAt: row.UpdatedAt}
	if row.SignUp != nil {
		policy := auth.Policy(*row.SignUp)
		out.SignUp = &policy
	}
	if row.UpdatedBy != nil {
		out.UpdatedBy = *row.UpdatedBy
	}
	return out
}

// readInstallationSettings reads the installation_settings row with q.
func readInstallationSettings(ctx context.Context, q *queries.Queries) (auth.InstallationSettings, error) {
	row, err := q.InstallationSettings(ctx)
	if err != nil {
		return auth.InstallationSettings{}, wrap("reading the installation's settings", err)
	}
	return installationSettings(row), nil
}

// readPublicAccess reads what the installation allows of public access with q.
func readPublicAccess(ctx context.Context, q *queries.Queries) (orgs.PublicAccess, error) {
	row, err := q.InstallationSettings(ctx)
	if err != nil {
		return "", wrap("reading the installation's settings", err)
	}
	return orgs.PublicAccess(row.PublicAccess), nil
}

// InstallationSettings reads the settings the Back-office changes, for a sign-up.
func (s *AuthStore) InstallationSettings(ctx context.Context) (auth.InstallationSettings, error) {
	return readInstallationSettings(ctx, s.db.Everywhere(installation).Queries)
}

// storedSettings is the Back-office's view of the installation_settings row: sign-up's settings and the limits.
func storedSettings(row queries.InstallationSetting) admin.StoredSettings {
	out := admin.StoredSettings{InstallationSettings: installationSettings(row), Limits: limits.Settings{
		OrganizationsPerUser: row.OrganizationsPerUser, RepositoriesPerOrganization: row.RepositoriesPerOrganization,
		GitDataPerOrganization: row.GitDataPerOrganization, RunArtifactsPerOrganization: row.RunArtifactsPerOrganization,
		RunArtifactsTotal: row.RunArtifactsTotal, ArtifactsPerOrganization: row.ArtifactsPerOrganization, ArtifactFileSize: row.ArtifactFileSize,
	}, Mirrors: mirrors.Policy{Forbidden: row.Mirrors == "forbidden", Hosts: row.MirrorHosts}, PublicAccess: orgs.PublicAccess(row.PublicAccess)}
	if row.MirrorsPerRepository != nil {
		out.Mirrors.MaxPerRepository = int(*row.MirrorsPerRepository)
	}
	if row.GithubAppID != nil && row.GithubAppSlug != nil {
		out.GitHubApp = &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: *row.GithubAppID, Slug: *row.GithubAppSlug,
			ClientID: derefString(row.GithubAppClientID)}, SealedKey: row.GithubAppPrivateKey, SealedClientSecret: row.GithubAppClientSecret}
	}
	return out
}

// InstallationSettings reads the settings the Back-office changes.
func (s *OrgStore) InstallationSettings(ctx context.Context) (admin.StoredSettings, error) {
	row, err := s.db.Everywhere(installation).InstallationSettings(ctx)
	if err != nil {
		return admin.StoredSettings{}, wrap("reading the installation's settings", err)
	}
	return storedSettings(row), nil
}

// ChangeInstallationSettings writes settings, acting for actor, unless the row's version is no longer theirs: then
// admin.ErrStale.
func (s *OrgStore) ChangeInstallationSettings(ctx context.Context, actor uuid.UUID, settings admin.StoredSettings, at time.Time) (admin.StoredSettings, error) {
	params := queries.ChangeInstallationSettingsParams{SignUpDomains: settings.SignUpDomains, SelfServe: settings.SelfServe,
		OrganizationsPerUser: settings.Limits.OrganizationsPerUser, RepositoriesPerOrganization: settings.Limits.RepositoriesPerOrganization,
		GitDataPerOrganization: settings.Limits.GitDataPerOrganization, RunArtifactsPerOrganization: settings.Limits.RunArtifactsPerOrganization,
		RunArtifactsTotal: settings.Limits.RunArtifactsTotal, ArtifactsPerOrganization: settings.Limits.ArtifactsPerOrganization, ArtifactFileSize: settings.Limits.ArtifactFileSize,
		UpdatedAt: at, UpdatedBy: &actor, Version: settings.Version,
		Mirrors: "allowed", MirrorHosts: settings.Mirrors.Hosts, PublicAccess: string(orgs.PublicAccessForbidden)}
	if settings.PublicAccess == orgs.PublicAccessAllowed {
		params.PublicAccess = string(orgs.PublicAccessAllowed)
	}
	if params.SignUpDomains == nil {
		params.SignUpDomains = []string{}
	}
	if params.MirrorHosts == nil {
		params.MirrorHosts = []string{}
	}
	if settings.Mirrors.Forbidden {
		params.Mirrors = "forbidden"
	}
	if settings.Mirrors.MaxPerRepository > 0 {
		perRepository := int64(settings.Mirrors.MaxPerRepository)
		params.MirrorsPerRepository = &perRepository
	}
	if app := settings.GitHubApp; app != nil {
		params.GithubAppID, params.GithubAppSlug, params.GithubAppPrivateKey = &app.ID, &app.Slug, app.SealedKey
		if app.ClientID != "" {
			params.GithubAppClientID, params.GithubAppClientSecret = &app.ClientID, app.SealedClientSecret
		}
	}
	if settings.SignUp != nil {
		policy := string(*settings.SignUp)
		params.SignUp = &policy
	}
	var writtenSettings admin.StoredSettings
	err := s.transact(ctx, s.db.Everywhere(installation), "changing the installation's settings", actor, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.ChangeInstallationSettings(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			return admin.ErrStale
		}
		if err != nil {
			return fmt.Errorf("writing them: %w", err)
		}
		writtenSettings = storedSettings(row)
		return nil
	})
	if err != nil {
		return admin.StoredSettings{}, err
	}
	return writtenSettings, nil
}
