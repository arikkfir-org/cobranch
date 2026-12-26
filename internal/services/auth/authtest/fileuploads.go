package authtest

import (
	"context"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// CreateFileUpload records upload password u by hash.
func (s *Store) CreateFileUpload(_ context.Context, u auth.FileUpload, hash []byte) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.FileUploads == nil {
		s.FileUploads = map[string]auth.FileUpload{}
	}
	s.FileUploads[string(hash)] = u
	return nil
}

// FileUpload finds an upload password by hash, expired or not; one whose app's grant ended is gone, as the database's
// cascade has it.
func (s *Store) FileUpload(_ context.Context, passwordHash []byte) (auth.FileUpload, error) {
	if s.Fail != nil {
		return auth.FileUpload{}, s.Fail
	}
	u, ok := s.FileUploads[string(passwordHash)]
	if _, granted := s.oauth().Grants[u.OAuthGrantID]; !ok || u.OAuthGrantID != uuid.Nil && !granted {
		return auth.FileUpload{}, auth.ErrNotFound
	}
	return u, nil
}

// SpendFileUpload deletes u.
func (s *Store) SpendFileUpload(_ context.Context, u auth.FileUpload) error {
	for hash, held := range s.FileUploads {
		if held.ID == u.ID {
			delete(s.FileUploads, hash)
			return s.Fail
		}
	}
	return auth.ErrNotFound
}

// DeleteExpiredFileUploads deletes the upload passwords that expired before now.
func (s *Store) DeleteExpiredFileUploads(_ context.Context, now time.Time) (int64, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	var deletedCount int64
	for hash, u := range s.FileUploads {
		if u.ExpiresAt.Before(now) {
			delete(s.FileUploads, hash)
			deletedCount++
		}
	}
	return deletedCount, nil
}
