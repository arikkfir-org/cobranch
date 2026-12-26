package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// gitCredentialPattern is createGitCredential's route: an app its person let only read reaches it all the same, for a
// Git credential to read with (admit).
const gitCredentialPattern = http.MethodPost + " " + BaseURL + "/orgs/{org}/repos/{repo}/git-credentials"

// WithGitURL answers each Git credential with its repository's Git URL under gitURL, the Git server's public URL;
// without it, as in an installation without a Git server, createGitCredential makes none.
func WithGitURL(gitURL *url.URL) Option {
	return func(o *options) { o.gitURL = gitURL }
}

// errReadOnlyApp refuses a change to an app its person let only read (auth.ErrReadOnlyApp).
var errReadOnlyApp = refuse(http.StatusForbidden, "app.read_only", "The app may only read: its person let it read, not change.")

// errGitCredentialLimit refuses a Git credential to a caller who holds auth.GitCredentialLimit for the repository.
var errGitCredentialLimit = refuse(http.StatusTooManyRequests, "git_credential.limited",
	"You hold 20 Git credentials for this repository that haven't ended: use one, or ask again once one ends.")

// CreateGitCredential makes a Git credential for the repository, read access unless the body asks to write, and
// answers it with the repository's Git URL, never to be cached. An app its person let only read gets read access
// alone.
func (a api) CreateGitCredential(ctx context.Context, req CreateGitCredentialRequestObject) (CreateGitCredentialResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	if a.gitURL == nil {
		return nil, refuse(http.StatusServiceUnavailable, "git.unavailable", "This installation runs no Git server to make Git credentials for.")
	}
	access, err := gitAccess(ctx, req.Body)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repos.Get(ctx, v, org.ID, req.Repo)
	if err != nil {
		return nil, fail(err, "repository")
	}
	credential, secret, err := a.repos.CreateGitCredential(ctx, v, repo.ID, access)
	if errors.Is(err, auth.ErrGitCredentialLimit) {
		return nil, errGitCredentialLimit
	}
	if err != nil {
		return nil, fail(err, "repository")
	}
	return CreateGitCredential201JSONResponse{Body: GitCredential{Username: gitUsername(v), Password: secret, ExpiresAt: credential.ExpiresAt.UTC(),
		Url: a.gitURL.JoinPath(org.Slug, repo.Slug+".git").String()}, Headers: CreateGitCredential201ResponseHeaders{CacheControl: "no-store"}}, nil
}

// gitAccess is the access body asks for, read without one; write is refused to an app its person let only read
// (auth.RefuseReadOnlyApps), which admit lets ask for read.
func gitAccess(ctx context.Context, body *CreateGitCredentialJSONRequestBody) (auth.GitAccess, error) {
	name := ""
	if body != nil && body.Access != nil {
		name = string(*body.Access)
	}
	access, err := auth.ParseGitAccess(name)
	if err != nil {
		return "", fail(err, "repository")
	}
	if access == auth.GitWrite && errors.Is(auth.RefuseReadOnlyApps(ctx), auth.ErrReadOnlyApp) {
		return "", errReadOnlyApp
	}
	return access, nil
}

// gitUsername is the username a Git credential of v's goes with: v's own, or v's ID when v has none, as an API key;
// the Git server takes any.
func gitUsername(v repos.Viewer) string {
	if v.Username != "" {
		return v.Username
	}
	return v.ID.String()
}
