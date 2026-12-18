package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
)

// IconsDue lists at most limit repositories whose main moved past the commit their icon was last worked out at, or
// whose icon never was, each with main's head (code.IconStore).
func (s *CodeStore) IconsDue(ctx context.Context, limit int) ([]code.IconDue, error) {
	rows, err := s.db.Everywhere("the Git servers' icons, across organizations").IconsDue(ctx, int32(min(limit, 1000))) //nolint:gosec // at most 1000
	if err != nil {
		return nil, fmt.Errorf("listing the repositories whose icons are due: %w", err)
	}
	out := make([]code.IconDue, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.IconDue{OrgID: r.OrgID, RepoID: r.RepoID, Head: r.Head})
	}
	return out, nil
}

// SetIcon records the icon found at commit, main's head, of the organization's repository: its path, or "" for none
// (code.IconStore).
func (s *CodeStore) SetIcon(ctx context.Context, orgID, repoID uuid.UUID, commit, path string) error {
	err := s.db.In(orgID).SetRepositoryIcon(ctx, queries.SetRepositoryIconParams{RepoID: repoID, OrgID: orgID, Sha: commit, Path: path})
	if err != nil {
		return fmt.Errorf("recording the icon of repository %s: %w", repoID, err)
	}
	return nil
}
