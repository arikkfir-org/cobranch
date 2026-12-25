package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// CreateToken records personal token t, its secret hashed to hash, and its event, as its user.
func (s *AuthStore) CreateToken(ctx context.Context, t auth.Credential, hash []byte) error {
	return s.transact(ctx, "recording the token", t.PrincipalID, func(ctx context.Context, q *queries.Queries) error {
		if err := q.InsertPersonalToken(ctx, queries.InsertPersonalTokenParams{
			ID: t.ID, TokenHash: hash, PrincipalID: t.PrincipalID, Hint: t.Hint, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt,
			Name: t.Name, Permissions: t.Permissions, Issuer: t.Issuer, Subject: t.Subject,
		}); err != nil {
			return fmt.Errorf("inserting the token: %w", err)
		}
		return event(ctx, q, t.PrincipalID, "personal_token.created", t.ID,
			map[string]any{"name": t.Name, "permissions": t.Permissions, "expiresAt": t.ExpiresAt})
	})
}

// Tokens lists a user's personal tokens that are not revoked, newest first.
func (s *AuthStore) Tokens(ctx context.Context, userID uuid.UUID) ([]auth.Credential, error) {
	rows, err := s.db.Everywhere(personal).PersonalTokens(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing the tokens: %w", err)
	}
	tokens := make([]auth.Credential, 0, len(rows))
	for _, c := range rows {
		tokens = append(tokens, credential(c))
	}
	return tokens, nil
}

// SetTokenPermissions gives personal token id of user userID permissions, from version or from any version for
// auth.AnyVersion, records its event, and answers the token as it now is; auth.ErrNotFound without such a token,
// auth.ErrChanged when it changed since version (auth.Store).
func (s *AuthStore) SetTokenPermissions(ctx context.Context, userID, id uuid.UUID, version int64, permissions []string) (auth.Credential, error) {
	var token auth.Credential
	err := s.transact(ctx, "changing the token's permissions", userID, func(ctx context.Context, q *queries.Queries) error {
		currentVersion, err := q.LockPersonalToken(ctx, id, userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("locking the token: %w", err)
		}
		if version != auth.AnyVersion && version != currentVersion {
			return auth.ErrChanged
		}
		row, err := q.SetPersonalTokenPermissions(ctx, permissions, id, userID)
		if err != nil {
			return fmt.Errorf("updating the token: %w", err)
		}
		token = credential(row)
		return event(ctx, q, userID, "personal_token.permissions_changed", id, map[string]any{"name": token.Name, "permissions": token.Permissions})
	})
	return token, err
}

// RevokeToken revokes personal token id of user userID at now.
func (s *AuthStore) RevokeToken(ctx context.Context, userID, id uuid.UUID, now time.Time) error {
	return s.transact(ctx, "revoking the token", userID, func(ctx context.Context, q *queries.Queries) error {
		revokedCount, err := q.RevokePersonalToken(ctx, now, id, userID)
		if err != nil {
			return fmt.Errorf("updating the token: %w", err)
		}
		if revokedCount == 0 {
			return auth.ErrNotFound
		}
		return event(ctx, q, userID, "personal_token.revoked", id, nil)
	})
}
