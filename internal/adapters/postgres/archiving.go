package postgres

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/git"
)

var _ git.ArchiveStore = (*GitStore)(nil)

// DueBranches lists at most perRepository of each live repository's branches that its archive policy names at now
// (git.ArchiveStore).
func (s *GitStore) DueBranches(ctx context.Context, now time.Time, perRepository int) ([]git.DueBranch, error) {
	rows, err := s.db.Everywhere(maintenance).DueBranches(ctx, int64(perRepository), nil, now)
	if err != nil {
		return nil, fmt.Errorf("finding the branches to archive: %w", err)
	}
	return dueBranches(rows), nil
}

// MergedDue lists those of the branches a push merged that their repository's archive policy names at now
// (git.ArchiveStore).
func (s *GitStore) MergedDue(ctx context.Context, pushID uuid.UUID, now time.Time) ([]git.DueBranch, error) {
	rows, err := s.db.Everywhere(pushQueue).DueBranches(ctx, math.MaxInt64, &pushID, now)
	if err != nil {
		return nil, fmt.Errorf("finding the branches push %s merged to archive: %w", pushID, err)
	}
	return dueBranches(rows), nil
}

// dueBranches is the domain's view of DueBranches' rows.
func dueBranches(rows []queries.DueBranchesRow) []git.DueBranch {
	out := make([]git.DueBranch, 0, len(rows))
	for _, r := range rows {
		out = append(out, git.DueBranch{RepoID: r.RepoID, Branch: r.Name, Head: r.Head, Cause: git.ArchiveCause(r.Cause)})
	}
	return out
}
