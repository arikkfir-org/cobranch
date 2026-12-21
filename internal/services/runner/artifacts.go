package runner

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	// Keeper finds the latest run of the repository's job at a commit, and the artifact of that name it kept.
	Keeper(ctx context.Context, repoID uuid.UUID, sha, job, artifact string) (Keeper, error)
}

// Keeper is the run a taker takes an artifact from: the latest of the keeping job at the taker's commit.
type Keeper struct {
	// Number is the run's; 0 when the job has no run at the commit.
	Number int64
	State  jobs.State
	// Size is the kept archive's, in bytes; 0 when the run kept none of that name.
	Size int64
}

// Standing is where a taker of artifact, which job keeps, stands with k: wait names the run it waits for, and refusal
// says why k gives it none. Both are empty when k kept it. A run and a delivery's image root take by it alike.
func (k Keeper) Standing(job, artifact string) (wait, refusal string) {
	switch {
	case k.State.Active():
		return fmt.Sprintf("waits for run #%d of job %s, which keeps artifact %s", k.Number, job, artifact), ""
	case k.State == jobs.StateSucceeded && k.Size > 0:
		return "", ""
	case k.Number == 0:
		return "", fmt.Sprintf("it takes artifact %s, and job %s has no run of this commit", artifact, job)
	case k.State == jobs.StateSucceeded:
		return "", fmt.Sprintf("it takes artifact %s, and run #%d of job %s kept none", artifact, k.Number, job)
	}
	return "", fmt.Sprintf("it takes artifact %s, and run #%d of job %s %s", artifact, k.Number, job, k.State)
}

// takeRetry is how long a run waits before it looks again at the run it takes an artifact from.
const takeRetry = 5 * time.Second

// takes finds the artifacts the run takes, each with the run that kept it and its size. wait says which run it waits
// for, when one hasn't ended, and refusal why it can't start: a required artifact wasn't kept.
func (s *Service) takes(ctx context.Context, run Run) (taken []jobs.TakenArtifact, wait, refusal string, err error) {
	for _, t := range run.Definition.Takes {
		if s.artifactStore == nil {
			return nil, "", "this installation keeps no artifacts", nil
		}
		k, err := s.artifactStore.Keeper(ctx, run.RepoID, run.SHA, t.Job, t.Name)
		if err != nil {
			return nil, "", "", fmt.Errorf("finding the run that keeps artifact %s for run %s: %w", t.Name, run.ID, err)
		}
		switch wait, refusal := k.Standing(t.Job, t.Name); {
		case wait != "":
			return nil, wait, "", nil
		case refusal == "":
			t.RunNumber, t.Size = k.Number, k.Size
		case t.Required:
			return nil, "", refusal, nil
		}
		taken = append(taken, t)
	}
	return taken, "", "", nil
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
