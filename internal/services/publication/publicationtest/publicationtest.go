// Package publicationtest holds a fake of the publication domain's ports, for the tests of its service, its checker
// and the adapters that serve them: a Store in memory over an orgstest.Store, which keeps the repositories and the
// grants the authorizer reads.
package publicationtest

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/publication"
)

// Store is a publication.Store, a publication.ScanStore and a publication.LogFindingKeeper in memory. Its organizations
// and repositories are Orgs'. Fail, when set, fails every write.
type Store struct {
	Orgs *orgstest.Store
	// Checks holds the checks in the order they were created, and Found each check's findings in the order found.
	Checks []publication.Check
	Found  map[uuid.UUID][]publication.Finding
	// LogFound holds the log findings in the order they were found.
	LogFound []publication.LogFinding
	// Due, Leases and Attempts are when each check is due, until when a worker holds it, and how many of its attempts
	// failed.
	Due      map[uuid.UUID]time.Time
	Leases   map[uuid.UUID]time.Time
	Attempts map[uuid.UUID]int
	Events   []string
	Fail     error
	// Now is the time the store writes and claims at.
	Now time.Time
	mu  sync.Mutex
}

var (
	_ publication.Store            = (*Store)(nil)
	_ publication.ScanStore        = (*Store)(nil)
	_ publication.LogFindingKeeper = (*Store)(nil)
)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Found: map[uuid.UUID][]publication.Finding{}, Due: map[uuid.UUID]time.Time{}, Leases: map[uuid.UUID]time.Time{},
		Attempts: map[uuid.UUID]int{}, Now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
}

// Add records a check as it stands, with its findings, and due at once if it is unfinished: one that names no sources
// reads every source of a repository's, or of an organization's own content with no repository, as one a service
// begins does.
func (s *Store) Add(c publication.Check, findings ...publication.Finding) publication.Check {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Version == 0 {
		c.Version = 1
	}
	if c.Sources == nil {
		c.Sources = slices.Clone(publication.SourcesOf(c.RepoID))
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = s.Now
	}
	s.Checks = append(s.Checks, c)
	for i := range findings {
		findings[i].CheckID = c.ID
		if findings[i].Version == 0 {
			findings[i].Version = 1
		}
	}
	s.Found[c.ID] = append(s.Found[c.ID], findings...)
	if !c.Finished() {
		s.Due[c.ID] = s.Now
	}
	return s.counted(c)
}

// counted is c with its findings counted.
func (s *Store) counted(c publication.Check) publication.Check {
	c.FindingCount, c.OpenFindingCount = len(s.Found[c.ID]), 0
	for _, f := range s.Found[c.ID] {
		if f.Decision == publication.DecisionOpen {
			c.OpenFindingCount++
		}
	}
	return c
}

// Create writes c, unless its repository, or its organization for a check of its own content, has an unfinished
// check, which it answers instead.
func (s *Store) Create(_ context.Context, actor uuid.UUID, c publication.Check) (publication.Check, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return publication.Check{}, false, s.Fail
	}
	if _, ok := s.Orgs.Orgs[c.OrgID]; !ok && c.RepoID == uuid.Nil {
		return publication.Check{}, false, publication.ErrNotFound
	}
	if org, ok := s.Orgs.Repos[c.RepoID]; c.RepoID != uuid.Nil && (!ok || org != c.OrgID) {
		return publication.Check{}, false, publication.ErrNotFound
	}
	for _, existing := range s.Checks {
		if existing.OrgID == c.OrgID && existing.RepoID == c.RepoID && !existing.Finished() {
			return s.counted(existing), false, nil
		}
	}
	c.State, c.CreatedBy, c.CreatedAt, c.Version = publication.StatePending, actor, s.Now, 1
	s.Checks = append(s.Checks, c)
	s.Due[c.ID] = s.Now
	s.Events = append(s.Events, "publication_check.started")
	return c, true, nil
}

// List lists the repository's checks, or the organization's own with the zero repoID, newest first, from before.
func (s *Store) List(_ context.Context, orgID, repoID uuid.UUID, before publication.Cursor, limit int) ([]publication.Check, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []publication.Check
	for _, c := range slices.Backward(s.Checks) {
		if c.OrgID != orgID || c.RepoID != repoID {
			continue
		}
		if !before.CreatedAt.IsZero() && !c.CreatedAt.Before(before.CreatedAt) &&
			(!c.CreatedAt.Equal(before.CreatedAt) || c.ID.String() >= before.ID.String()) {
			continue
		}
		out = append(out, s.counted(c))
	}
	slices.SortStableFunc(out, func(a, b publication.Check) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID.String(), a.ID.String()))
	})
	return out[:min(len(out), limit)], nil
}

// index finds the check with id among Checks, or -1.
func (s *Store) index(id uuid.UUID) int {
	return slices.IndexFunc(s.Checks, func(c publication.Check) bool { return c.ID == id })
}

// Get finds a check.
func (s *Store) Get(_ context.Context, id uuid.UUID) (publication.Check, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(id)
	if i < 0 {
		return publication.Check{}, publication.ErrNotFound
	}
	return s.counted(s.Checks[i]), nil
}

// Findings lists the check's findings.
func (s *Store) Findings(_ context.Context, checkID uuid.UUID) ([]publication.Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.Found[checkID]), nil
}

// finding finds the finding with id: its check and its index among the check's findings.
func (s *Store) finding(id uuid.UUID) (uuid.UUID, int) {
	for checkID, findings := range s.Found {
		if i := slices.IndexFunc(findings, func(f publication.Finding) bool { return f.ID == id }); i >= 0 {
			return checkID, i
		}
	}
	return uuid.Nil, -1
}

// Finding finds a finding.
func (s *Store) Finding(_ context.Context, id uuid.UUID) (publication.Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	checkID, i := s.finding(id)
	if i < 0 {
		return publication.Finding{}, publication.ErrNotFound
	}
	return s.Found[checkID][i], nil
}

// Decide records the decision on the finding if it is still at version.
func (s *Store) Decide(_ context.Context, actor uuid.UUID, id uuid.UUID, version int64, d publication.Decision) (publication.Finding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return publication.Finding{}, s.Fail
	}
	checkID, i := s.finding(id)
	if i < 0 {
		return publication.Finding{}, publication.ErrNotFound
	}
	f := &s.Found[checkID][i]
	if version != publication.AnyVersion && f.Version != version {
		return publication.Finding{}, publication.ErrChanged
	}
	f.Decision, f.DecidedBy, f.DecidedAt = d, actor, s.Now
	if d == publication.DecisionOpen {
		f.DecidedBy, f.DecidedAt = uuid.Nil, time.Time{}
	}
	f.Version++
	s.Events = append(s.Events, "publication_finding.decided")
	return *f, nil
}

// Claim claims the check due longest that no worker holds.
func (s *Store) Claim(_ context.Context, lease time.Duration) (publication.Claimed, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return publication.Claimed{}, false, s.Fail
	}
	best := -1
	for i, c := range s.Checks {
		due, unfinished := s.Due[c.ID]
		if c.Finished() || !unfinished || due.After(s.Now) || s.Leases[c.ID].After(s.Now) {
			continue
		}
		if best < 0 || due.Before(s.Due[s.Checks[best].ID]) {
			best = i
		}
	}
	if best < 0 {
		return publication.Claimed{}, false, nil
	}
	c := &s.Checks[best]
	if c.State == publication.StateScanning {
		s.Attempts[c.ID]++ // the worker that held it stopped before its scan ended
	}
	c.State, c.StartedAt = publication.StateScanning, s.Now
	c.Version++
	s.Leases[c.ID] = s.Now.Add(lease)
	return publication.Claimed{Check: s.counted(*c), Attempts: s.Attempts[c.ID], LeaseUntil: s.Leases[c.ID]}, true, nil
}

// Finish records how the scan of a claimed check ended, if its claim still holds.
func (s *Store) Finish(_ context.Context, claimed publication.Claimed, r publication.Result) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Fail != nil {
		return false, s.Fail
	}
	i := s.index(claimed.ID)
	if i < 0 || !s.Leases[claimed.ID].Equal(claimed.LeaseUntil) {
		return false, nil
	}
	c := &s.Checks[i]
	c.State, c.Reason, c.Version = r.State, r.Reason, c.Version+1
	delete(s.Leases, c.ID)
	delete(s.Due, c.ID)
	if r.State == publication.StatePending {
		s.Due[c.ID] = r.DueAt
	}
	if r.State != publication.StateDone {
		s.Attempts[c.ID]++
	}
	if c.Finished() {
		c.FinishedAt = s.Now
	}
	if r.Refs != nil {
		c.Refs = r.Refs
	}
	if r.State == publication.StateDone && r.Sources != nil {
		c.Sources = slices.Clone(r.Sources)
	}
	c.FileCount, c.SkippedFileCount, c.CommitCount, c.TagCount = r.FileCount, r.SkippedFileCount, r.CommitCount, r.TagCount
	c.SearchedSecretCount, c.UnsearchedSecretCount, c.Truncated = r.SearchedSecretCount, r.UnsearchedSecretCount, r.Truncated
	c.RowCounts, c.ScannedAt, c.ReaderVersion = r.RowCounts, r.ScannedAt, r.ReaderVersion
	if r.State == publication.StateDone {
		s.Found[c.ID] = append(s.Found[c.ID], r.Findings...)
	}
	return true, nil
}
