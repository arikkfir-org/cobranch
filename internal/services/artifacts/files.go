package artifacts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/limits"
)

// The errors about files; an adapter maps each to its status.
var (
	// ErrFileVersion is another version of a file, which has one.
	ErrFileVersion = errors.New("a file has one version: add another file instead")
	// ErrFilesBusy is an upload beyond the maxUploads a server takes at once.
	ErrFilesBusy = errors.New("the server takes no more uploads at once")
	// ErrUploadInterrupted is an upload whose bytes stopped before their end.
	ErrUploadInterrupted = errors.New("the upload stopped before its end")
	// ErrFilesUnavailable is a service without a store of files.
	ErrFilesUnavailable = errors.New("no object store keeps files here")
)

// maxUploads is how many uploads a server takes at once, each of which its temporary disk holds until it is stored.
const maxUploads = 16

// FilesPrefix starts the key of every file's object.
const FilesPrefix = "artifacts/"

// FileKey is the object of a version of an artifact that is a file.
func FileKey(orgID, id uuid.UUID, number int32) string {
	return fmt.Sprintf("%s%s/%s/%d", FilesPrefix, orgID, id, number)
}

// FileStore keeps files' bytes: the object store.
type FileStore interface {
	// Write writes size bytes from body at key, or nothing.
	Write(ctx context.Context, key string, body io.Reader, size int64) error
	// Open reads the bytes at key; the caller closes them.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
}

// WithFiles keeps files' bytes in files; without it, the service adds no file and opens none.
func (s *Service) WithFiles(files FileStore) *Service {
	s.files = files
	s.uploads = make(chan struct{}, maxUploads)
	return s
}

// Upload is a file to keep as an artifact.
type Upload struct {
	// Name is the file's, which the artifact takes as its title and which picks its type.
	Name string
	Body io.Reader
	// Size is how many bytes its sender says Body holds, or -1.
	Size int64
}

// CheckFile refuses, as StoreFile will, a file named name that v may not add to the organization, whatever its bytes.
func (s *Service) CheckFile(ctx context.Context, v Viewer, orgID uuid.UUID, name string) (err error) {
	ctx, span := tracer.Start(ctx, "artifacts.Service.CheckFile", trace.WithAttributes(orgAttr(orgID)))
	defer span.End()
	defer func() { record(span, err) }()
	_, err = s.checkFile(ctx, v, orgID, strings.TrimSpace(name), 1)
	return err
}

// checkFile refuses a file of size bytes named name that v may not add to the organization, or that it has no room for
// now, and answers the organization's limits.
func (s *Service) checkFile(ctx context.Context, v Viewer, orgID uuid.UUID, name string, size int64) (limits.Limits, error) {
	switch {
	case s.files == nil:
		return limits.Limits{}, ErrFilesUnavailable
	case !holdsArtifacts(v.Kind):
		return limits.Limits{}, fmt.Errorf("%w: a job or a target makes no artifact", auth.ErrForbidden)
	}
	if err := validateRow(Changes{Title: name, RepositoryAccess: ReachNone, OrganizationAccess: ReachNone, PublicAccess: ReachNone}); err != nil {
		return limits.Limits{}, err
	}
	l, err := s.organizationLimits(ctx, orgID)
	if err != nil {
		return limits.Limits{}, err
	}
	return l, s.fits(ctx, orgID, l, size)
}

// StoreFile stores up's bytes for v, and answers the artifact to write for them, attached to no repository, with its
// maker's roles as Create gives them, and the most bytes the organization's artifacts may take. It checks no
// permission: its caller, who writes the artifact in a transaction of its own, checks what adding the file takes. The
// bytes go through the temporary disk, so a slow sender holds no connection of the store's; those whose artifact is
// never written are maintenance's to delete.
func (s *Service) StoreFile(ctx context.Context, v Viewer, orgID uuid.UUID, up Upload) (_ NewArtifact, limit int64, err error) {
	ctx, span := tracer.Start(ctx, "artifacts.Service.StoreFile", trace.WithAttributes(orgAttr(orgID), attribute.Int64("cobranch.file.declared_size", up.Size)))
	defer span.End()
	defer func() { record(span, err) }()
	up.Name = strings.TrimSpace(up.Name)
	l, err := s.checkFile(ctx, v, orgID, up.Name, max(up.Size, 1))
	if err != nil {
		return NewArtifact{}, 0, err
	}
	select {
	case s.uploads <- struct{}{}:
		defer func() { <-s.uploads }()
	default:
		return NewArtifact{}, 0, ErrFilesBusy
	}
	file, err := os.CreateTemp("", "cobranch-upload-")
	if err != nil {
		return NewArtifact{}, 0, fmt.Errorf("making a temporary file for the upload: %w", err)
	}
	defer discard(ctx, file)
	size, err := receive(file, up, l.ArtifactFileSize)
	if err != nil {
		return NewArtifact{}, 0, err
	}
	span.SetAttributes(attribute.Int64("cobranch.file.size", size))
	if err := s.fits(ctx, orgID, l, size); err != nil {
		return NewArtifact{}, 0, err
	}
	n, err := s.storeReceived(ctx, v, orgID, up.Name, file, size)
	return n, l.ArtifactsPerOrganization, err
}

// storeReceived stores the size bytes of file, an upload named name, and answers the artifact to write for them.
func (s *Service) storeReceived(ctx context.Context, v Viewer, orgID uuid.UUID, name string, file io.ReadSeeker, size int64) (NewArtifact, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return NewArtifact{}, fmt.Errorf("reading the upload again: %w", err)
	}
	probe := make([]byte, min(size, code.MediaProbe))
	if _, err := io.ReadFull(file, probe); err != nil {
		return NewArtifact{}, fmt.Errorf("reading the upload's first bytes: %w", err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return NewArtifact{}, fmt.Errorf("reading the upload again: %w", err)
	}
	n := newArtifact(ctx, v, orgID, uuid.Nil, Input{ID: s.newID(), Title: name, Kind: KindFile, RepositoryAccess: ReachNone, OrganizationAccess: ReachNone,
		MediaType: code.MediaTypeOf(name, probe, int64(len(probe)) < size)})
	n.First.File = File{Key: FileKey(orgID, n.Artifact.ID, 1), Size: size}
	if err := s.files.Write(ctx, n.First.File.Key, file, size); err != nil {
		return NewArtifact{}, fmt.Errorf("storing the file: %w", err)
	}
	return n, nil
}

// fits refuses, with a *limits.ExceededError, a file of size bytes that is over the most a file may be, or over the
// room the organization has left as it is now. The transaction that writes its artifact weighs it again.
func (s *Service) fits(ctx context.Context, orgID uuid.UUID, l limits.Limits, size int64) error {
	if limits.Exceeds(l.ArtifactFileSize, 0, size) {
		return &limits.ExceededError{Kind: limits.KindArtifactFile, Limit: l.ArtifactFileSize, Adding: size}
	}
	if l.ArtifactsPerOrganization == 0 {
		return nil
	}
	usedBytes, err := s.store.UsedBytes(ctx, orgID)
	if err != nil {
		return fmt.Errorf("reading what the organization's artifacts take: %w", err)
	}
	if limits.Exceeds(l.ArtifactsPerOrganization, usedBytes, size) {
		return &limits.ExceededError{Kind: limits.KindArtifacts, Limit: l.ArtifactsPerOrganization, Used: usedBytes, Adding: size}
	}
	return nil
}

// receive writes up's bytes to file and counts them, refusing one of more than limit bytes (0 caps nothing) once it
// read one more, one of none, and one that stops before its end.
func receive(file io.Writer, up Upload, limit int64) (int64, error) {
	body := &bodyReader{body: up.Body}
	var from io.Reader = body
	if limit > 0 {
		from = io.LimitReader(body, limit+1)
	}
	size, err := io.Copy(file, from)
	switch {
	case body.err != nil:
		return 0, fmt.Errorf("%w: %w", ErrUploadInterrupted, body.err)
	case err != nil:
		return 0, fmt.Errorf("writing the upload to the temporary disk: %w", err)
	case limits.Exceeds(limit, 0, size):
		return 0, &limits.ExceededError{Kind: limits.KindArtifactFile, Limit: limit, Adding: size}
	case size == 0:
		return 0, invalid("body", "artifact.file_empty", "a file holds 1 byte or more")
	}
	return size, nil
}

// bodyReader reads body and keeps the error that stopped it, to tell a sender's failure from the disk's.
type bodyReader struct {
	body io.Reader
	err  error
}

func (r *bodyReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err //nolint:wrapcheck // an io.Reader answers its source's error as it is
}

// discard deletes a temporary file.
func discard(ctx context.Context, file *os.File) {
	_ = file.Close() // only its bytes mattered, and they are stored or refused
	if err := os.Remove(file.Name()); err != nil {
		slog.WarnContext(ctx, "Couldn't delete an upload's temporary file", "error", err)
	}
}

// Raw answers a version of an artifact, its newest for number 0, with its body as it was written, text or a file's
// bytes, which the caller closes; it takes artifacts.read on it.
func (s *Service) Raw(ctx context.Context, v Viewer, orgID, id uuid.UUID, number int32) (_ Artifact, _ Version, _ io.ReadCloser, err error) {
	ctx, span := tracer.Start(ctx, "artifacts.Service.Raw", trace.WithAttributes(orgAttr(orgID), artifactAttr(id),
		attribute.Int("cobranch.artifact.version", int(number))))
	defer span.End()
	defer func() { record(span, err) }()
	a, ver, err := s.version(ctx, v, orgID, id, number)
	if err != nil {
		return Artifact{}, Version{}, nil, err
	}
	if ver.FileKey == "" {
		return a, ver, io.NopCloser(strings.NewReader(ver.Body)), nil
	}
	if s.files == nil {
		return Artifact{}, Version{}, nil, ErrFilesUnavailable
	}
	body, err := s.files.Open(ctx, ver.FileKey)
	if err != nil {
		return Artifact{}, Version{}, nil, fmt.Errorf("opening the file: %w", err)
	}
	return a, ver, body, nil
}
