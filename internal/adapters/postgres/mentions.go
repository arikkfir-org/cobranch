package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// MentionStore finds the people and agents of an organization that its texts mention by their @usernames, and the
// branches they cite by their numbers (code.Mentions), for the Markdown renderer.
type MentionStore struct {
	db *DB
}

// NewMentionStore returns the mentions' store on pool's database.
func NewMentionStore(pool *pgxpool.Pool) *MentionStore {
	return &MentionStore{db: newDB(pool)}
}

var _ code.Mentions = (*MentionStore)(nil)

// Mentionable answers who of usernames are organization orgID's members and agents, in the organization's scope: a
// visitor's request reads them as a member's does, since what a visitor reads names them already.
func (s *MentionStore) Mentionable(ctx context.Context, orgID uuid.UUID, usernames []string) ([]code.Mention, error) {
	rows, err := s.db.In(orgID).MentionablePrincipals(ctx, usernames, orgID)
	if err != nil {
		return nil, fmt.Errorf("finding the mentioned of organization %s: %w", orgID, err)
	}
	out := make([]code.Mention, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.Mention{ID: r.ID, Kind: auth.Kind(r.Kind), Username: r.Username, DisplayName: r.DisplayName})
	}
	return out, nil
}

// CitedBranches answers which of numbers are of a branch of organization orgID's repository of slug repo, live or
// archived. A visitor finds those of a public repository alone.
func (s *MentionStore) CitedBranches(ctx context.Context, orgID uuid.UUID, repo string, numbers []int32) ([]code.CitedBranch, error) {
	rows, err := s.db.In(orgID).BranchesNumbered(ctx, orgID, repo, numbers)
	if err != nil {
		return nil, fmt.Errorf("finding the cited branches of repository %s of organization %s: %w", repo, orgID, err)
	}
	out := make([]code.CitedBranch, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.CitedBranch{Number: r.Number, Name: r.Name})
	}
	return out, nil
}
