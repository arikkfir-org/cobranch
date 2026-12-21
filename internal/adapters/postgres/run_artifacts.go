package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/runner"
)

// RegisterRunArtifact records an artifact its run is about to upload: code.ErrArtifactKept once it is kept
// (code.Store).
func (s *CodeStore) RegisterRunArtifact(ctx context.Context, runID uuid.UUID, a code.RunArtifact) error {
	n, err := s.db.Of(JobRuns, runID).RegisterRunArtifact(ctx, queries.RegisterRunArtifactParams{RunID: runID, Name: a.Name, SizeBytes: a.Size,
		SaveOnFailures: a.SaveOnFailures})
	if err != nil {
		return fmt.Errorf("registering run %s's artifact %s: %w", runID, a.Name, err)
	}
	if n == 0 {
		return code.ErrArtifactKept
	}
	return nil
}

// RunArtifacts lists a run's artifacts by name: those kept, or those not yet (code.Store).
func (s *CodeStore) RunArtifacts(ctx context.Context, runID uuid.UUID, kept bool) ([]code.RunArtifact, error) {
	rows, err := s.db.Of(JobRuns, runID).RunArtifacts(ctx, runID, kept)
	if err != nil {
		return nil, fmt.Errorf("listing run %s's artifacts: %w", runID, err)
	}
	out := make([]code.RunArtifact, len(rows))
	for i, r := range rows {
		out[i] = code.RunArtifact{Name: r.Name, Size: r.SizeBytes, SaveOnFailures: r.SaveOnFailures, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

// PendingArtifacts lists the artifacts a run registered that aren't kept (runner.ArtifactStore).
func (s *RunStore) PendingArtifacts(ctx context.Context, runID uuid.UUID) ([]runner.Artifact, error) {
	rows, err := s.db.Everywhere(controllerQueues).RunArtifacts(ctx, runID, false)
	if err != nil {
		return nil, fmt.Errorf("listing run %s's artifacts: %w", runID, err)
	}
	out := make([]runner.Artifact, len(rows))
	for i, r := range rows {
		out[i] = runner.Artifact{Name: r.Name, Size: r.SizeBytes, SaveOnFailures: r.SaveOnFailures}
	}
	return out, nil
}

// SettleArtifact keeps a run's artifact, or forgets it (runner.ArtifactStore).
func (s *RunStore) SettleArtifact(ctx context.Context, runID uuid.UUID, name string, kept bool) error {
	q := s.db.Everywhere(controllerQueues)
	if kept {
		return wrapIf(q.KeepRunArtifact(ctx, runID, name), "keeping the artifact")
	}
	return wrapIf(q.DeleteRunArtifact(ctx, runID, name), "forgetting the artifact")
}

// ExpireArtifacts forgets the artifacts registered before before, and counts them: maintenance deletes their archives.
func (s *RunStore) ExpireArtifacts(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.db.Everywhere(maintenance).DeleteRunArtifactsBefore(ctx, before)
	return n, wrapIf(err, "forgetting the expired artifacts")
}
