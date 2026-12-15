// Package reviewerstest holds a fake of the reviewers domain's store, for the tests of its service and of the adapters
// that serve it: a Store in memory, whose repositories' organizations and the grants the authorizer reads are an
// orgstest.Store's.
package reviewerstest

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/reviewers"
)

// Store is a reviewers.Store in memory. Fail, when set, fails every write.
type Store struct {
	Orgs      *orgstest.Store
	Reviewers map[uuid.UUID]reviewers.Reviewer
	// OrgAgents are each organization's own agents; RepoAgents each repository's, which come first by name.
	OrgAgents  map[uuid.UUID][]agents.Principal
	RepoAgents map[uuid.UUID][]agents.Principal
	// Slugs are the repositories' slugs, and Declared the reviewers each one's main /cobranch.yaml declares.
	Slugs    map[uuid.UUID]string
	Declared map[uuid.UUID][]reviewers.Declared
	Events   []string
	Fail     error
	// Now is the time the store writes, a second later each time.
	Now time.Time
}

var _ reviewers.Store = (*Store)(nil)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Reviewers: map[uuid.UUID]reviewers.Reviewer{}, OrgAgents: map[uuid.UUID][]agents.Principal{},
		RepoAgents: map[uuid.UUID][]agents.Principal{}, Slugs: map[uuid.UUID]string{}, Declared: map[uuid.UUID][]reviewers.Declared{},
		Now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
}

// Add records a reviewer as it stands, at version 1 unless it names one.
func (s *Store) Add(r reviewers.Reviewer) {
	if r.Version == 0 {
		r.Version = 1
	}
	s.Reviewers[r.ID] = r
}

// List lists the organization's reviewers, oldest first.
func (s *Store) List(_ context.Context, orgID uuid.UUID) ([]reviewers.Reviewer, error) {
	out := []reviewers.Reviewer{}
	for _, r := range s.Reviewers {
		if r.OrgID == orgID {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b reviewers.Reviewer) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

// Get finds one of the organization's reviewers.
func (s *Store) Get(_ context.Context, orgID, id uuid.UUID) (reviewers.Reviewer, error) {
	r, ok := s.Reviewers[id]
	if !ok || r.OrgID != orgID {
		return reviewers.Reviewer{}, reviewers.ErrNotFound
	}
	return r, nil
}

// orgAgent finds the organization's own agent of the username, in any case.
func (s *Store) orgAgent(orgID uuid.UUID, username string) (agents.Principal, error) {
	i := slices.IndexFunc(s.OrgAgents[orgID], func(a agents.Principal) bool { return strings.EqualFold(a.Username, username) })
	if i < 0 {
		return agents.Principal{}, reviewers.ErrNoSuchAgent
	}
	return s.OrgAgents[orgID][i], nil
}

// tick is the time of the store's next write.
func (s *Store) tick() time.Time {
	s.Now = s.Now.Add(time.Second)
	return s.Now
}

// Create writes a reviewer of the organization's own agent of in's name.
func (s *Store) Create(_ context.Context, actor, orgID, id uuid.UUID, in reviewers.Input) (reviewers.Reviewer, error) {
	if s.Fail != nil {
		return reviewers.Reviewer{}, s.Fail
	}
	agent, err := s.orgAgent(orgID, in.Agent)
	if err != nil {
		return reviewers.Reviewer{}, err
	}
	at := s.tick()
	r := reviewers.Reviewer{ID: id, OrgID: orgID, Agent: agent, Required: in.Required, Rules: in.Rules, Version: 1, CreatedBy: actor, CreatedAt: at,
		UpdatedBy: actor, UpdatedAt: at}
	s.Reviewers[id] = r
	s.Events = append(s.Events, "reviewer.created")
	return r, nil
}

// locked is one of the organization's reviewers if it is at version.
func (s *Store) locked(orgID, id uuid.UUID, version int64) (reviewers.Reviewer, error) {
	r, ok := s.Reviewers[id]
	switch {
	case !ok || r.OrgID != orgID:
		return reviewers.Reviewer{}, reviewers.ErrNotFound
	case version != reviewers.AnyVersion && r.Version != version:
		return reviewers.Reviewer{}, reviewers.ErrChanged
	}
	return r, nil
}

// Update replaces what in sets of one of the organization's reviewers, if it is still at version.
func (s *Store) Update(_ context.Context, actor, orgID, id uuid.UUID, version int64, in reviewers.Input) (reviewers.Reviewer, error) {
	if s.Fail != nil {
		return reviewers.Reviewer{}, s.Fail
	}
	r, err := s.locked(orgID, id, version)
	if err != nil {
		return reviewers.Reviewer{}, err
	}
	if r.Agent, err = s.orgAgent(orgID, in.Agent); err != nil {
		return reviewers.Reviewer{}, err
	}
	r.Required, r.Rules, r.Version, r.UpdatedBy, r.UpdatedAt = in.Required, in.Rules, r.Version+1, actor, s.tick()
	s.Reviewers[id] = r
	s.Events = append(s.Events, "reviewer.changed")
	return r, nil
}

// Delete deletes one of the organization's reviewers, if it is still at version.
func (s *Store) Delete(_ context.Context, _, orgID, id uuid.UUID, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	if _, err := s.locked(orgID, id, version); err != nil {
		return err
	}
	delete(s.Reviewers, id)
	s.Events = append(s.Events, "reviewer.deleted")
	return nil
}

// RepositorySlugs lists the slugs of those of ids that are the organization's repositories with a slug, in order.
func (s *Store) RepositorySlugs(_ context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]string, error) {
	out := []string{}
	for _, id := range ids {
		if slug, ok := s.Slugs[id]; ok && s.Orgs.Repos[id] == orgID {
			out = append(out, slug)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Repository reads the slug of the organization's repository and the reviewers its main /cobranch.yaml declares.
func (s *Store) Repository(_ context.Context, orgID, repoID uuid.UUID) (string, []reviewers.Declared, error) {
	slug, ok := s.Slugs[repoID]
	if !ok || s.Orgs.Repos[repoID] != orgID {
		return "", nil, reviewers.ErrNotFound
	}
	return slug, s.Declared[repoID], nil
}

// AgentsNamed finds the agents of names, the repository's own before its organization's.
func (s *Store) AgentsNamed(_ context.Context, repoID uuid.UUID, names []string) (map[string]agents.Principal, error) {
	out := map[string]agents.Principal{}
	for _, list := range [][]agents.Principal{s.OrgAgents[s.Orgs.Repos[repoID]], s.RepoAgents[repoID]} {
		for _, a := range list {
			if key := strings.ToLower(a.DisplayName); slices.Contains(names, key) {
				out[key] = a
			}
		}
	}
	return out, nil
}
