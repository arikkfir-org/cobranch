package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
)

// IconsDue lists at most limit repositories whose icon is due to be picked again, each with main's head, what was last
// found for it and its organization's default model now (code.IconStore).
func (s *CodeStore) IconsDue(ctx context.Context, limit int) ([]code.IconDue, error) {
	rows, err := s.db.Everywhere("the Git servers' icons, across organizations").IconsDue(ctx, int32(min(limit, 1000))) //nolint:gosec // at most 1000
	if err != nil {
		return nil, fmt.Errorf("listing the repositories whose icons are due: %w", err)
	}
	out := make([]code.IconDue, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.IconDue{OrgID: r.OrgID, RepoID: r.RepoID, Head: r.Head, DefaultModel: r.DefaultModel,
			Found: code.IconFound{README: r.Readme, Icon: r.Icon, PickedBy: r.PickedBy}})
	}
	return out, nil
}

// SetIcon records what was found at the commit of main that found names, of the organization's repository
// (code.IconStore).
func (s *CodeStore) SetIcon(ctx context.Context, orgID, repoID uuid.UUID, found code.IconFound) error {
	err := s.db.In(orgID).SetRepositoryIcon(ctx, queries.SetRepositoryIconParams{RepoID: repoID, OrgID: orgID, Sha: found.Commit,
		Readme: found.README, Icon: found.Icon, PickedBy: found.PickedBy})
	if err != nil {
		return fmt.Errorf("recording the icon of repository %s: %w", repoID, err)
	}
	return nil
}

// MarkIconFailed records that picking the organization's repository's icon failed now (code.IconStore).
func (s *CodeStore) MarkIconFailed(ctx context.Context, orgID, repoID uuid.UUID) error {
	if err := s.db.In(orgID).MarkIconFailed(ctx, repoID, orgID); err != nil {
		return fmt.Errorf("recording that the icon of repository %s failed: %w", repoID, err)
	}
	return nil
}

// IconModel finds the organization's default model, with the secret that holds its provider's key and its prices;
// false when it has none, or no longer has its provider (code.IconStore).
func (s *CodeStore) IconModel(ctx context.Context, orgID uuid.UUID) (code.IconModel, bool, error) {
	r, err := s.db.In(orgID).IconModel(ctx, orgID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return code.IconModel{}, false, nil
	case err != nil:
		return code.IconModel{}, false, fmt.Errorf("finding the default model of organization %s: %w", orgID, err)
	}
	return code.IconModel{Provider: r.Provider, Model: r.Model, SecretID: orNil(r.SecretID), Prices: r.Prices}, true, nil
}

// RecordIconSpend records what a call of the organization's model that picked its repository's icon read, wrote and
// cost (code.IconStore).
func (s *CodeStore) RecordIconSpend(ctx context.Context, orgID, repoID uuid.UUID, m code.IconModel, u agents.Usage, cost agents.USD) error {
	err := s.db.In(orgID).InsertIconSpend(ctx, queries.InsertIconSpendParams{ID: uuid.New(), OrgID: orgID, RepoID: &repoID,
		Provider: m.Provider, Model: m.Model, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens, Cost: int64(cost)})
	if err != nil {
		return fmt.Errorf("recording what picking the icon of repository %s cost: %w", repoID, err)
	}
	return nil
}
