package publicationtest

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/publication"
)

// AddLogFinding records a log finding as it stands, found at Now unless it says when, and answers it.
func (s *Store) AddLogFinding(f publication.LogFinding) publication.LogFinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.ID == uuid.Nil {
		f.ID = uuid.New()
	}
	if f.Version == 0 {
		f.Version = 1
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = s.Now
	}
	s.LogFound = append(s.LogFound, f)
	return f
}

// LogFindings lists the repository's log findings, or with a run number its run's, newest first, from before.
func (s *Store) LogFindings(_ context.Context, orgID, repoID uuid.UUID, runNumber int64, before publication.Cursor, limit int) (
	[]publication.LogFinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []publication.LogFinding
	for _, f := range s.LogFound {
		if f.OrgID != orgID || f.RepoID != repoID || (runNumber != 0 && f.RunNumber != runNumber) {
			continue
		}
		if !before.CreatedAt.IsZero() && !f.CreatedAt.Before(before.CreatedAt) &&
			(!f.CreatedAt.Equal(before.CreatedAt) || f.ID.String() >= before.ID.String()) {
			continue
		}
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b publication.LogFinding) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID.String(), a.ID.String()))
	})
	return out[:min(len(out), limit)], nil
}

// logFinding finds the index of the log finding with id among LogFound, or -1.
func (s *Store) logFinding(id uuid.UUID) int {
	return slices.IndexFunc(s.LogFound, func(f publication.LogFinding) bool { return f.ID == id })
}

// LogFinding finds a log finding.
func (s *Store) LogFinding(_ context.Context, id uuid.UUID) (publication.LogFinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.logFinding(id)
	if i < 0 {
		return publication.LogFinding{}, publication.ErrNotFound
	}
	return s.LogFound[i], nil
}

// DecideLogFinding records the decision on the log finding and its reason if it is still at version.
func (s *Store) DecideLogFinding(_ context.Context, actor, id uuid.UUID, version int64, d publication.Decision, reason string) (
	publication.LogFinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return publication.LogFinding{}, s.Fail
	}
	i := s.logFinding(id)
	if i < 0 {
		return publication.LogFinding{}, publication.ErrNotFound
	}
	f := &s.LogFound[i]
	if version != publication.AnyVersion && f.Version != version {
		return publication.LogFinding{}, publication.ErrChanged
	}
	f.Decision, f.Reason, f.DecidedBy, f.DecidedAt = d, reason, actor, s.Now
	if d == publication.DecisionOpen {
		f.DecidedBy, f.DecidedAt = uuid.Nil, time.Time{}
	}
	f.Version++
	s.Events = append(s.Events, "log_finding.decided")
	return *f, nil
}

// KeepLogFindings records the run's log findings, but those it holds already: the same rule or stored secret in the
// same container's log.
func (s *Store) KeepLogFindings(_ context.Context, orgID, repoID, runID uuid.UUID, findings []publication.LogFinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return s.Fail
	}
	for _, f := range findings {
		if slices.ContainsFunc(s.LogFound, func(kept publication.LogFinding) bool {
			return kept.RunID == runID && kept.Container == f.Container && kept.Rule == f.Rule && kept.SecretID == f.SecretID
		}) {
			continue
		}
		f.ID, f.OrgID, f.RepoID, f.RunID, f.CreatedAt, f.Version = uuid.New(), orgID, repoID, runID, s.Now, 1
		s.LogFound = append(s.LogFound, f)
	}
	return nil
}
