package authtest

import (
	"context"
	"time"

	"cobranch.dev/internal/services/auth"
)

// CreateGitCredential records Git credential c by hash, unless its principal holds limit live ones for its repository.
// A grant's end takes its Git credentials with it, as the database's cascade does (EndOAuthGrant).
func (s *Store) CreateGitCredential(_ context.Context, c auth.GitCredential, hash []byte, limit int) error {
	if s.Fail != nil {
		return s.Fail
	}
	liveCount := 0
	for _, held := range s.GitCredentials {
		if held.PrincipalID == c.PrincipalID && held.RepoID == c.RepoID && held.ExpiresAt.After(c.CreatedAt) {
			liveCount++
		}
	}
	if liveCount >= limit {
		return auth.ErrGitCredentialLimit
	}
	if s.GitCredentials == nil {
		s.GitCredentials = map[string]auth.GitCredential{}
	}
	s.GitCredentials[string(hash)] = c
	return nil
}

// GitCredential finds a Git credential by hash, expired or not; one whose app's grant ended is gone.
func (s *Store) GitCredential(_ context.Context, tokenHash []byte) (auth.GitCredential, error) {
	if s.Fail != nil {
		return auth.GitCredential{}, s.Fail
	}
	c, ok := s.GitCredentials[string(tokenHash)]
	if !ok {
		return auth.GitCredential{}, auth.ErrNotFound
	}
	if _, granted := s.oauth().Grants[c.OAuthGrantID]; c.ParentKind == auth.CredentialOAuth && !granted {
		return auth.GitCredential{}, auth.ErrNotFound
	}
	return c, nil
}

// DeleteExpiredGitCredentials deletes the Git credentials that expired before now.
func (s *Store) DeleteExpiredGitCredentials(_ context.Context, now time.Time) (int64, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	var deletedCount int64
	for k, c := range s.GitCredentials {
		if c.ExpiresAt.Before(now) {
			delete(s.GitCredentials, k)
			deletedCount++
		}
	}
	return deletedCount, nil
}
