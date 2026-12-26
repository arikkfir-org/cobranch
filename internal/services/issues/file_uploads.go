package issues

import (
	"context"
	"fmt"
	"io"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
)

// FileUploads makes the passwords that add one file each, once the service checked that their caller may add it, and
// spends them: *auth.Service.
type FileUploads interface {
	IssueFileUpload(ctx context.Context, a auth.Authentication, u auth.FileUpload) (auth.FileUpload, string, error)
	SpendFileUpload(ctx context.Context, password string) (auth.FileUpload, auth.Authentication, error)
}

// WithFileUploads makes upload passwords with uploads; without it, the service makes none and takes none.
func (s *Service) WithFileUploads(uploads FileUploads) *Service {
	s.uploads = uploads
	return s
}

// CreateFileUpload makes a password that adds the file fileName to one of the organization's issues, open to the
// issue's readers or not, as v, through the credential the request ctx came with, and answers it, shown this once. It
// checks what AddFile does, which checks it again once the file comes. openToReaders has no default, as AddFile's.
func (s *Service) CreateFileUpload(ctx context.Context, v Viewer, orgID uuid.UUID, number int, fileName string, openToReaders *bool) (auth.FileUpload, string, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.CreateFileUpload")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.writable(ctx, v, orgID, number)
	a, ok := auth.Viewer(ctx)
	switch {
	case err != nil:
		return auth.FileUpload{}, "", recordFailure(span, "making the upload password", err)
	case openToReaders == nil:
		return auth.FileUpload{}, "", errOpenToReadersRequired()
	case s.files == nil || s.uploads == nil:
		return auth.FileUpload{}, "", artifacts.ErrFilesUnavailable
	case !ok || a.User.ID != v.ID:
		return auth.FileUpload{}, "", fmt.Errorf("%w: the request carries no credential of the viewer's", auth.ErrForbidden)
	}
	if err := s.files.CheckFile(ctx, v, orgID, fileName); err != nil {
		return auth.FileUpload{}, "", recordFailure(span, "checking the file", err)
	}
	upload, password, err := s.uploads.IssueFileUpload(ctx, a, auth.FileUpload{OrgID: orgID, IssueID: issue.ID, IssueNumber: issue.Number,
		FileName: fileName, OpenToReaders: *openToReaders})
	if err != nil {
		return auth.FileUpload{}, "", recordFailure(span, "making the upload password", err)
	}
	span.SetAttributes(attribute.String("cobranch.file_upload.id", upload.ID.String()))
	return upload, password, nil
}

// UploadFile spends an upload password, reads the file it adds from body, of size bytes or -1, and adds it as AddFile
// does, as whoever asked for the password. It answers the file on its issue, with the organization's slug.
func (s *Service) UploadFile(ctx context.Context, password string, body io.Reader, size int64) (AttachedArtifact, string, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.UploadFile")
	defer span.End()
	if s.uploads == nil {
		return AttachedArtifact{}, "", artifacts.ErrFilesUnavailable
	}
	upload, a, err := s.uploads.SpendFileUpload(ctx, password)
	if err != nil {
		return AttachedArtifact{}, "", recordFailure(span, "spending the upload password", err)
	}
	span.SetAttributes(attribute.String("cobranch.file_upload.id", upload.ID.String()), attribute.String("enduser.id", a.User.ID.String()))
	ctx = auth.WithViewer(ctx, a)
	if err := auth.RefuseReadOnlyApps(ctx); err != nil {
		return AttachedArtifact{}, "", fmt.Errorf("adding the file: %w", err)
	}
	added, err := s.AddFile(ctx, a.User, upload.OrgID, upload.IssueNumber, artifacts.Upload{Name: upload.FileName, Body: body, Size: size}, &upload.OpenToReaders)
	return added, upload.OrgSlug, err
}
