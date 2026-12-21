package code

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/repos"
)

// RunArtifact is a directory a run keeps, as one archive in the object store.
type RunArtifact struct {
	Name string
	// Size is the archive's, in bytes, as the run registered it.
	Size int64
	// SaveOnFailures keeps it when its run fails too.
	SaveOnFailures bool
	// Retention is how long its job's file keeps it; 0 for the installation's.
	Retention time.Duration
	CreatedAt time.Time
	// Held is whether a delivery uses it, which keeps it past its retention.
	Held bool
	// ExpiresAt is when maintenance deletes it: nil while it is held, and where nothing expires it.
	ExpiresAt *time.Time
}

// ErrArtifactKept is an artifact registered again once its run kept it.
var ErrArtifactKept = errors.New("the run kept this artifact already")

// ErrArtifactSize is an archive that isn't the size its run registered.
var ErrArtifactSize = errors.New("the archive is not the size the run registered")

// artifactName is a plain file name: no path, no leading dot.
var artifactName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// ArtifactStore holds the archives of runs' artifacts: the object store.
type ArtifactStore interface {
	// SignedURL signs a short-lived URL that puts or gets an archive with method, or "" in a store that signs none.
	SignedURL(ctx context.Context, repoID, runID uuid.UUID, name, method string) (string, error)
	// Write writes an archive of size bytes from body, and refuses a body of another size.
	Write(ctx context.Context, repoID, runID uuid.UUID, name string, body io.Reader, size int64) error
	// Open reads an archive.
	Open(ctx context.Context, repoID, runID uuid.UUID, name string) (io.ReadCloser, error)
}

// RunArtifactStore keeps the rows of runs' artifacts.
type RunArtifactStore interface {
	// RegisterRunArtifact records an artifact its run, of organization orgID, is about to upload, or again with another
	// size: ErrArtifactKept once it is kept. In the same transaction, under the limits' locks, it refuses with a
	// *limits.ExceededError an archive that would bring those registered, kept or about to be, over l's limits of run
	// artifacts, the organization's or the installation's.
	RegisterRunArtifact(ctx context.Context, orgID, runID uuid.UUID, a RunArtifact, l limits.Limits) error
	// RunArtifacts lists a run's artifacts by name: those kept, or those registered and not kept yet.
	RunArtifacts(ctx context.Context, runID uuid.UUID, kept bool) ([]RunArtifact, error)
}

// ArtifactQuotas work out the limits that apply to an organization, its run artifacts' among them.
type ArtifactQuotas interface {
	Organization(ctx context.Context, orgID uuid.UUID) (limits.Limits, error)
}

// runArtifacts are where the Service keeps runs' artifacts, the largest it takes, and how long they are kept: retention
// where a job names none, 0 for ever, and at most maxRetention, 0 for as long as a job names. quotas cap what an
// organization and the installation keep; without them, nothing does.
type runArtifacts struct {
	store                   ArtifactStore
	quotas                  ArtifactQuotas
	maxSize                 int64
	retention, maxRetention time.Duration
}

// WithRunArtifacts has the Service keep runs' artifacts of up to maxSize bytes in store, for retention unless their
// job names another, of maxRetention at most, within the limits quotas works out, and answers it. Without one, a run
// registers none.
func (s *Service) WithRunArtifacts(store ArtifactStore, quotas ArtifactQuotas, maxSize int64, retention, maxRetention time.Duration) *Service {
	s.artifacts = runArtifacts{store: store, quotas: quotas, maxSize: maxSize, retention: retention, maxRetention: maxRetention}
	return s
}

// expiring answers artifacts, each with when it expires: its retention, or the installation's, after its run
// registered it, unless a delivery holds it.
func (r runArtifacts) expiring(artifacts []RunArtifact) []RunArtifact {
	for i, a := range artifacts {
		if retention := cmp.Or(a.Retention, r.retention); retention > 0 && !a.Held {
			artifacts[i].ExpiresAt = new(a.CreatedAt.Add(retention))
		}
	}
	return artifacts
}

// RegisterRunArtifact records an artifact of size bytes the run is about to upload, one its job's file keeps by that
// name, with what the file says of it, unless its organization's or the installation's limit of run artifacts leaves
// it no room (*limits.ExceededError), and answers a signed URL to put its archive at, or "" when the store signs none
// and the archive goes through WriteRunArtifact. It takes that run's own token while it runs: anyone else is told
// repos.ErrNotFound.
func (s *Service) RegisterRunArtifact(ctx context.Context, repoID uuid.UUID, number int64, name string, size int64) (string, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RegisterRunArtifact")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	run, err := s.ownRun(ctx, repoID, number)
	if err != nil {
		return "", err
	}
	declared := run.Definition.Artifacts
	i := slices.IndexFunc(declared, func(d jobs.Artifact) bool { return d.Name == name })
	switch {
	case i < 0:
		return "", &auth.ValidationError{Field: "name", Code: "artifact.name_invalid", Message: "the name of an artifact the run's job keeps"}
	case size <= 0 || size > s.artifacts.maxSize:
		return "", &auth.ValidationError{Field: "sizeBytes", Code: "artifact.size_invalid", Message: fmt.Sprintf("1 to %d bytes", s.artifacts.maxSize)}
	}
	a := RunArtifact{Name: name, Size: size, SaveOnFailures: declared[i].SaveOnFailures, Retention: time.Duration(declared[i].Retention)}
	// The installation's longest may have shortened since the file was read.
	if s.artifacts.maxRetention > 0 {
		a.Retention = min(a.Retention, s.artifacts.maxRetention)
	}
	var l limits.Limits
	if s.artifacts.quotas != nil {
		if l, err = s.artifacts.quotas.Organization(ctx, run.OrgID); err != nil {
			return "", recordFailure(span, "reading the organization's limits", err)
		}
	}
	runID := run.ID
	if err := s.store.RegisterRunArtifact(ctx, run.OrgID, runID, a, l); err != nil {
		return "", recordFailure(span, "registering the artifact", err)
	}
	url, err := s.artifacts.store.SignedURL(ctx, repoID, runID, a.Name, "PUT")
	return url, recordFailure(span, "signing the artifact's upload", err)
}

// WriteRunArtifact writes the archive of an artifact the run registered, from body. It takes that run's own token, as
// RegisterRunArtifact does; an artifact it didn't register is repos.ErrNotFound.
func (s *Service) WriteRunArtifact(ctx context.Context, repoID uuid.UUID, number int64, name string, body io.Reader) error {
	ctx, span := tracer.Start(ctx, "code.Service.WriteRunArtifact")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	run, err := s.ownRun(ctx, repoID, number)
	if err != nil {
		return err
	}
	runID := run.ID
	a, err := s.runArtifact(ctx, runID, name, false)
	if err != nil {
		return recordFailure(span, "finding the artifact", err)
	}
	return recordFailure(span, "writing the artifact", s.artifacts.store.Write(ctx, repoID, runID, name, body, a.Size))
}

// RunArtifacts lists the artifacts one of the repository's runs kept, by name; it takes repo.read.
func (s *Service) RunArtifacts(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]RunArtifact, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RunArtifacts")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	r, err := s.Run(ctx, v, repoID, number)
	if err != nil {
		return nil, err
	}
	artifacts, err := s.store.RunArtifacts(ctx, r.ID, true)
	return s.artifacts.expiring(artifacts), recordFailure(span, "listing the run's artifacts", err)
}

// RunArtifact answers an artifact a run kept and a signed URL that reads its archive, or "" when the store signs none
// and the archive is read through OpenRunArtifact. It takes repo.read; an artifact the run didn't keep is
// repos.ErrNotFound.
func (s *Service) RunArtifact(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, name string) (RunArtifact, string, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RunArtifact")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	r, err := s.Run(ctx, v, repoID, number)
	if err != nil {
		return RunArtifact{}, "", err
	}
	a, err := s.runArtifact(ctx, r.ID, name, true)
	if err != nil || s.artifacts.store == nil {
		return RunArtifact{}, "", recordFailure(span, "finding the artifact", cmp.Or(err, repos.ErrNotFound))
	}
	url, err := s.artifacts.store.SignedURL(ctx, repoID, r.ID, name, "GET")
	return a, url, recordFailure(span, "signing the artifact's download", err)
}

// OpenRunArtifact reads the archive of an artifact a run kept, which the caller closes, as RunArtifact finds it.
func (s *Service) OpenRunArtifact(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, name string) (RunArtifact, io.ReadCloser, error) {
	ctx, span := tracer.Start(ctx, "code.Service.OpenRunArtifact")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	r, err := s.Run(ctx, v, repoID, number)
	if err != nil {
		return RunArtifact{}, nil, err
	}
	a, err := s.runArtifact(ctx, r.ID, name, true)
	if err != nil || s.artifacts.store == nil {
		return RunArtifact{}, nil, recordFailure(span, "finding the artifact", cmp.Or(err, repos.ErrNotFound))
	}
	body, err := s.artifacts.store.Open(ctx, repoID, r.ID, name)
	return a, body, recordFailure(span, "reading the artifact", err)
}

// runArtifact finds one of a run's artifacts by name, kept or not yet, or repos.ErrNotFound.
func (s *Service) runArtifact(ctx context.Context, runID uuid.UUID, name string, kept bool) (RunArtifact, error) {
	artifacts, err := s.store.RunArtifacts(ctx, runID, kept)
	if err != nil {
		return RunArtifact{}, fmt.Errorf("listing run %s's artifacts: %w", runID, err)
	}
	i := slices.IndexFunc(artifacts, func(a RunArtifact) bool { return a.Name == name })
	if i < 0 {
		return RunArtifact{}, fmt.Errorf("artifact %q: %w", name, repos.ErrNotFound)
	}
	return s.artifacts.expiring(artifacts[i : i+1])[0], nil
}

// ownRun is the repository's run numbered number when the caller holds that run's own token, the run runs
// and the installation keeps artifacts; repos.ErrNotFound otherwise.
func (s *Service) ownRun(ctx context.Context, repoID uuid.UUID, number int64) (Run, error) {
	viewer, ok := auth.Viewer(ctx)
	if !ok || viewer.Credential.Kind != auth.CredentialRunToken || viewer.Credential.RepoID != repoID || s.artifacts.store == nil {
		return Run{}, repos.ErrNotFound
	}
	r, err := s.store.Run(ctx, repoID, number)
	if err != nil {
		return Run{}, fmt.Errorf("reading run #%d: %w", number, err)
	}
	if r.ID != viewer.Credential.ID || r.State != jobs.StateRunning {
		return Run{}, repos.ErrNotFound
	}
	return r, nil
}
