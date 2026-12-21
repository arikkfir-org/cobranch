package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/runner"
)

// RegisterRunArtifact records an artifact its run, of organization orgID, is about to upload: code.ErrArtifactKept
// once it is kept, and a *limits.ExceededError when l's limits of run artifacts leave it no room (code.Store).
func (s *CodeStore) RegisterRunArtifact(ctx context.Context, orgID, runID uuid.UUID, a code.RunArtifact, l limits.Limits) error {
	params := queries.RegisterRunArtifactParams{RunID: runID, Name: a.Name, SizeBytes: a.Size, SaveOnFailures: a.SaveOnFailures}
	if a.Retention > 0 {
		params.RetentionSeconds = new(int32(a.Retention / time.Second))
	}
	scope := s.db.Of(JobRuns, runID)
	if l.RunArtifactsTotal > 0 {
		scope = s.db.Everywhere(artifactsTotal)
	}
	what := fmt.Sprintf("registering run %s's artifact %s", runID, a.Name)
	return scope.Transact(ctx, what, uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		// The organization's lock first, then the installation's: one order, so no two registrations deadlock.
		if err := errors.Join(weighArtifact(ctx, q, limits.KindRunArtifacts, &orgID, l.RunArtifactsPerOrganization, params),
			weighArtifact(ctx, q, limits.KindRunArtifactsTotal, nil, l.RunArtifactsTotal, params)); err != nil {
			return err
		}
		n, err := q.RegisterRunArtifact(ctx, params)
		if err == nil && n == 0 {
			err = code.ErrArtifactKept
		}
		return err
	})
}

// weighArtifact refuses, with a *limits.ExceededError, an archive that would bring those registered over limit, the
// organization's or with no organization everyone's; 0 caps nothing. It sums them under the limit's lock, which every
// registration there takes, so two can't both fit on one sum.
func weighArtifact(ctx context.Context, q *queries.Queries, kind limits.Kind, orgID *uuid.UUID, limit int64, a queries.RegisterRunArtifactParams) error {
	if limit == 0 {
		return nil
	}
	var subject uuid.UUID
	if orgID != nil {
		subject = *orgID
	}
	if err := lockLimit(ctx, q, kind, subject); err != nil {
		return err
	}
	usedBytes, err := q.RunArtifactsBytes(ctx, orgID, a.RunID, a.Name)
	if err != nil {
		return fmt.Errorf("summing the run artifacts: %w", err)
	}
	if limits.Exceeds(limit, usedBytes, a.SizeBytes) {
		return &limits.ExceededError{Kind: kind, Limit: limit, Used: usedBytes, Adding: a.SizeBytes}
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
		out[i] = code.RunArtifact{Name: r.Name, Size: r.SizeBytes, SaveOnFailures: r.SaveOnFailures, CreatedAt: r.CreatedAt, Held: r.Held}
		if r.RetentionSeconds != nil {
			out[i].Retention = time.Duration(*r.RetentionSeconds) * time.Second
		}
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

// Keeper finds the latest run of the repository's job at a commit, and the artifact of that name it kept: none when
// the job has no run there (runner.ArtifactStore).
func (s *RunStore) Keeper(ctx context.Context, repoID uuid.UUID, sha, job, artifact string) (runner.Keeper, error) {
	row, err := s.db.Everywhere(controllerQueues).ArtifactKeeper(ctx, queries.ArtifactKeeperParams{RepoID: repoID, Sha: sha, Job: job, Artifact: artifact})
	if errors.Is(err, pgx.ErrNoRows) {
		return runner.Keeper{}, nil
	}
	if err != nil {
		return runner.Keeper{}, fmt.Errorf("finding job %s's run at %s: %w", job, sha, err)
	}
	return runner.Keeper{Number: row.Number, State: jobs.State(row.State), Size: row.SizeBytes}, nil
}

// SettleArtifact keeps a run's artifact, or forgets it (runner.ArtifactStore).
func (s *RunStore) SettleArtifact(ctx context.Context, runID uuid.UUID, name string, kept bool) error {
	q := s.db.Everywhere(controllerQueues)
	if kept {
		return wrapIf(q.KeepRunArtifact(ctx, runID, name), "keeping the artifact")
	}
	return wrapIf(q.DeleteRunArtifact(ctx, runID, name), "forgetting the artifact")
}

// UnsettledRuns finds the runs that ended with artifacts neither kept nor forgotten (runner.ArtifactStore).
func (s *RunStore) UnsettledRuns(ctx context.Context) (map[uuid.UUID]runner.Standing, error) {
	rows, err := s.db.Everywhere(controllerQueues).UnsettledRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("finding the runs with artifacts to settle: %w", err)
	}
	out := make(map[uuid.UUID]runner.Standing, len(rows))
	for _, r := range rows {
		out[r.ID] = runner.Standing{RepoID: r.RepoID, State: jobs.State(r.State)}
	}
	return out, nil
}

// ExpiredArtifact is an artifact kept past its retention.
type ExpiredArtifact struct {
	RepoID, RunID uuid.UUID
	Name          string
}

// ExpiredArtifacts lists the artifacts kept past their retention at now, which is retention for one whose job named
// none and never when that is 0, but those a delivery holds: maintenance deletes their archives, then forgets them
// with SettleArtifact.
func (s *RunStore) ExpiredArtifacts(ctx context.Context, now time.Time, retention time.Duration) ([]ExpiredArtifact, error) {
	var retentionSeconds *int32
	if retention > 0 {
		retentionSeconds = new(int32(retention / time.Second))
	}
	rows, err := s.db.Everywhere(maintenance).ExpiredRunArtifacts(ctx, retentionSeconds, now)
	if err != nil {
		return nil, fmt.Errorf("listing the expired artifacts: %w", err)
	}
	out := make([]ExpiredArtifact, len(rows))
	for i, r := range rows {
		out[i] = ExpiredArtifact(r)
	}
	return out, nil
}
