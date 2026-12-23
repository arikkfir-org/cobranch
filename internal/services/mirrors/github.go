package mirrors

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// HostGitHub is a repository on github.com, reached as the installation's GitHub App: pushed to with its installation's
// tokens, its pull requests' refs left to GitHub
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Connecting GitHub").
const HostGitHub Host = "github"

// GitHubWebURL is where GitHub serves its repositories, and the App's install and authorization pages.
const GitHubWebURL = "https://github.com"

// GitHubUsername is who a GitHub mirror signs in to GitHub as: an installation's token signs in as any user, and
// GitHub's own documents this one.
const GitHubUsername = "x-access-token"

// What the installation's secrets key sealed the GitHub App's private key and its OAuth client's secret for, which
// opening them names again.
const (
	GitHubAppKeyAbout    = "installation_settings/github_app_private_key"
	GitHubAppSecretAbout = "installation_settings/github_app_client_secret"
)

// The errors a GitHub mirror is refused with, besides the mirrors' own; an adapter maps each to its status.
var (
	// ErrNoGitHubApp is a GitHub mirror on an installation whose operator set no GitHub App, or set one without its
	// OAuth client: such a remote is mirrored as plain Git.
	ErrNoGitHubApp = errors.New("the installation has no GitHub App")
	// ErrGitHubUnauthorized is a GitHub mirror added without GitHub's word that its account administers the
	// repository: no authorization code, or one GitHub refuses.
	ErrGitHubUnauthorized = errors.New("GitHub hasn't said who adds the mirror")
	// ErrGitHubNotInstalled is a GitHub repository the App's installations don't cover.
	ErrGitHubNotInstalled = errors.New("the GitHub App isn't installed on the repository")
	// ErrGitHubNotAdmin is a GitHub repository that the account that authorized the mirror doesn't administer.
	ErrGitHubNotAdmin = errors.New("the GitHub account doesn't administer the repository")
	// ErrGitHubInstallationTaken is an installation of the App that another organization linked.
	ErrGitHubInstallationTaken = errors.New("another organization uses this installation of the GitHub App")
	// ErrGitHubRepositoryTaken is a GitHub repository another Cobranch repository mirrors to.
	ErrGitHubRepositoryTaken = errors.New("another repository mirrors to this GitHub repository")
	// ErrGitHubFixed is a change to what a GitHub mirror's installation decides: its remote and its credential.
	ErrGitHubFixed = errors.New("a GitHub mirror's remote and credential are its installation's")
)

// GitHubApp is the installation's GitHub App with its secrets open: what reaches GitHub as it.
type GitHubApp struct {
	ID int64
	// Slug is the App's name in its public link, github.com/apps/<slug>.
	Slug string
	// ClientID and ClientSecret are the App's OAuth client, which learns who installs or authorizes it.
	ClientID     string
	ClientSecret string
	// PrivateKey is the PEM of the App's private key, which signs its requests as the App.
	PrivateKey []byte
}

// SealedGitHubApp is the installation's GitHub App as its settings keep it, its private key and its client's secret
// sealed with the installation's secrets key.
type SealedGitHubApp struct {
	ID                 int64
	Slug               string
	ClientID           string
	SealedClientSecret []byte
	SealedPrivateKey   []byte
}

// Opener opens what the installation's secrets key sealed: auth.Sealer.
type Opener interface {
	Open(sealed []byte, about string) ([]byte, error)
}

// GitHubAccount is a user or an organization on GitHub.
type GitHubAccount struct {
	ID    int64
	Login string
	// Type is User or Organization.
	Type string
}

// GitHubInstallation is an installation of the App on a GitHub account.
type GitHubInstallation struct {
	ID      int64
	Account GitHubAccount
}

// GitHubRepository is a repository on GitHub, as the App's installation reads it.
type GitHubRepository struct {
	// ID numbers it on GitHub, which a rename or a transfer keeps.
	ID int64
	// FullName is its owner and its name, owner/name, as GitHub spells them.
	FullName string
	Private  bool
	// Permission is what the account asked of holds on it: admin, write, read or none.
	Permission string
}

// GitHubError is a refusal from GitHub that whoever manages the mirror can act on: its message says what to do.
type GitHubError struct {
	Message string
}

func (e *GitHubError) Error() string { return e.Message }

// GitHub reaches GitHub as the installation's App. Its methods fail with ErrGitHubNotInstalled, ErrGitHubUnauthorized
// or a *GitHubError for what GitHub refuses, and with any other error when GitHub can't be reached.
type GitHub interface {
	// Installation finds the App's installation that covers owner/name.
	Installation(ctx context.Context, app GitHubApp, owner, name string) (GitHubInstallation, error)
	// Authorized exchanges an authorization code of the App's OAuth client for the account that gave it.
	Authorized(ctx context.Context, app GitHubApp, code string) (GitHubAccount, error)
	// Repository reads owner/name through the installation, with the permission login holds on it.
	Repository(ctx context.Context, app GitHubApp, installationID int64, owner, name, login string) (GitHubRepository, error)
	// Token mints a token of the installation that pushes to the one repository, and lives an hour at most.
	Token(ctx context.Context, app GitHubApp, installationID, repositoryID int64) (string, error)
	// Private reports whether GitHub has the repository private, read through the installation.
	Private(ctx context.Context, app GitHubApp, installationID, repositoryID int64) (bool, error)
	// Protect sets the repository, through the installation, as want says, writable by the App alone, and names what of
	// its protection it found someone had removed or loosened, which it set back.
	Protect(ctx context.Context, app GitHubApp, installationID, repositoryID int64, want GitHubProtection) (loosened []string, err error)
	// Release has the repository, through the installation, let go of its deleted mirror as release says: its rulesets
	// dropped, so that its owner may write there again, and archived when its own repository was deleted.
	Release(ctx context.Context, app GitHubApp, installationID, repositoryID int64, release GitHubRelease) error
}

// GitHubProtection is what the GitHub adapter sets a mirror's repository to, besides the rulesets that let the App alone
// write it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "Read-only
// and access"): the rest of what GitHub would let others do there turned off.
type GitHubProtection struct {
	// DefaultBranch is the branch GitHub shows first; empty leaves it, for a repository that holds no main.
	DefaultBranch string
	// Private makes the repository private; false leaves its visibility, which a public mirror's publication sets.
	Private bool
	// Description and Homepage say where the repository lives, and that changes go there.
	Description, Homepage string
}

// GitHubRelease is what becomes of a GitHub mirror's repository once the mirror is deleted: GitHub drops the rulesets
// that let the App alone write it, and the description and homepage of the mirror's, while the repository still says
// them; what else Protect set, the default branch and the features and Actions off, stays for its owner to change.
type GitHubRelease struct {
	// Description and Homepage are what the mirror's protection had the repository say of where it lives.
	Description, Homepage string
	// Archived archives the repository, read-only to everyone, saying ArchivedDescription instead: the repository it
	// mirrored was deleted, with its organization.
	Archived            bool
	ArchivedDescription string
}

// GitHubApps reads the installation's GitHub App: ErrNoGitHubApp while it has none.
type GitHubApps interface {
	GitHubApp(ctx context.Context) (SealedGitHubApp, error)
}

// gitHubAccess is how a service reaches GitHub, when its installation wires it to: the App's settings, the key that
// opens its secrets, and GitHub itself.
type gitHubAccess struct {
	apps   GitHubApps
	opener Opener
	github GitHub
}

// app reads the installation's GitHub App and opens its secrets: ErrNoGitHubApp when it has none, or none with its
// OAuth client, or nothing to reach GitHub or open them with.
func (a gitHubAccess) app(ctx context.Context) (GitHubApp, error) {
	if a.apps == nil || a.opener == nil || a.github == nil {
		return GitHubApp{}, ErrNoGitHubApp
	}
	sealed, err := a.apps.GitHubApp(ctx)
	if err != nil {
		return GitHubApp{}, wrap("reading the installation's GitHub App", err)
	}
	if sealed.ClientID == "" || len(sealed.SealedClientSecret) == 0 {
		return GitHubApp{}, ErrNoGitHubApp
	}
	key, err := a.opener.Open(sealed.SealedPrivateKey, GitHubAppKeyAbout)
	if err != nil {
		return GitHubApp{}, fmt.Errorf("opening the GitHub App's private key: %w", err)
	}
	secret, err := a.opener.Open(sealed.SealedClientSecret, GitHubAppSecretAbout)
	if err != nil {
		return GitHubApp{}, fmt.Errorf("opening the GitHub App's client secret: %w", err)
	}
	return GitHubApp{ID: sealed.ID, Slug: sealed.Slug, ClientID: sealed.ClientID, ClientSecret: string(secret), PrivateKey: key}, nil
}

var (
	// gitHubOwner is a GitHub user's or organization's login.
	gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	// gitHubName is a GitHub repository's name.
	gitHubName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// GitHubRemote reports whether a remote, as Remote keeps it, is a repository on github.com, and which: its owner and
// its name, without .git.
func GitHubRemote(remoteURL string) (owner, name string, ok bool) {
	u, err := url.Parse(remoteURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || u.Hostname() != "github.com" || (u.Port() != "" && u.Port() != "443" && u.Port() != "22") {
		return "", "", false
	}
	owner, name, found := strings.Cut(strings.Trim(u.Path, "/"), "/")
	name = strings.TrimSuffix(name, ".git")
	if !found || !gitHubOwner.MatchString(owner) || !gitHubName.MatchString(name) || name == "." || name == ".." {
		return "", "", false
	}
	return owner, name, true
}

// GitHubURL is the remote a GitHub mirror of fullName, owner/name, pushes to.
func GitHubURL(fullName string) string {
	return GitHubWebURL + "/" + fullName + ".git"
}

// Connection is how a remote a person names is mirrored: its host, and for a repository on GitHub that the installation
// can protect, the page of GitHub's that proves who adds the mirror.
type Connection struct {
	Host Host
	// Repository is a GitHub repository's owner and name, owner/name; empty for another host.
	Repository string
	// Installed is whether the App's installation covers the GitHub repository already, so GitHub needs only to
	// authorize it, rather than install it.
	Installed bool
	// ConnectURL is GitHub's page that installs the App on the repository, or authorizes it once it is installed,
	// and then sends the person back with the code a GitHub mirror is added with; empty for another host.
	ConnectURL string
}

// connectURL is GitHub's page for app that installs it, or only authorizes it when it is installed, carrying state back.
func connectURL(app GitHubApp, installed bool, state string) string {
	if installed {
		q := url.Values{"client_id": {app.ClientID}}
		if state != "" {
			q.Set("state", state)
		}
		return GitHubWebURL + "/login/oauth/authorize?" + q.Encode()
	}
	out := GitHubWebURL + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"
	if state != "" {
		out += "?" + url.Values{"state": {state}}.Encode()
	}
	return out
}

// MaxStateLength is the longest state a connection carries to GitHub and back.
const MaxStateLength = 200
