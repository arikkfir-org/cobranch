package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// FileUploadLifetime is the longest an upload password waits for its upload.
const FileUploadLifetime = time.Hour

// FileUpload is what an upload password lets its holder do, once: add the file FileName to issue IssueNumber of an
// organization, open to the issue's readers or not, as RequestedBy, through the credential they asked with
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx, "Agents and scripts").
type FileUpload struct {
	ID, OrgID     uuid.UUID
	OrgSlug       string
	IssueID       uuid.UUID
	IssueNumber   int
	RequestedBy   uuid.UUID
	FileName      string
	OpenToReaders bool
	CreatedAt     time.Time
	ExpiresAt     time.Time
	ParentCredential
}

// IssueFileUpload makes an upload password for u's file on u's issue that acts as a, through the credential a made the
// request with, and returns it with the password, shown this once. It ends FileUploadLifetime from now, or when that
// credential does if sooner, and stops acting the moment that credential does. The issues service calls it once it
// checked that a may add the file; what makes no Git credential makes no upload password (ErrForbidden).
func (s *Service) IssueFileUpload(ctx context.Context, a Authentication, u FileUpload) (FileUpload, string, error) {
	parent, parentExpiresAt, err := parentOf(ctx, a)
	if err != nil {
		return FileUpload{}, "", err
	}
	if u.ID, err = uuid.NewV7(); err != nil {
		return FileUpload{}, "", fmt.Errorf("making the upload password's ID: %w", err)
	}
	u.RequestedBy, u.ParentCredential, u.CreatedAt = a.User.ID, parent, s.now()
	u.ExpiresAt = earlier(u.CreatedAt.Add(FileUploadLifetime), parentExpiresAt)
	password := NewSecret(PrefixFileUpload)
	if err := s.store.CreateFileUpload(ctx, u, Hash(password)); err != nil {
		return FileUpload{}, "", fmt.Errorf("recording the upload password: %w", err)
	}
	return u, password, nil
}

// SpendFileUpload spends an upload password and answers what it lets its holder do and whom it acts as, as the
// credential that made it does now. One that is unknown, spent or expired, or whose maker no longer acts, is
// ErrUnauthenticated; of two uploads at once, one gets it.
func (s *Service) SpendFileUpload(ctx context.Context, password string) (FileUpload, Authentication, error) {
	if !ValidSecret(PrefixFileUpload, password) {
		return FileUpload{}, Authentication{}, ErrUnauthenticated
	}
	u, err := s.store.FileUpload(ctx, Hash(password))
	switch {
	case errors.Is(err, ErrNotFound):
		return FileUpload{}, Authentication{}, ErrUnauthenticated
	case err != nil:
		return FileUpload{}, Authentication{}, fmt.Errorf("finding the upload password: %w", err)
	case !s.now().Before(u.ExpiresAt):
		return FileUpload{}, Authentication{}, ErrUnauthenticated
	}
	a, err := s.authenticateParent(ctx, u.ParentCredential)
	if err != nil {
		return FileUpload{}, Authentication{}, err
	}
	if a.User.ID != u.RequestedBy {
		return FileUpload{}, Authentication{}, ErrUnauthenticated
	}
	err = s.store.SpendFileUpload(ctx, u)
	if errors.Is(err, ErrNotFound) {
		return FileUpload{}, Authentication{}, ErrUnauthenticated
	}
	if err != nil {
		return FileUpload{}, Authentication{}, fmt.Errorf("spending the upload password: %w", err)
	}
	return u, a, nil
}

// DeleteExpiredFileUploads deletes the upload passwords that expired, and returns how many: the maintenance job's
// hourly task.
func (s *Service) DeleteExpiredFileUploads(ctx context.Context) (int64, error) {
	deletedCount, err := s.store.DeleteExpiredFileUploads(ctx, s.now())
	if err != nil {
		return 0, fmt.Errorf("deleting expired upload passwords: %w", err)
	}
	return deletedCount, nil
}
