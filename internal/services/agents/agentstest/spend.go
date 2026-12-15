package agentstest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/orgs"
)

// modelKey names a model of the catalog.
type modelKey struct{ provider, model string }

// AddModel records a model in the installation's catalog, listed, at its version or 1, and makes it its organization's
// default if it is, and answers it as the organization's models list it.
func (s *Store) AddModel(m agents.Model) agents.Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.IsDefault {
		s.defaults[m.OrgID] = modelKey{m.Provider, m.Name}
	}
	orgID := m.OrgID
	m.OrgID, m.IsDefault, m.Agents, m.Listed, m.UpdatedAt, m.Version = uuid.Nil, false, nil, true, s.Now, max(m.Version, 1)
	s.catalog[modelKey{m.Provider, m.Name}] = m
	return s.orgModel(orgID, m)
}

// Unlist marks a model of the catalog as one its source no longer lists.
func (s *Store) Unlist(provider, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.catalog[modelKey{provider, name}]
	m.Listed, m.Version = false, m.Version+1
	s.catalog[modelKey{provider, name}] = m
}

// orgModel is m, a model of the catalog, as the organization's models list it: with the agents on it and whether it is
// the organization's default, under the lock.
func (s *Store) orgModel(orgID uuid.UUID, m agents.Model) agents.Model {
	m.OrgID = orgID
	m.IsDefault = m.Listed && s.defaults[orgID] == modelKey{m.Provider, m.Name}
	m.Agents = []agents.Principal{}
	for _, a := range s.agents {
		if a.OrgID == orgID && a.Provider == m.Provider && a.Model == m.Name {
			m.Agents = append(m.Agents, agents.Principal{ID: a.ID, DisplayName: a.Name})
		}
	}
	slices.SortFunc(m.Agents, func(a, b agents.Principal) int {
		return cmp.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName))
	})
	return m
}

// listsFor reports whether the organization's models list m, a model of the catalog, under the lock: of a provider it
// connected, and listed or with agents on it.
func (s *Store) listsFor(orgID uuid.UUID, m agents.Model) bool {
	if _, ok := s.providers[orgID][m.Provider]; !ok {
		return false
	}
	return m.Listed || len(s.orgModel(orgID, m).Agents) > 0
}

// pickable reports whether the organization's agents may newly run on the model of provider: the catalog lists it, and
// the organization connected provider; under the lock.
func (s *Store) pickable(orgID uuid.UUID, provider, model string) bool {
	_, connected := s.providers[orgID][provider]
	return connected && s.catalog[modelKey{provider, model}].Listed
}

// defaultModel is the organization's default model, when the catalog lists it and the organization connected its
// provider, under the lock.
func (s *Store) defaultModel(orgID uuid.UUID) (modelKey, bool) {
	k, ok := s.defaults[orgID]
	return k, ok && s.pickable(orgID, k.provider, k.model)
}

// spending is t with the most it may spend, its agent's cap, under the lock.
func (s *Store) spending(t agents.Task) agents.Task {
	t.Cap = s.agents[t.Agent.ID].Cap
	return t
}

// Models lists the catalog's models of the providers the organization connected, by provider and name, each with the
// agents on it.
func (s *Store) Models(_ context.Context, orgID uuid.UUID) ([]agents.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []agents.Model{}
	for _, m := range s.catalog {
		if s.listsFor(orgID, m) {
			out = append(out, s.orgModel(orgID, m))
		}
	}
	slices.SortFunc(out, func(a, b agents.Model) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

// Model finds one of the models Models lists.
func (s *Store) Model(_ context.Context, orgID uuid.UUID, provider, name string) (agents.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.catalog[modelKey{provider, name}]
	if !ok || !s.listsFor(orgID, m) {
		return agents.Model{}, orgs.ErrNotFound
	}
	return s.orgModel(orgID, m), nil
}

// SetDefaultModel makes one of the models Models lists the organization's default, or leaves it with none.
func (s *Store) SetDefaultModel(_ context.Context, actor, orgID uuid.UUID, provider, name string, isDefault bool, match agents.ModelMatch) (agents.Model, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := modelKey{provider, name}
	m, ok := s.catalog[k]
	if !ok || !s.listsFor(orgID, m) {
		return agents.Model{}, orgs.ErrNotFound
	}
	if err := match.Check(s.orgModel(orgID, m)); err != nil {
		return agents.Model{}, fmt.Errorf("checking model %s of %s against the one read: %w", name, provider, err)
	}
	switch {
	case isDefault && !m.Listed:
		return agents.Model{}, &orgs.ValidationError{Field: "default", Code: "model.unlisted", Message: "the catalog no longer lists this model"}
	case isDefault:
		s.defaults[orgID] = k
	case s.defaults[orgID] == k:
		delete(s.defaults, orgID)
	}
	s.Events = append(s.Events, "model.default_set "+provider+"/"+name+" by "+s.Names[actor])
	return s.orgModel(orgID, m), nil
}

// RecordSpend records a call of a task's model once per ID, priced as the store prices it, and ends the task Failed
// once it reaches its cap.
func (s *Store) RecordSpend(_ context.Context, taskID uuid.UUID, u agents.Usage) (agents.Spend, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.tasks, func(t agents.Task) bool { return t.ID == taskID })
	switch {
	case i < 0:
		return agents.Spend{}, orgs.ErrNotFound
	case !s.tasks[i].State.Active():
		return agents.Spend{}, agents.ErrEnded
	}
	t := s.spending(s.tasks[i])
	if !slices.ContainsFunc(s.calls[taskID], func(c call) bool { return c.id == u.ID }) {
		a := s.agents[t.Agent.ID]
		priced, ok := s.catalog[modelKey{a.Provider, u.Model}]
		if !ok {
			priced = s.catalog[modelKey{a.Provider, a.Model}]
		}
		cost := agents.PricesPerMillion(priced.Prices).Cost(a.Provider, u, s.Now)
		s.calls[taskID] = append(s.calls[taskID], call{id: u.ID, provider: a.Provider, model: u.Model, input: u.InputTokens, output: u.OutputTokens,
			cacheRead: u.CacheReadTokens, cacheWrite: u.CacheWriteTokens, cost: cost, at: s.Now})
		t.Spent += cost
		t.InputTokens, t.OutputTokens = t.InputTokens+u.InputTokens, t.OutputTokens+u.OutputTokens
		t.CacheReadTokens, t.CacheWriteTokens = t.CacheReadTokens+u.CacheReadTokens, t.CacheWriteTokens+u.CacheWriteTokens
	}
	out := agents.Spend{Spent: t.Spent, InputTokens: t.InputTokens, OutputTokens: t.OutputTokens, CacheReadTokens: t.CacheReadTokens,
		CacheWriteTokens: t.CacheWriteTokens, Cap: t.Cap}
	if out.Cap > 0 && out.Spent >= out.Cap {
		out.Ended = true
		t.State, t.Reason, t.EndedAt = agents.TaskFailed, agents.CapReason(out.Spent, out.Cap), s.Now
		s.capped[t.ID] = true
		t.Version++
		s.Events = append(s.Events, "task.failed "+t.Agent.DisplayName)
	}
	s.tasks[i] = t
	return out, nil
}

// call is a call of a task's model that the store recorded: its ID, its agent's provider and the model it asked, the
// tokens it read and wrote, those it read from the cache and wrote to it, what it cost and when.
type call struct {
	id                                   uuid.UUID
	provider, model                      string
	input, output, cacheRead, cacheWrite int64
	cost                                 agents.USD
	at                                   time.Time
}

// Spend reports what the organization's agents spent from since until until, as the database's queries do: each
// agent's tasks queued then and its calls then, the costliest of those tasks the viewer v describes sees, and each
// model's calls then.
func (s *Store) Spend(_ context.Context, orgID uuid.UUID, since, until time.Time, v agents.SpendVisibility) (agents.Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := func(at time.Time) bool { return !at.Before(since) && at.Before(until) }
	out := agents.Report{Since: since, Until: until, Agents: []agents.AgentSpend{}, Models: s.modelSpend(orgID, in)}
	for _, a := range s.agents {
		if a.OrgID == orgID {
			out.Agents = append(out.Agents, s.agentSpend(a, in, func(t agents.Task) bool {
				return (t.RepoID == uuid.Nil || slices.Contains(v.ReadableRepoIDs, t.RepoID)) && !slices.Contains(v.HiddenKinds, t.Kind) && !t.HiddenFrom(v.PrivateFor)
			}))
		}
	}
	slices.SortFunc(out.Agents, func(a, b agents.AgentSpend) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Agent.DisplayName), strings.ToLower(b.Agent.DisplayName)), strings.Compare(a.Agent.ID.String(), b.Agent.ID.String()))
	})
	return out, nil
}

// agentSpend is what agent a spent in a report's span, whose moments in says, its costliest task one that shown keeps,
// under the lock.
func (s *Store) agentSpend(a agents.Agent, in func(time.Time) bool, shown func(agents.Task) bool) agents.AgentSpend {
	out := agents.AgentSpend{Agent: agents.Principal{ID: a.ID, DisplayName: a.Name}, Provider: a.Provider, Model: a.Model, Cap: a.Cap}
	for _, t := range s.tasks {
		if t.Agent.ID != a.ID {
			continue
		}
		for _, c := range s.calls[t.ID] {
			if in(c.at) {
				out.Spent += c.cost
			}
		}
		if !in(t.CreatedAt) {
			continue
		}
		out.TaskCount++
		switch {
		case s.capped[t.ID]:
			out.FailedOnCap++
		case t.State.Active():
			out.ActiveTaskCount++
		}
		if shown(t) && (out.Costliest == nil || t.Spent > out.Costliest.Spent || (t.Spent == out.Costliest.Spent && t.Number > out.Costliest.Number)) {
			out.Costliest = &agents.TaskCost{Number: t.Number, Title: t.Title, Spent: t.Spent}
		}
	}
	return out
}

// modelSpend is what the calls of each model the organization's agents run on, and of each other model its tasks
// asked, cost in a report's span, whose moments in says, by provider and name, under the lock.
func (s *Store) modelSpend(orgID uuid.UUID, in func(time.Time) bool) []agents.ModelSpend {
	by := map[modelKey]*agents.ModelSpend{}
	tasks := map[modelKey]map[uuid.UUID]bool{}
	for _, a := range s.agents {
		if a.OrgID == orgID && a.Provider != "" {
			by[modelKey{a.Provider, a.Model}] = &agents.ModelSpend{Provider: a.Provider, Model: a.Model}
		}
	}
	for _, t := range s.tasks {
		for _, c := range s.calls[t.ID] {
			if t.OrgID != orgID || !in(c.at) {
				continue
			}
			k := modelKey{c.provider, c.model}
			if by[k] == nil {
				by[k] = &agents.ModelSpend{Provider: c.provider, Model: c.model}
			}
			if tasks[k] == nil {
				tasks[k] = map[uuid.UUID]bool{}
			}
			tasks[k][t.ID] = true
			m := by[k]
			m.TaskCount, m.InputTokens, m.OutputTokens, m.Spent = int64(len(tasks[k])), m.InputTokens+c.input, m.OutputTokens+c.output, m.Spent+c.cost
			m.CacheReadTokens, m.CacheWriteTokens = m.CacheReadTokens+c.cacheRead, m.CacheWriteTokens+c.cacheWrite
		}
	}
	out := []agents.ModelSpend{}
	for _, m := range by {
		out = append(out, *m)
	}
	slices.SortFunc(out, func(a, b agents.ModelSpend) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.Model, b.Model))
	})
	return out
}
