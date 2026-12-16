package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
)

// gitParent is a credential a test makes Git credentials through: the service, its store, who the credential signs
// in, the request's context that carries it, and what ends it.
type gitParent struct {
	s     *auth.Service
	store *authtest.Store
	a     auth.Authentication
	ctx   context.Context
	end   func(t *testing.T)
}

// sessionParent is a fresh session of Alice's.
func sessionParent(t *testing.T) gitParent {
	t.Helper()
	s, store, _ := newService(auth.Settings{SignUp: auth.PolicyAnyone}, alice)
	token := signedIn(t, s)
	return parentOf(t, s, store, token, func(t *testing.T) {
		t.Helper()
		if err := s.SignOut(context.Background(), token); err != nil {
			t.Fatalf("SignOut() = %v", err)
		}
	})
}

// personalTokenParent is a personal token Alice made from her session.
func personalTokenParent(t *testing.T) gitParent {
	t.Helper()
	s, store, a := signedInAs(t)
	token, secret, err := s.CreateToken(context.Background(), a, auth.TokenInput{Name: "Laptop"})
	if err != nil {
		t.Fatalf("CreateToken() = %v", err)
	}
	return parentOf(t, s, store, secret, func(t *testing.T) {
		t.Helper()
		if err := s.RevokeToken(context.Background(), a.User.ID, token.ID); err != nil {
			t.Fatalf("RevokeToken() = %v", err)
		}
	})
}

// appParent is an app's access token, which a person let read and write.
func appParent(t *testing.T) gitParent {
	t.Helper()
	s, store, set := tokens(t)
	var p gitParent
	p = parentOf(t, s, store, set.AccessToken, func(t *testing.T) {
		t.Helper()
		if err := s.EndConnectedApp(context.Background(), p.a.User.ID, p.a.Credential.OAuth.ID); err != nil {
			t.Fatalf("EndConnectedApp() = %v", err)
		}
	})
	return p
}

// parentOf is the credential token of s's, which end ends.
func parentOf(t *testing.T, s *auth.Service, store *authtest.Store, token string, end func(t *testing.T)) gitParent {
	t.Helper()
	a, err := s.Authenticate(context.Background(), token)
	if err != nil {
		t.Fatalf("Authenticate() = %v", err)
	}
	return gitParent{s: s, store: store, a: a, ctx: auth.WithViewer(auth.WithToken(context.Background(), token), a), end: end}
}

func TestIssueGitCredential(t *testing.T) {
	orgID, repoID := uuid.New(), uuid.New()
	tests := []struct {
		name          string
		parent        func(t *testing.T) gitParent
		access        auth.GitAccess
		wantKind      auth.CredentialKind
		wantExpiresAt time.Time
	}{
		{name: "through a session, to read", parent: sessionParent, access: auth.GitRead, wantKind: auth.GitParentSession,
			wantExpiresAt: now.Add(auth.GitCredentialLifetime)},
		{name: "through a personal token, to write", parent: personalTokenParent, access: auth.GitWrite, wantKind: auth.CredentialPersonalToken,
			wantExpiresAt: now.Add(auth.GitCredentialLifetime)},
		{name: "through an app's access token", parent: appParent, access: auth.GitWrite, wantKind: auth.CredentialOAuth,
			wantExpiresAt: now.Add(auth.GitCredentialLifetime)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.parent(t)
			c, secret, err := p.s.IssueGitCredential(p.ctx, p.a, orgID, repoID, tt.access)
			if err != nil {
				t.Fatalf("IssueGitCredential() = %v", err)
			}
			if !auth.ValidSecret(auth.PrefixGitCredential, secret) || c.Hint != auth.Hint(secret) {
				t.Errorf("secret %q, hint %q: not a Git credential's", secret, c.Hint)
			}
			if c.PrincipalID != p.a.User.ID || c.OrgID != orgID || c.RepoID != repoID || c.Access != tt.access || c.ParentKind != tt.wantKind ||
				!c.ExpiresAt.Equal(tt.wantExpiresAt) || !c.CreatedAt.Equal(now) {
				t.Errorf("credential = %+v, want %s's %s credential for the repository through a %s, ending %v", c, p.a.User.ID, tt.access, tt.wantKind,
					tt.wantExpiresAt)
			}
			checkKept(t, p, c, secret)
		})
	}
}

// checkKept fails t unless p's store keeps c under its secret's hash, naming the credential that made it: an app's by
// its grant alone, any other by its hash.
func checkKept(t *testing.T, p gitParent, c auth.GitCredential, secret string) {
	t.Helper()
	if stored, ok := p.store.GitCredentials[string(auth.Hash(secret))]; !ok || stored.ID != c.ID {
		t.Errorf("the store keeps %+v under the secret's hash, want the credential", stored)
	}
	if c.ParentKind == auth.CredentialOAuth && (c.OAuthGrantID != p.a.Credential.OAuth.ID || c.ParentHash != nil) {
		t.Errorf("an app's credential names grant %s and hash %x, want the app's grant %s alone", c.OAuthGrantID, c.ParentHash, p.a.Credential.OAuth.ID)
	}
	if c.ParentKind != auth.CredentialOAuth && c.ParentHash == nil {
		t.Errorf("credential = %+v, want it to name its parent's hash", c)
	}
}

func TestIssueGitCredentialRefuses(t *testing.T) {
	orgID, repoID := uuid.New(), uuid.New()
	tests := []struct {
		name    string
		as      func(p gitParent) (context.Context, auth.Authentication)
		fill    bool
		wantErr error
	}{
		{name: "a Git credential", as: func(p gitParent) (context.Context, auth.Authentication) {
			a := p.a
			a.Git = auth.GitGrant{ID: uuid.New(), OrgID: orgID, RepoID: repoID, Access: auth.GitWrite, ExpiresAt: now.Add(time.Hour)}
			return p.ctx, a
		}, wantErr: auth.ErrForbidden},
		{name: "a request without its token", as: func(p gitParent) (context.Context, auth.Authentication) { return context.Background(), p.a },
			wantErr: auth.ErrForbidden},
		{name: "an SSH key", as: func(p gitParent) (context.Context, auth.Authentication) {
			return p.ctx, auth.Authentication{User: p.a.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialSSHKey}}
		}, wantErr: auth.ErrForbidden},
		{name: "nobody", as: func(p gitParent) (context.Context, auth.Authentication) { return p.ctx, auth.Authentication{} }, wantErr: auth.ErrForbidden},
		{name: "a caller who holds as many as they may", as: func(p gitParent) (context.Context, auth.Authentication) { return p.ctx, p.a }, fill: true,
			wantErr: auth.ErrGitCredentialLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := sessionParent(t)
			if tt.fill {
				for range auth.GitCredentialLimit {
					if _, _, err := p.s.IssueGitCredential(p.ctx, p.a, orgID, repoID, auth.GitRead); err != nil {
						t.Fatalf("IssueGitCredential() = %v", err)
					}
				}
			}
			ctx, a := tt.as(p)
			before := len(p.store.GitCredentials)
			if _, _, err := p.s.IssueGitCredential(ctx, a, orgID, repoID, auth.GitRead); !errors.Is(err, tt.wantErr) {
				t.Errorf("IssueGitCredential() = %v, want %v", err, tt.wantErr)
			}
			if len(p.store.GitCredentials) != before {
				t.Errorf("the store holds %d Git credentials, want %d still", len(p.store.GitCredentials), before)
			}
		})
	}
}

func TestIssueGitCredentialEndsWithItsParent(t *testing.T) {
	s, _, a := signedInAs(t)
	soon := now.Add(10 * time.Minute)
	tests := []struct {
		name          string
		as            auth.Authentication
		wantExpiresAt time.Time
	}{
		{name: "a session that ends sooner", as: auth.Authentication{User: a.User, Session: auth.Session{ID: uuid.New(), UserID: a.User.ID, ExpiresAt: soon}},
			wantExpiresAt: soon},
		{name: "an API key that ends sooner", as: auth.Authentication{User: a.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialAPIKey, ExpiresAt: soon}},
			wantExpiresAt: soon},
		{name: "an API key that never ends", as: auth.Authentication{User: a.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialAPIKey}},
			wantExpiresAt: now.Add(auth.GitCredentialLifetime)},
		{name: "a task's token", as: auth.Authentication{User: a.User, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialTaskToken, ExpiresAt: soon}},
			wantExpiresAt: soon},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := auth.WithToken(context.Background(), auth.NewSecret(auth.PrefixAPIKey))
			c, _, err := s.IssueGitCredential(ctx, tt.as, uuid.New(), uuid.New(), auth.GitRead)
			if err != nil {
				t.Fatalf("IssueGitCredential() = %v", err)
			}
			if !c.ExpiresAt.Equal(tt.wantExpiresAt) {
				t.Errorf("the credential ends %v, want %v", c.ExpiresAt, tt.wantExpiresAt)
			}
		})
	}
}

func TestAuthenticateGit(t *testing.T) {
	orgID, repoID := uuid.New(), uuid.New()
	tests := []struct {
		name    string
		parent  func(t *testing.T) gitParent
		end     bool
		later   time.Duration
		wantErr error
	}{
		{name: "through a session", parent: sessionParent},
		{name: "through a personal token", parent: personalTokenParent},
		{name: "through an app's access token, a minute before it ends", parent: appParent, later: 59 * time.Minute},
		{name: "an hour on", parent: personalTokenParent, later: auth.GitCredentialLifetime, wantErr: auth.ErrUnauthenticated},
		{name: "once its session signed out", parent: sessionParent, end: true, wantErr: auth.ErrUnauthenticated},
		{name: "once its personal token was revoked", parent: personalTokenParent, end: true, wantErr: auth.ErrUnauthenticated},
		{name: "once its app was disconnected", parent: appParent, end: true, wantErr: auth.ErrUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.parent(t)
			c, secret, err := p.s.IssueGitCredential(p.ctx, p.a, orgID, repoID, auth.GitWrite)
			if err != nil {
				t.Fatalf("IssueGitCredential() = %v", err)
			}
			if tt.end {
				p.end(t)
			}
			p.s.SetClock(func() time.Time { return now.Add(tt.later) })
			got, err := p.s.AuthenticateGit(context.Background(), secret)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("AuthenticateGit() = %+v, %v; want %v", got, err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got.User.ID != p.a.User.ID || got.Git != c.GitGrant || got.Session.ID != p.a.Session.ID || got.Credential.ID != p.a.Credential.ID {
				t.Errorf("AuthenticateGit() = %+v, want %s through the credential that made it, held to %+v", got, p.a.User.ID, c.GitGrant)
			}
		})
	}
}

func TestOnlyGitTakesAGitCredential(t *testing.T) {
	p := personalTokenParent(t)
	_, secret, err := p.s.IssueGitCredential(p.ctx, p.a, uuid.New(), uuid.New(), auth.GitRead)
	if err != nil {
		t.Fatalf("IssueGitCredential() = %v", err)
	}
	if got, err := p.s.Authenticate(context.Background(), secret); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("Authenticate() = %+v, %v; want ErrUnauthenticated", got, err)
	}
	token, _ := auth.Token(p.ctx)
	if got, err := p.s.AuthenticateGit(context.Background(), token); err != nil || got.User.ID != p.a.User.ID || got.Git.ID != uuid.Nil {
		t.Errorf("AuthenticateGit() of a personal token = %+v, %v; want its user, with no Git credential", got, err)
	}
	if _, err := p.s.AuthenticateGit(context.Background(), auth.NewSecret(auth.PrefixGitCredential)); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("AuthenticateGit() of an unknown Git credential = %v, want ErrUnauthenticated", err)
	}
}

func TestDeleteExpiredGitCredentials(t *testing.T) {
	p := personalTokenParent(t)
	if _, _, err := p.s.IssueGitCredential(p.ctx, p.a, uuid.New(), uuid.New(), auth.GitRead); err != nil {
		t.Fatalf("IssueGitCredential() = %v", err)
	}
	p.s.SetClock(func() time.Time { return now.Add(30 * time.Minute) })
	if _, _, err := p.s.IssueGitCredential(p.ctx, p.a, uuid.New(), uuid.New(), auth.GitRead); err != nil {
		t.Fatalf("IssueGitCredential() = %v", err)
	}
	p.s.SetClock(func() time.Time { return now.Add(61 * time.Minute) })
	deletedCount, err := p.s.DeleteExpiredGitCredentials(context.Background())
	if err != nil || deletedCount != 1 || len(p.store.GitCredentials) != 1 {
		t.Errorf("DeleteExpiredGitCredentials() = %d, %v, leaving %d; want 1 deleted and 1 left", deletedCount, err, len(p.store.GitCredentials))
	}
}

func TestParseGitAccess(t *testing.T) {
	tests := []struct {
		in              string
		want            auth.GitAccess
		wantPermission  string
		wantPermissions []string
		wantInvalid     bool
	}{
		{in: "", want: auth.GitRead, wantPermission: "repo.read", wantPermissions: []string{"repo.read"}},
		{in: "read", want: auth.GitRead, wantPermission: "repo.read", wantPermissions: []string{"repo.read"}},
		{in: "write", want: auth.GitWrite, wantPermission: "repo.push", wantPermissions: []string{"repo.bypass", "repo.merge", "repo.push", "repo.read"}},
		{in: "admin", wantInvalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := auth.ParseGitAccess(tt.in)
			var verr *auth.ValidationError
			if tt.wantInvalid {
				if !errors.As(err, &verr) || verr.Field != "access" {
					t.Errorf("ParseGitAccess() = %q, %v; want a ValidationError of access", got, err)
				}
				return
			}
			if err != nil || got != tt.want || got.Permission() != tt.wantPermission || !slices.Equal(got.Permissions(), tt.wantPermissions) {
				t.Errorf("ParseGitAccess() = %q (%s, %v), %v; want %q (%s, %v)", got, got.Permission(), got.Permissions(), err, tt.want, tt.wantPermission,
					tt.wantPermissions)
			}
		})
	}
}
