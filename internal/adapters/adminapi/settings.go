package adminapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// GetSettings answers the installation's settings with their ETag, or 304 while If-None-Match names it.
func (a api) GetSettings(ctx context.Context, req GetSettingsRequestObject) (GetSettingsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	s, err := a.admin.Settings(ctx, v)
	if err != nil {
		return nil, fail(err, "setting")
	}
	tag := etag(s)
	if req.Params.IfNoneMatch != nil && matches(*req.Params.IfNoneMatch, tag) {
		return GetSettings304Response{Headers: GetSettings304ResponseHeaders{ETag: tag}}, nil
	}
	return GetSettings200JSONResponse{Body: settings(s), Headers: GetSettings200ResponseHeaders{ETag: tag}}, nil
}

// ChangeSettings changes the settings the body names, from those If-Match names: 428 without it, 412 once they
// changed.
func (a api) ChangeSettings(ctx context.Context, req ChangeSettingsRequestObject) (ChangeSettingsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	match, err := ifMatch(req.Params.IfMatch, "the settings'")
	if err != nil {
		return nil, err
	}
	change := admin.SettingsChange{SignUpDomains: req.Body.SignUpDomains, SelfServe: req.Body.SelfServe,
		OrganizationsPerUser: req.Body.OrganizationsPerUser, RepositoriesPerOrganization: req.Body.RepositoriesPerOrganization,
		GitDataPerOrganization: req.Body.GitDataPerOrganization, RunArtifactsPerOrganization: req.Body.RunArtifactsPerOrganization,
		RunArtifactsTotal: req.Body.RunArtifactsTotal, ArtifactsPerOrganization: req.Body.ArtifactsPerOrganization, ArtifactFileSize: req.Body.ArtifactFileSize,
		MirrorHosts: req.Body.MirrorHosts, MirrorsPerRepository: req.Body.MirrorsPerRepository}
	if req.Body.Mirrors != nil {
		forbidden := *req.Body.Mirrors == MirrorsForbidden
		change.MirrorsForbidden = &forbidden
	}
	if req.Body.PublicAccess != nil {
		access := orgs.PublicAccess(*req.Body.PublicAccess)
		change.PublicAccess = &access
	}
	if app := req.Body.GithubApp; app != nil {
		change.GitHubApp = &admin.GitHubAppChange{ID: app.Id, Slug: app.Slug, ClientID: app.ClientID}
		if app.PrivateKey != nil {
			change.GitHubApp.PrivateKey = *app.PrivateKey
		}
		if app.ClientSecret != nil {
			change.GitHubApp.ClientSecret = *app.ClientSecret
		}
	}
	if req.Body.SignUp != nil {
		policy := auth.Policy(*req.Body.SignUp)
		change.SignUp = &policy
	}
	s, err := a.admin.ChangeSettings(ctx, v, match, change)
	switch {
	case errors.Is(err, admin.ErrStale):
		return nil, refuse(http.StatusPreconditionFailed, "precondition.failed", "The settings changed since you read them: read them again.")
	case errors.Is(err, admin.ErrLocked):
		return nil, refuse(http.StatusConflict, "setting.locked", "The chart's values set this setting: change it there.")
	case errors.Is(err, admin.ErrNoSecretsKey):
		return nil, refuse(http.StatusConflict, "secrets_key.missing", "The installation has no secrets key to seal the App's private key with: the operator sets one in the chart's values.")
	case err != nil:
		return nil, fail(err, "setting")
	}
	return ChangeSettings200JSONResponse{Body: settings(s), Headers: ChangeSettings200ResponseHeaders{ETag: etag(s)}}, nil
}

// RemoveGitHubApp forgets the installation's GitHub App, from the settings If-Match names: 428 without it, 412 once
// they changed.
func (a api) RemoveGitHubApp(ctx context.Context, req RemoveGitHubAppRequestObject) (RemoveGitHubAppResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	match, err := ifMatch(req.Params.IfMatch, "the settings'")
	if err != nil {
		return nil, err
	}
	s, err := a.admin.RemoveGitHubApp(ctx, v, match)
	switch {
	case errors.Is(err, admin.ErrStale):
		return nil, refuse(http.StatusPreconditionFailed, "precondition.failed", "The settings changed since you read them: read them again.")
	case err != nil:
		return nil, fail(err, "setting")
	}
	return RemoveGitHubApp204Response{Headers: RemoveGitHubApp204ResponseHeaders{ETag: etag(s)}}, nil
}

// etag is the settings' strong entity tag.
func etag(s admin.Settings) string {
	return `"` + s.Fingerprint() + `"`
}

// opaque is an entity tag's opaque part, without its quotes or a weak prefix: If-None-Match compares weakly.
func opaque(tag string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(tag), "W/"), `"`)
}

// matches reports whether an If-None-Match header names tag: as one of its list, or as *.
func matches(header, tag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		if t = strings.TrimSpace(t); t == "*" || opaque(t) == opaque(tag) {
			return true
		}
	}
	return false
}

func settings(s admin.Settings) Settings {
	out := Settings{SignUp: SignUpPolicy(s.SignUp), SignUpDomains: nonNil(s.SignUpDomains), SelfServe: s.SelfServe,
		OrganizationsPerUser: s.Limits.OrganizationsPerUser, RepositoriesPerOrganization: s.Limits.RepositoriesPerOrganization,
		GitDataPerOrganization: s.Limits.GitDataPerOrganization, RunArtifactsPerOrganization: s.Limits.RunArtifactsPerOrganization,
		RunArtifactsTotal: s.Limits.RunArtifactsTotal, ArtifactsPerOrganization: s.Limits.ArtifactsPerOrganization, ArtifactFileSize: s.Limits.ArtifactFileSize,
		Locked: make([]SettingsLocked, 0, len(s.Locked)), UpdatedAt: s.UpdatedAt,
		Mirrors: MirrorsAllowed, MirrorHosts: nonNil(s.Mirrors.Hosts), MirrorsPerRepository: int64(s.Mirrors.MaxPerRepository),
		PublicAccess: PublicAccessPolicy(s.PublicAccess)}
	if s.Mirrors.Forbidden {
		out.Mirrors = MirrorsForbidden
	}
	if app := s.GitHubApp; app != nil {
		out.GithubApp = &GitHubApp{Id: app.ID, Slug: app.Slug}
		if app.ClientID != "" {
			out.GithubApp.ClientID = &app.ClientID
		}
	}
	for _, l := range s.Locked {
		out.Locked = append(out.Locked, SettingsLocked(l))
	}
	if s.UpdatedBy != uuid.Nil {
		by := s.UpdatedBy
		out.UpdatedBy = &by
	}
	return out
}

// ifMatch reads If-Match's one strong tag, or refuses with 428 when there is none; whose names the resource.
func ifMatch(header *string, whose string) (string, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return "", refuse(http.StatusPreconditionRequired, "precondition.required", "Name "+whose+" ETag in If-Match.")
	}
	// If-Match compares strongly: a weak tag matches nothing.
	return strings.Trim(strings.TrimSpace(*header), `"`), nil
}
