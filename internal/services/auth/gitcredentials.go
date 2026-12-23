package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Git credentials: a short-lived password for one repository's Git over HTTPS, which any caller asks for and which acts
// as that caller, through the credential they asked with
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/principals-and-permissions.mdx, "Git
// credentials").
const (
	// GitCredentialLifetime is the longest a Git credential acts: a client that needs Git longer asks for another.
	GitCredentialLifetime = time.Hour
	// GitCredentialLimit is how many Git credentials that haven't expired a principal may hold for one repository.
	GitCredentialLimit = 20
)

// ErrGitCredentialLimit is a principal that holds GitCredentialLimit live Git credentials for the repository already.
var ErrGitCredentialLimit = errors.New("too many live Git credentials for the repository")

// GitAccess is what a Git credential lets its holder do on its repository.
type GitAccess string

// The Git accesses.
const (
	// GitRead clones and fetches.
	GitRead GitAccess = "read"
	// GitWrite pushes too.
	GitWrite GitAccess = "write"
)

// ParseGitAccess reads a Git access from its name; an empty one is GitRead.
func ParseGitAccess(s string) (GitAccess, error) {
	switch a := GitAccess(s); a {
	case "":
		return GitRead, nil
	case GitRead, GitWrite:
		return a, nil
	}
	return "", &ValidationError{Field: "access", Code: "git_credential.access_invalid", Message: "access is read or write"}
}

// Permission is the permission a caller must hold on the repository to get a Git credential of access: repo.read to
// read, repo.push to write.
func (a GitAccess) Permission() string {
	if a == GitWrite {
		return "repo.push"
	}
	return "repo.read"
}

// Permissions are what a Git credential of access may use on its repository, as far as its principal holds them
// there through the credential that made it: repo.read for GitRead; for GitWrite, repo.push too, and what decides how
// a push lands, as their own push would: repo.merge, without which a push turns the branch's auto-merge off, and
// repo.bypass, which pushes past merge requirements.
func (a GitAccess) Permissions() []string {
	if a == GitWrite {
		return []string{"repo.bypass", "repo.merge", "repo.push", "repo.read"}
	}
	return []string{"repo.read"}
}

// GitParentSession is the kind a Git credential names for the session that made it; no Credential is of it.
const GitParentSession CredentialKind = "session"

// GitGrant is what a Git credential lets a request do: Git on repository RepoID of organization OrgID, read or read and
// write, until ExpiresAt. A request that comes with one acts as the credential that made it, its Authentication's
// Session or Credential, held to this; the zero GitGrant, ID uuid.Nil, holds nothing back.
type GitGrant struct {
	ID, OrgID, RepoID uuid.UUID
	Access            GitAccess
	ExpiresAt         time.Time
}

// GitCredential is a Git credential as the store keeps it: its grant, whom it acts as, the last four characters of its
// secret, when it was made, and the credential that made it, which must still act for it to: of ParentKind, by its
// secret's hash (ParentHash), or for an app's access token, by the app's grant (OAuthGrantID), whose access tokens come
// and go while the grant lasts.
type GitCredential struct {
	GitGrant
	PrincipalID  uuid.UUID
	Hint         string
	CreatedAt    time.Time
	ParentKind   CredentialKind
	ParentHash   []byte
	OAuthGrantID uuid.UUID
}

// IssueGitCredential makes a Git credential of access for repository repoID of organization orgID that acts as a,
// through the credential a made the request with, and returns it with its secret, shown this once. It ends
// GitCredentialLifetime from now, or when that credential does if sooner, and stops acting the moment that credential
// does. The repositories service calls it once it checked that a may get one; a Git credential makes none, nor does an
// SSH key (ErrForbidden), and a principal holds at most GitCredentialLimit live ones for a repository
// (ErrGitCredentialLimit).
func (s *Service) IssueGitCredential(ctx context.Context, a Authentication, orgID, repoID uuid.UUID, access GitAccess) (GitCredential, string, error) {
	now := s.now()
	c := GitCredential{GitGrant: GitGrant{OrgID: orgID, RepoID: repoID, Access: access, ExpiresAt: now.Add(GitCredentialLifetime)},
		PrincipalID: a.User.ID, CreatedAt: now}
	if err := parentOf(ctx, a, &c); err != nil {
		return GitCredential{}, "", err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return GitCredential{}, "", fmt.Errorf("making the Git credential's ID: %w", err)
	}
	secret := NewSecret(PrefixGitCredential)
	c.ID, c.Hint = id, Hint(secret)
	if err := s.store.CreateGitCredential(ctx, c, Hash(secret), GitCredentialLimit); err != nil {
		return GitCredential{}, "", fmt.Errorf("recording the Git credential: %w", err)
	}
	return c, secret, nil
}

// parentOf names in c the credential a made the request with, which c acts through, and ends c no later than it: a
// session or a bearer token by its secret's hash, which the request's context carries (Token), or an app's access
// token by its grant. A Git credential makes none, nor does an SSH key or a request without a credential.
func parentOf(ctx context.Context, a Authentication, c *GitCredential) error {
	token, ok := Token(ctx)
	switch {
	case a.Git.ID != uuid.Nil:
		return fmt.Errorf("%w: a Git credential makes no other credential", ErrForbidden)
	case a.Session.ID != uuid.Nil:
		c.ParentKind = GitParentSession
		c.ExpiresAt = earlier(c.ExpiresAt, a.Session.ExpiresAt)
	case a.Credential.Kind == CredentialOAuth:
		c.ParentKind, c.OAuthGrantID = CredentialOAuth, a.Credential.OAuth.ID
		return nil
	case slices.Contains([]CredentialKind{CredentialAPIKey, CredentialPersonalToken, CredentialRunToken, CredentialTaskToken, CredentialDeliveryToken},
		a.Credential.Kind):
		c.ParentKind = a.Credential.Kind
		c.ExpiresAt = earlier(c.ExpiresAt, a.Credential.ExpiresAt)
	default:
		return fmt.Errorf("%w: only a session or a bearer token makes a Git credential", ErrForbidden)
	}
	if !ok {
		return fmt.Errorf("%w: the request carries no token to make a Git credential through", ErrForbidden)
	}
	c.ParentHash = Hash(token)
	return nil
}

// earlier is the earlier of t and end, where a zero end never comes.
func earlier(t, end time.Time) time.Time {
	if !end.IsZero() && end.Before(t) {
		return end
	}
	return t
}

// AuthenticateGit resolves a token a Git client sends as its password, as Authenticate does, and a Git credential too:
// to whom the credential that made it acts as, held to Git on its repository (Authentication.Git). A Git credential
// that expired, or whose maker no longer acts, signs nobody in (ErrUnauthenticated). Only the Git server resolves
// Git credentials: every other server authenticates with Authenticate, which refuses them.
func (s *Service) AuthenticateGit(ctx context.Context, token string) (Authentication, error) {
	if !ValidSecret(PrefixGitCredential, token) {
		return s.Authenticate(ctx, token)
	}
	c, err := s.store.GitCredential(ctx, Hash(token))
	if errors.Is(err, ErrNotFound) {
		return Authentication{}, ErrUnauthenticated
	}
	if err != nil {
		return Authentication{}, fmt.Errorf("finding the Git credential: %w", err)
	}
	if !s.now().Before(c.ExpiresAt) {
		return Authentication{}, ErrUnauthenticated
	}
	a, err := s.authenticateParent(ctx, c)
	if err != nil {
		return Authentication{}, err
	}
	if a.User.ID != c.PrincipalID {
		return Authentication{}, ErrUnauthenticated
	}
	a.Git = c.GitGrant
	return a, nil
}

// authenticateParent resolves the credential that made Git credential c to whom it acts as, as Authenticate would
// resolve its secret: ErrUnauthenticated once it ended, was revoked, or its principal is suspended.
func (s *Service) authenticateParent(ctx context.Context, c GitCredential) (Authentication, error) {
	switch c.ParentKind {
	case GitParentSession:
		return s.authenticateSessionHash(ctx, c.ParentHash)
	case CredentialOAuth:
		return s.authenticateOAuthGrant(ctx, c.OAuthGrantID)
	case CredentialTaskToken:
		return s.authenticateTaskToken(ctx, c.ParentHash)
	case CredentialAPIKey, CredentialPersonalToken, CredentialRunToken, CredentialDeliveryToken:
		return s.authenticateCredential(ctx, c.ParentHash, c.ParentKind)
	}
	return Authentication{}, ErrUnauthenticated
}

// DeleteExpiredGitCredentials deletes the Git credentials that expired, and returns how many: the maintenance job's
// hourly task.
func (s *Service) DeleteExpiredGitCredentials(ctx context.Context) (int64, error) {
	deletedCount, err := s.store.DeleteExpiredGitCredentials(ctx, s.now())
	if err != nil {
		return 0, fmt.Errorf("deleting expired Git credentials: %w", err)
	}
	return deletedCount, nil
}

// gitGrant is the Git credential the request comes with, when it acts as principalID.
func gitGrant(ctx context.Context, principalID uuid.UUID) (GitGrant, bool) {
	v, ok := Viewer(ctx)
	if !ok || v.Git.ID == uuid.Nil || v.User.ID != principalID {
		return GitGrant{}, false
	}
	return v.Git, true
}

// gitNarrowed is what of held a Git credential of principalID's lets it use at the scope: on its repository, the
// permissions its access lists, and nothing anywhere else. Any other credential uses all of held.
func gitNarrowed(ctx context.Context, principalID uuid.UUID, scope Scope, scopeID uuid.UUID, permissions []string) []string {
	grant, ok := gitGrant(ctx, principalID)
	switch {
	case !ok:
		return permissions
	case scope != ScopeRepository || scopeID != grant.RepoID:
		return nil
	}
	listed := grant.Access.Permissions()
	return slices.DeleteFunc(slices.Clone(permissions), func(p string) bool { return !slices.Contains(listed, p) })
}
