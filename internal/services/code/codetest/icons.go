package codetest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
)

// IconSpend is a call of an organization's model that picked a repository's icon, as a Store recorded it.
type IconSpend struct {
	OrgID, RepoID uuid.UUID
	Model         code.IconModel
	Usage         agents.Usage
	Cost          agents.USD
}

// IconsDue lists at most limit of Mains, each repository with main's head, what Icons holds for it and its
// organization's default model in IconModels, whose icon is due: Icons holds none at that head, or its README was read
// but that model didn't pick it. A repository in IconsFailed isn't due.
func (s *Store) IconsDue(_ context.Context, limit int) ([]code.IconDue, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.IconDue
	for _, d := range s.Mains {
		found, ok := s.Icons[d.RepoID]
		d.Found, d.DefaultModel = found, ""
		if m, has := s.IconModels[d.OrgID]; has {
			d.DefaultModel = m.String()
		}
		due := !ok || found.Commit != d.Head || (found.README != "" && found.PickedBy != d.DefaultModel)
		if due && !s.IconsFailed[d.RepoID] && len(out) < limit {
			out = append(out, d)
		}
	}
	return out, nil
}

// SetIcon records what was found for the repository in Icons, and takes it out of IconsFailed.
func (s *Store) SetIcon(_ context.Context, _, repoID uuid.UUID, found code.IconFound) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.Icons == nil {
		s.Icons = map[uuid.UUID]code.IconFound{}
	}
	s.Icons[repoID] = found
	delete(s.IconsFailed, repoID)
	return nil
}

// MarkIconFailed records the repository in IconsFailed.
func (s *Store) MarkIconFailed(_ context.Context, _, repoID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.IconsFailed == nil {
		s.IconsFailed = map[uuid.UUID]bool{}
	}
	s.IconsFailed[repoID] = true
	return nil
}

// IconModel finds the organization's default model in IconModels.
func (s *Store) IconModel(_ context.Context, orgID uuid.UUID) (code.IconModel, bool, error) {
	if s.Fail != nil {
		return code.IconModel{}, false, s.Fail
	}
	m, ok := s.IconModels[orgID]
	return m, ok, nil
}

// RecordIconSpend records the call in IconSpends.
func (s *Store) RecordIconSpend(_ context.Context, orgID, repoID uuid.UUID, m code.IconModel, u agents.Usage, cost agents.USD) error {
	if s.Fail != nil {
		return s.Fail
	}
	s.IconSpends = append(s.IconSpends, IconSpend{OrgID: orgID, RepoID: repoID, Model: m, Usage: u, Cost: cost})
	return nil
}
