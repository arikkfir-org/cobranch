package mirrors

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

// gitHubRefusal reports whether err is one of the refusals of a GitHub mirror, which the request's caller acts on.
func gitHubRefusal(err error) bool {
	var refused *GitHubError
	return errors.Is(err, ErrNoGitHubApp) || errors.Is(err, ErrGitHubUnauthorized) || errors.Is(err, ErrGitHubNotInstalled) ||
		errors.Is(err, ErrGitHubNotAdmin) || errors.Is(err, ErrGitHubInstallationTaken) || errors.Is(err, ErrGitHubRepositoryTaken) ||
		errors.Is(err, ErrGitHubFixed) || errors.As(err, &refused)
}

// Connect says how the repository would mirror to a remote a person names, before they add the mirror: on any Git
// host, or on GitHub through the installation's App, with the page of GitHub's that installs or authorizes it and
// sends the person back with the code the mirror is added with, carrying state. It takes repo.mirrors.manage. A GitHub
// remote is any Git host's while the installation has no App.
func (s *Service) Connect(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, rawURL, state string) (_ Connection, err error) {
	ctx, span := tracer.Start(ctx, "mirrors.Service.Connect", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	if _, err := s.manage(ctx, v, repoID); err != nil {
		return Connection{}, err
	}
	if len(state) > MaxStateLength {
		return Connection{}, invalid("state", "mirror.state_too_long", fmt.Sprintf("a connection's state is at most %d characters", MaxStateLength))
	}
	remoteURL, _, err := Remote(rawURL)
	if err != nil {
		return Connection{}, err
	}
	if _, err := s.admitted(ctx, remoteURL); err != nil {
		return Connection{}, err
	}
	owner, name, ok := GitHubRemote(remoteURL)
	if !ok {
		return Connection{Host: HostGit}, nil
	}
	app, err := s.github.app(ctx)
	switch {
	case errors.Is(err, ErrNoGitHubApp):
		return Connection{Host: HostGit}, nil
	case err != nil:
		return Connection{}, err
	}
	_, err = s.github.github.Installation(ctx, app, owner, name)
	installed := err == nil
	if err != nil && !errors.Is(err, ErrGitHubNotInstalled) {
		return Connection{}, wrap("finding the GitHub App's installation", err)
	}
	return Connection{Host: HostGitHub, Repository: owner + "/" + name, Installed: installed, ConnectURL: connectURL(app, installed, state)}, nil
}

// gitHubRepository asks GitHub who gave code, and reads the repository owner/name through the App's installation that
// covers it: ErrGitHubUnauthorized without a code, ErrGitHubNotInstalled when no installation covers it, and
// ErrGitHubNotAdmin unless the account that gave code administers it.
func (s *Service) gitHubRepository(ctx context.Context, app GitHubApp, owner, name, code string) (GitHubInstallation, GitHubRepository, error) {
	if code == "" {
		return GitHubInstallation{}, GitHubRepository{}, ErrGitHubUnauthorized
	}
	account, err := s.github.github.Authorized(ctx, app, code)
	if err != nil {
		return GitHubInstallation{}, GitHubRepository{}, wrap("asking GitHub who authorized the App", err)
	}
	installation, err := s.github.github.Installation(ctx, app, owner, name)
	if err != nil {
		return GitHubInstallation{}, GitHubRepository{}, wrap("finding the GitHub App's installation", err)
	}
	repo, err := s.github.github.Repository(ctx, app, installation.ID, owner, name, account.Login)
	switch {
	case err != nil:
		return GitHubInstallation{}, GitHubRepository{}, wrap("reading the GitHub repository", err)
	case repo.Permission != "admin":
		return GitHubInstallation{}, GitHubRepository{}, ErrGitHubNotAdmin
	}
	return installation, repo, nil
}

// createOnGitHub adds a mirror on a GitHub repository, which the account that authorized the installation's App with
// in.GitHubCode administers, reached through the App's installation that covers it. It is public when GitHub has the
// repository public, which refuses one in says is private: such a mirror would publish the repository to anyone,
// whatever its adder may do; otherwise it is private or public as in says.
func (s *Service) createOnGitHub(ctx context.Context, v Viewer, permissions []string, orgID, repoID uuid.UUID, in Input) (Mirror, error) {
	if in.SecretID != uuid.Nil || in.Username != "" || in.SSHHostKey != "" || in.CACertificate != "" {
		return Mirror{}, invalid("host", "mirror.github_credential",
			"a GitHub mirror signs in as the installation's GitHub App: it names no secret, user, host key or certificate")
	}
	remoteURL, _, err := Remote(in.URL)
	if err != nil {
		return Mirror{}, err
	}
	owner, name, ok := GitHubRemote(remoteURL)
	if !ok {
		return Mirror{}, invalid("url", "mirror.github_url_invalid", "a GitHub mirror's remote is a repository on github.com: https://github.com/<owner>/<name>")
	}
	policy, err := s.admitted(ctx, remoteURL)
	if err != nil {
		return Mirror{}, err
	}
	app, err := s.github.app(ctx)
	if err != nil {
		return Mirror{}, err
	}
	installation, repo, err := s.gitHubRepository(ctx, app, owner, name, in.GitHubCode)
	if err != nil {
		return Mirror{}, err
	}
	visibility := in.Visibility
	switch {
	case !repo.Private && visibility == VisibilityPrivate:
		return Mirror{}, invalid("visibility", "mirror.github_public",
			"the GitHub repository is public, so its mirror publishes the repository: make it private on GitHub first, or add the mirror as public")
	case !repo.Private:
		visibility = VisibilityPublic
	}
	m, err := Validate(Mirror{ID: s.newID(), OrgID: orgID, RepoID: repoID, PrincipalID: s.newID(), URL: GitHubURL(repo.FullName), Host: HostGitHub,
		Username: GitHubUsername, Visibility: visibility, OnDrift: in.OnDrift, GitHubInstallationID: installation.ID, GitHubRepositoryID: repo.ID})
	if err != nil {
		return Mirror{}, err
	}
	if err := publishes(m, permissions); err != nil {
		return Mirror{}, err
	}
	created, err := s.saved(ctx, v, m, true, func(ctx context.Context) (Mirror, error) {
		return s.store.CreateOnGitHub(ctx, v.ID, m, installation, policy.Limit())
	})
	if err != nil {
		return Mirror{}, wrap("creating the mirror", err)
	}
	created.CredentialGranted = true
	return created, nil
}
