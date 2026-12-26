package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// gitCredentialOf is a Git credential of principalID's for repo of orgID made at, through a personal token.
func gitCredentialOf(orgID, repoID, principalID uuid.UUID, at time.Time) auth.GitCredential {
	return auth.GitCredential{GitGrant: auth.GitGrant{ID: uuid.New(), OrgID: orgID, RepoID: repoID, Access: auth.GitWrite, ExpiresAt: at.Add(time.Hour)},
		PrincipalID: principalID, Hint: "abcd", CreatedAt: at,
		ParentCredential: auth.ParentCredential{ParentKind: auth.CredentialPersonalToken, ParentHash: auth.Hash("parent")}}
}

func TestAuthStoreGitCredentials(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	s := NewAuthStore(f.pool)
	ctx := context.Background()
	c := gitCredentialOf(f.acme.ID, f.website.ID, f.olivia, now)
	hash := auth.Hash(auth.NewSecret(auth.PrefixGitCredential))
	if err := s.CreateGitCredential(ctx, c, hash, 2); err != nil {
		t.Fatalf("CreateGitCredential() = %v", err)
	}
	got, err := s.GitCredential(ctx, hash)
	if err != nil || got.ID != c.ID || got.OrgID != c.OrgID || got.RepoID != c.RepoID || got.Access != c.Access || !got.ExpiresAt.Equal(c.ExpiresAt) ||
		got.PrincipalID != c.PrincipalID || got.Hint != c.Hint || !got.CreatedAt.Equal(c.CreatedAt) ||
		got.ParentKind != c.ParentKind || string(got.ParentHash) != string(c.ParentHash) || got.OAuthGrantID != uuid.Nil {
		t.Fatalf("GitCredential() = %+v, %v; want %+v", got, err, c)
	}
	if _, err := s.GitCredential(ctx, auth.Hash("nothing")); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("GitCredential() of an unknown hash = %v, want ErrNotFound", err)
	}
	// The cap counts Olivia's live credentials for website alone: another repository's and another person's don't.
	for _, other := range []auth.GitCredential{gitCredentialOf(f.acme.ID, f.secret.ID, f.olivia, now), gitCredentialOf(f.acme.ID, f.website.ID, f.max, now),
		gitCredentialOf(f.acme.ID, f.website.ID, f.olivia, now)} {
		if err := s.CreateGitCredential(ctx, other, auth.Hash(uuid.NewString()), 2); err != nil {
			t.Fatalf("CreateGitCredential() = %v", err)
		}
	}
	if err := s.CreateGitCredential(ctx, gitCredentialOf(f.acme.ID, f.website.ID, f.olivia, now), auth.Hash(uuid.NewString()), 2); !errors.Is(err, auth.ErrGitCredentialLimit) {
		t.Errorf("CreateGitCredential() past the cap = %v, want ErrGitCredentialLimit", err)
	}
	if err := s.CreateGitCredential(ctx, gitCredentialOf(f.acme.ID, f.website.ID, f.olivia, now.Add(time.Hour)), auth.Hash(uuid.NewString()), 2); err != nil {
		t.Errorf("CreateGitCredential() once the others expired = %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'git_credentials' AND principal_id = $1", f.olivia); n != 4 {
		t.Errorf("%d audit rows of Git credentials name Olivia, want 4", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'git_credentials' AND (after ? 'token_hash' OR after ? 'parent_hash')"); n != 0 {
		t.Errorf("%d audit rows keep a hash, want none", n)
	}
	deletedCount, err := s.DeleteExpiredGitCredentials(ctx, now.Add(90*time.Minute))
	if err != nil || deletedCount != 4 {
		t.Errorf("DeleteExpiredGitCredentials() = %d, %v; want the 4 made at first", deletedCount, err)
	}
	if _, err := s.GitCredential(ctx, hash); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("GitCredential() once deleted = %v, want ErrNotFound", err)
	}
}

// TestAuthStoreGitCredentialsOfAnApp keeps an app's Git credential by its grant, which reads while it lasts, and
// deletes it with the grant.
func TestAuthStoreGitCredentialsOfAnApp(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	s := NewAuthStore(f.pool)
	ctx := context.Background()
	grant := tradedGrant(ctx, t, s, f.olivia, nil, []auth.IssuedOAuthToken{
		{Hash: auth.Hash("access"), Kind: auth.OAuthAccessToken, ExpiresAt: now.Add(time.Hour)},
	})
	c := gitCredentialOf(f.acme.ID, f.website.ID, f.olivia, now)
	c.ParentKind, c.ParentHash, c.OAuthGrantID = auth.CredentialOAuth, nil, grant.ID
	hash := auth.Hash(auth.NewSecret(auth.PrefixGitCredential))
	if err := s.CreateGitCredential(ctx, c, hash, auth.GitCredentialLimit); err != nil {
		t.Fatalf("CreateGitCredential() = %v", err)
	}
	if got, err := s.GitCredential(ctx, hash); err != nil || got.OAuthGrantID != grant.ID || got.ParentHash != nil {
		t.Fatalf("GitCredential() = %+v, %v; want the app's grant", got, err)
	}
	if got, user, err := s.OAuthGrant(ctx, grant.ID); err != nil || got.ID != grant.ID || got.Access != grant.Access || user.ID != f.olivia {
		t.Fatalf("OAuthGrant() = %+v, %+v, %v; want Olivia's grant", got, user, err)
	}
	if err := s.EndOAuthGrant(ctx, f.olivia, grant.ID); err != nil {
		t.Fatalf("EndOAuthGrant() = %v", err)
	}
	if _, _, err := s.OAuthGrant(ctx, grant.ID); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("OAuthGrant() once ended = %v, want ErrNotFound", err)
	}
	if _, err := s.GitCredential(ctx, hash); !errors.Is(err, auth.ErrNotFound) {
		t.Errorf("GitCredential() once its grant ended = %v, want ErrNotFound", err)
	}
}
