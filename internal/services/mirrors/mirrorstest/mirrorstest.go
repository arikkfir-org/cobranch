// Package mirrorstest holds a fake of the mirrors domain's port, for the tests of its service and of the adapters
// that serve it: a Store in memory over an orgstest.Store, which keeps the repositories, the secrets and the grants
// the authorizer reads.
package mirrorstest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// Store is a mirrors.Store in memory. Its repositories, secrets and grants are Orgs', so one authorizer over Orgs
// reads what it grants. Fail, when set, fails every write, and BeforeChange, when set, runs as each Change starts, as
// what else changes a mirror between its read and its write does.
type Store struct {
	Orgs *orgstest.Store
	// Mirrors holds the mirrors in the order they were added.
	Mirrors      []mirrors.Mirror
	Events       []string
	Fail         error
	BeforeChange func()
	// Plans holds the plan each waiting mirror waits on.
	Plans map[uuid.UUID]mirrors.AwaitedPlan
	// History holds each mirror's past syncs, newest first.
	History map[uuid.UUID][]mirrors.PastSync
	// Now is the time the store writes.
	Now time.Time
	// Allowed is what the installation allows of mirrors.
	Allowed mirrors.Policy
}

var _ mirrors.Store = (*Store)(nil)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
}

// Add records a mirror as it stands.
func (s *Store) Add(m mirrors.Mirror) {
	if m.Version == 0 {
		m.Version = 1
	}
	s.Mirrors = append(s.Mirrors, m)
}

// List lists the repository's mirrors, oldest first.
func (s *Store) List(_ context.Context, orgID, repoID uuid.UUID) ([]mirrors.Mirror, error) {
	var out []mirrors.Mirror
	for _, m := range s.Mirrors {
		if m.OrgID == orgID && m.RepoID == repoID {
			out = append(out, m)
		}
	}
	return out, nil
}

// index finds the mirror with id among Mirrors, or -1.
func (s *Store) index(id uuid.UUID) int {
	return slices.IndexFunc(s.Mirrors, func(m mirrors.Mirror) bool { return m.ID == id })
}

// Get finds a mirror.
func (s *Store) Get(_ context.Context, id uuid.UUID) (mirrors.Mirror, error) {
	i := s.index(id)
	if i < 0 {
		return mirrors.Mirror{}, mirrors.ErrNotFound
	}
	return s.Mirrors[i], nil
}

// Credential finds a secret of the organization's among Orgs'.
func (s *Store) Credential(_ context.Context, orgID, secretID uuid.UUID) (mirrors.Credential, error) {
	place, ok := s.Orgs.Secrets[secretID]
	if !ok || place[0] != orgID {
		return mirrors.Credential{}, mirrors.ErrNotFound
	}
	return mirrors.Credential{ID: secretID, RepoID: place[1]}, nil
}

// taken reports whether another mirror of m's repository is on its remote.
func (s *Store) taken(m mirrors.Mirror) bool {
	return slices.ContainsFunc(s.Mirrors, func(other mirrors.Mirror) bool {
		return other.ID != m.ID && other.RepoID == m.RepoID && other.URL == m.URL
	})
}

// Policy answers what the installation allows of mirrors: Allowed.
func (s *Store) Policy(context.Context) (mirrors.Policy, error) {
	return s.Allowed, nil
}

// Create writes the mirror and, when granted, grants its principal Secret reader on its secret.
func (s *Store) Create(ctx context.Context, actor uuid.UUID, m mirrors.Mirror, granted bool, limit int) (mirrors.Mirror, error) {
	list, _ := s.List(ctx, m.OrgID, m.RepoID)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case s.Orgs.Repos[m.RepoID] != m.OrgID:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case len(list) >= limit:
		return mirrors.Mirror{}, mirrors.ErrTooMany
	case s.taken(m):
		return mirrors.Mirror{}, mirrors.ErrURLTaken
	}
	m.Version, m.CreatedBy, m.CreatedAt, m.UpdatedBy, m.UpdatedAt = 1, actor, s.Now, actor, s.Now
	m.State, m.Sync, m.Protection = mirrors.StateActive, mirrors.SyncPending, mirrors.ProtectionUnverified
	s.Mirrors = append(s.Mirrors, m)
	if granted {
		s.Orgs.Grant(m.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, m.SecretID)
	}
	s.Events = append(s.Events, "mirror.created")
	return m, nil
}

// Change writes what m sets of the mirror, and with a new aim takes its principal's grants and, with GrantMade,
// grants it its secret.
func (s *Store) Change(_ context.Context, actor uuid.UUID, version int64, m mirrors.Mirror, grant mirrors.Grant) (mirrors.Mirror, error) {
	if s.BeforeChange != nil {
		s.BeforeChange()
	}
	i := s.index(m.ID)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case i < 0:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case version != mirrors.AnyVersion && version != s.Mirrors[i].Version:
		return mirrors.Mirror{}, mirrors.ErrChanged
	case s.taken(m):
		return mirrors.Mirror{}, mirrors.ErrURLTaken
	}
	out := s.Mirrors[i]
	if out.URL != m.URL {
		out.SyncedAt, out.CheckedAt, out.Protection, out.ProtectionReason = time.Time{}, time.Time{}, mirrors.ProtectionUnverified, ""
	}
	out.URL, out.Username, out.SecretID, out.SSHHostKey, out.CACertificate = m.URL, m.Username, m.SecretID, m.SSHHostKey, m.CACertificate
	out.Visibility, out.OnDrift, out.State = m.Visibility, m.OnDrift, m.State
	out.Version, out.UpdatedBy, out.UpdatedAt = out.Version+1, actor, s.Now
	if grant != mirrors.GrantKept {
		out.Sync, out.SyncReason = mirrors.SyncPending, ""
		s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == out.PrincipalID && g.Scope == auth.ScopeSecret })
	}
	if grant == mirrors.GrantMade {
		s.Orgs.Grant(out.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, out.SecretID)
	}
	s.Mirrors[i] = out
	s.Events = append(s.Events, "mirror.changed")
	return out, nil
}

// Delete deletes the mirror and the grants its principal holds.
func (s *Store) Delete(_ context.Context, _ uuid.UUID, id uuid.UUID, version int64) error {
	i := s.index(id)
	switch {
	case s.Fail != nil:
		return s.Fail
	case i < 0:
		return mirrors.ErrNotFound
	case version != mirrors.AnyVersion && version != s.Mirrors[i].Version:
		return mirrors.ErrChanged
	}
	principalID := s.Mirrors[i].PrincipalID
	s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == principalID })
	s.Mirrors = slices.Delete(s.Mirrors, i, i+1)
	s.Events = append(s.Events, "mirror.deleted")
	return nil
}

// Syncs lists the mirror's history from History, which holds it newest first, from before.
func (s *Store) Syncs(_ context.Context, id uuid.UUID, before mirrors.SyncCursor, limit int) ([]mirrors.PastSync, error) {
	list := s.History[id]
	if i := slices.IndexFunc(list, func(p mirrors.PastSync) bool { return p.ID == before.ID }); i >= 0 {
		list = list[i+1:]
	}
	return list[:min(len(list), limit)], nil
}

// Plan reads the plan the mirror waits on.
func (s *Store) Plan(_ context.Context, id uuid.UUID) (mirrors.AwaitedPlan, error) {
	if s.index(id) < 0 {
		return mirrors.AwaitedPlan{}, mirrors.ErrNotFound
	}
	return s.Plans[id], nil
}

// Sync makes the mirror due, and a waiting one active when planID is its plan's.
func (s *Store) Sync(_ context.Context, actor uuid.UUID, id uuid.UUID, planID string) (mirrors.Mirror, error) {
	i := s.index(id)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case i < 0:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case s.Mirrors[i].State == mirrors.StatePaused:
		return mirrors.Mirror{}, mirrors.ErrPaused
	case s.Mirrors[i].State == mirrors.StateWaiting && s.Plans[id].ID != planID:
		return mirrors.Mirror{}, mirrors.ErrPlanChanged
	}
	delete(s.Plans, id)
	m := &s.Mirrors[i]
	m.State, m.Sync, m.SyncReason, m.UpdatedBy, m.UpdatedAt = mirrors.StateActive, mirrors.SyncPending, "", actor, s.Now
	m.Version++
	s.Events = append(s.Events, "mirror.sync_requested")
	return *m, nil
}
