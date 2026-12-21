package runner

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/jobs"
)

// Artifact is one a run registered that the controller hasn't settled yet.
type Artifact struct {
	Name string
	// Size is its archive's, in bytes, as the run registered it.
	Size           int64
	SaveOnFailures bool
}

// ArtifactStore keeps the rows of runs' artifacts: postgres's.
type ArtifactStore interface {
	// PendingArtifacts lists the artifacts a run registered that aren't kept.
	PendingArtifacts(ctx context.Context, runID uuid.UUID) ([]Artifact, error)
	// UnsettledRuns finds the runs that ended with artifacts neither kept nor forgotten: where each stands, and its
	// repository.
	UnsettledRuns(ctx context.Context) (map[uuid.UUID]Standing, error)
	// SettleArtifact keeps a run's artifact, or forgets it.
	SettleArtifact(ctx context.Context, runID uuid.UUID, name string, kept bool) error
}

// ArtifactArchive holds the artifacts' archives: the object store.
type ArtifactArchive interface {
	// Size is an archive's size in bytes, or -1 when it isn't there.
	Size(ctx context.Context, repoID, runID uuid.UUID, name string) (int64, error)
	// Delete deletes an archive, if it is there.
	Delete(ctx context.Context, repoID, runID uuid.UUID, name string) error
}

// WithArtifacts has the Service settle each run's artifacts as it ends, and answers the Service.
func (s *Service) WithArtifacts(store ArtifactStore, archive ArtifactArchive) *Service {
	s.artifactStore, s.artifactArchive = store, archive
	return s
}

// settleArtifacts settles the artifacts of the runs that ended without the controller, such as a cancelled run's,
// whether or not their pods are left.
func (s *Service) settleArtifacts(ctx context.Context) error {
	if s.artifactStore == nil {
		return nil
	}
	runs, err := s.artifactStore.UnsettledRuns(ctx)
	if err != nil {
		return fmt.Errorf("finding the runs with artifacts to settle: %w", err)
	}
	var errs []error
	for id, run := range runs {
		errs = append(errs, s.keepArtifacts(ctx, run.RepoID, id, run.State == jobs.StateSucceeded))
	}
	return errors.Join(errs...)
}

// keepArtifacts settles what an ended run registered: it keeps an artifact whose archive is whole when the run
// succeeded or the artifact asks to be kept on failures, and deletes the rest.
func (s *Service) keepArtifacts(ctx context.Context, repoID, runID uuid.UUID, succeeded bool) error {
	if s.artifactStore == nil {
		return nil
	}
	artifacts, err := s.artifactStore.PendingArtifacts(ctx, runID)
	if err != nil {
		return fmt.Errorf("listing run %s's artifacts: %w", runID, err)
	}
	for _, a := range artifacts {
		size, err := s.artifactArchive.Size(ctx, repoID, runID, a.Name)
		if err != nil {
			return fmt.Errorf("measuring run %s's artifact %s: %w", runID, a.Name, err)
		}
		kept := size == a.Size && (succeeded || a.SaveOnFailures)
		if !kept {
			if err := s.artifactArchive.Delete(ctx, repoID, runID, a.Name); err != nil {
				return fmt.Errorf("deleting run %s's artifact %s: %w", runID, a.Name, err)
			}
		}
		if err := s.artifactStore.SettleArtifact(ctx, runID, a.Name, kept); err != nil {
			return fmt.Errorf("settling run %s's artifact %s: %w", runID, a.Name, err)
		}
	}
	return nil
}
