package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// CreateGitCredential records Git credential c, its secret hashed to hash, as its principal, in its repository's
// organization, unless the principal holds limit live Git credentials for the repository: auth.ErrGitCredentialLimit.
// A lock of the principal's credentials for the repository keeps two requests at once from both passing the cap.
func (s *AuthStore) CreateGitCredential(ctx context.Context, c auth.GitCredential, hash []byte, limit int) error {
	return s.db.In(c.OrgID).Transact(ctx, "recording the Git credential", c.PrincipalID, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockGitCredentials(ctx, c.PrincipalID, c.RepoID); err != nil {
			return fmt.Errorf("locking the principal's Git credentials: %w", err)
		}
		liveCount, err := q.LiveGitCredentialCount(ctx, c.PrincipalID, c.RepoID, c.CreatedAt)
		if err != nil {
			return fmt.Errorf("counting the principal's Git credentials: %w", err)
		}
		if liveCount >= int64(limit) {
			return auth.ErrGitCredentialLimit
		}
		var grantID *uuid.UUID
		if c.OAuthGrantID != uuid.Nil {
			grantID = &c.OAuthGrantID
		}
		if err := q.InsertGitCredential(ctx, queries.InsertGitCredentialParams{
			ID: c.ID, OrgID: c.OrgID, RepoID: c.RepoID, PrincipalID: c.PrincipalID, Access: string(c.Access), TokenHash: hash,
			Hint: c.Hint, ParentKind: string(c.ParentKind), ParentHash: c.ParentHash, OAuthGrantID: grantID,
			CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("inserting the Git credential: %w", err)
		}
		return nil
	})
}

// GitCredential finds a Git credential by its secret's hash, expired or not, or auth.ErrNotFound.
func (s *AuthStore) GitCredential(ctx context.Context, tokenHash []byte) (auth.GitCredential, error) {
	row, err := s.db.Everywhere(authenticating).GitCredentialByHash(ctx, tokenHash)
	if err != nil {
		return auth.GitCredential{}, wrap("reading the Git credential", err)
	}
	return auth.GitCredential{
		GitGrant:    auth.GitGrant{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, Access: auth.GitAccess(row.Access), ExpiresAt: row.ExpiresAt},
		PrincipalID: row.PrincipalID, Hint: row.Hint, CreatedAt: row.CreatedAt, ParentKind: auth.CredentialKind(row.ParentKind),
		ParentHash: row.ParentHash, OAuthGrantID: orNil(row.OAuthGrantID),
	}, nil
}

// DeleteExpiredGitCredentials deletes the Git credentials that expired before now, and returns how many.
func (s *AuthStore) DeleteExpiredGitCredentials(ctx context.Context, now time.Time) (int64, error) {
	deletedCount, err := s.db.Everywhere(maintenance).DeleteExpiredGitCredentials(ctx, now)
	if err != nil {
		return 0, fmt.Errorf("deleting expired Git credentials: %w", err)
	}
	return deletedCount, nil
}
