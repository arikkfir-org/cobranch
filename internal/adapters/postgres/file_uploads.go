package postgres

import (
	"context"
	"fmt"
	"time"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// CreateFileUpload records u, its password hashed to hash, as whoever asked for it, in its issue's organization.
func (s *AuthStore) CreateFileUpload(ctx context.Context, u auth.FileUpload, hash []byte) error {
	return s.db.In(u.OrgID).Transact(ctx, "recording the upload password", u.RequestedBy, func(ctx context.Context, q *queries.Queries) error {
		if err := q.InsertFileUpload(ctx, queries.InsertFileUploadParams{
			ID: u.ID, OrgID: u.OrgID, IssueID: u.IssueID, RequestedBy: u.RequestedBy, FileName: u.FileName, OpenToReaders: u.OpenToReaders,
			PasswordHash: hash, ParentKind: string(u.ParentKind), ParentHash: u.ParentHash, OAuthGrantID: idOrNil(u.OAuthGrantID),
			CreatedAt: u.CreatedAt, ExpiresAt: u.ExpiresAt,
		}); err != nil {
			return fmt.Errorf("inserting the upload password: %w", err)
		}
		return nil
	})
}

// FileUpload finds an upload password by its hash, expired or not, or auth.ErrNotFound.
func (s *AuthStore) FileUpload(ctx context.Context, passwordHash []byte) (auth.FileUpload, error) {
	row, err := s.db.Everywhere(authenticating).FileUploadByHash(ctx, passwordHash)
	if err != nil {
		return auth.FileUpload{}, wrap("reading the upload password", err)
	}
	u := row.FileUpload
	return auth.FileUpload{ID: u.ID, OrgID: u.OrgID, OrgSlug: row.Slug, IssueID: u.IssueID, IssueNumber: int(row.Number), RequestedBy: u.RequestedBy,
		FileName: u.FileName, OpenToReaders: u.OpenToReaders, CreatedAt: u.CreatedAt, ExpiresAt: u.ExpiresAt,
		ParentCredential: auth.ParentCredential{ParentKind: auth.CredentialKind(u.ParentKind), ParentHash: u.ParentHash, OAuthGrantID: orNil(u.OAuthGrantID)}}, nil
}

// SpendFileUpload deletes u as whoever asked for it, or answers auth.ErrNotFound when it is spent already.
func (s *AuthStore) SpendFileUpload(ctx context.Context, u auth.FileUpload) error {
	return s.db.In(u.OrgID).Transact(ctx, "spending the upload password", u.RequestedBy, func(ctx context.Context, q *queries.Queries) error {
		deletedCount, err := q.DeleteFileUpload(ctx, u.ID)
		if err != nil {
			return fmt.Errorf("deleting the upload password: %w", err)
		}
		if deletedCount == 0 {
			return auth.ErrNotFound
		}
		return nil
	})
}

// DeleteExpiredFileUploads deletes the upload passwords that expired before now, and returns how many.
func (s *AuthStore) DeleteExpiredFileUploads(ctx context.Context, now time.Time) (int64, error) {
	deletedCount, err := s.db.Everywhere(maintenance).DeleteExpiredFileUploads(ctx, now)
	if err != nil {
		return 0, fmt.Errorf("deleting expired upload passwords: %w", err)
	}
	return deletedCount, nil
}
