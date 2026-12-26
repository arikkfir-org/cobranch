// Package agentstest holds a fake of the agents domain's port, for the tests of its service and of the adapters that
// serve it: a Store in memory with the built-in roles.
package agentstest

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// Repository is one of an organization's repositories.
type Repository struct {
	Org  uuid.UUID
	Slug string
}

// Branch is a branch of a repository, at Head; Archived once its ref was removed, Head then the head it was archived at.
type Branch struct {
	Repo     uuid.UUID
	Name     string
	Head     string
	Archived bool
}

// Store is an agents.Store in memory. OrgRoles and RepoRoles are the roles the organizations grant at each scope;
// Repos, Branches and Threads (each thread's branch) are where tasks work; Now is the time it records changes at, and
// Events the events it recorded. It is safe for concurrent use.
type Store struct {
	mu        sync.Mutex
	agents    map[uuid.UUID]agents.Agent
	tasks     []agents.Task
	numbers   map[uuid.UUID]int64
	OrgRoles  []orgs.Role
	RepoRoles []orgs.Role
	Repos     map[uuid.UUID]Repository
	Branches  map[uuid.UUID]Branch
	Threads   map[uuid.UUID]uuid.UUID
	Names     map[uuid.UUID]string
	providers map[uuid.UUID]map[string]agents.ModelProvider
	secrets   map[uuid.UUID]Secret
	entries   map[uuid.UUID][]agents.Entry
	// catalog is the installation's model catalog, and defaults each organization's default model in it.
	catalog  map[modelKey]agents.Model
	defaults map[uuid.UUID]modelKey
	calls    map[uuid.UUID][]call
	capped   map[uuid.UUID]bool
	// OrgSlugs are the organizations' slugs, by ID.
	OrgSlugs map[uuid.UUID]string
	// IssueOf answers the key and number that name an issue a task works on, and its repository, by its ID; nil names
	// none. It reads nothing of this store.
	IssueOf func(issueID uuid.UUID) (key string, number int64, repoID uuid.UUID)
	Events  []string
	Now     time.Time
}

var _ agents.Store = (*Store)(nil)

// NewStore returns an empty Store with orgstest's organization and repository roles.
func NewStore() *Store {
	return &Store{agents: map[uuid.UUID]agents.Agent{}, numbers: map[uuid.UUID]int64{},
		OrgRoles:  []orgs.Role{orgstest.Owner, orgstest.Member, orgstest.Guest, orgstest.Manager},
		RepoRoles: []orgs.Role{orgstest.Reader, orgstest.Developer, orgstest.Maintainer, orgstest.Automation},
		Repos:     map[uuid.UUID]Repository{}, Branches: map[uuid.UUID]Branch{}, Threads: map[uuid.UUID]uuid.UUID{},
		Names: map[uuid.UUID]string{}, providers: map[uuid.UUID]map[string]agents.ModelProvider{}, secrets: map[uuid.UUID]Secret{},
		entries: map[uuid.UUID][]agents.Entry{}, OrgSlugs: map[uuid.UUID]string{}, catalog: map[modelKey]agents.Model{},
		defaults: map[uuid.UUID]modelKey{},
		calls:    map[uuid.UUID][]call{}, capped: map[uuid.UUID]bool{}}
}

// AddAgent records a, as CreateAgent would without checking its name, and answers it as the store keeps it.
func (s *Store) AddAgent(a agents.Agent) agents.Agent {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	a.CreatedAt, a.UpdatedAt, a.Version = s.Now, s.Now, max(a.Version, 1)
	a.Username = cmp.Or(a.Username, auth.SuggestUsername(a.Name, auth.MaxUsernameLength))
	s.agents[a.ID] = a
	return a
}

// KeptTasks answers every task it keeps, of every organization, oldest first.
func (s *Store) KeptTasks() []agents.Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tasks)
}

// SetState moves the organization's task of number to state, as the controller would.
func (s *Store) SetState(orgID uuid.UUID, number int64, state agents.TaskState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.task(orgID, number); i >= 0 {
		s.tasks[i].State = state
		s.tasks[i].Version++
		if !state.Active() {
			s.tasks[i].EndedAt = s.Now
		}
	}
}

// Roles lists OrgRoles or RepoRoles.
func (s *Store) Roles(_ context.Context, _ uuid.UUID, scope auth.Scope) ([]orgs.Role, error) {
	if scope == auth.ScopeRepository {
		return slices.Clone(s.RepoRoles), nil
	}
	return slices.Clone(s.OrgRoles), nil
}

// Repository answers the slug of one of the organization's repositories.
func (s *Store) Repository(_ context.Context, orgID, repoID uuid.UUID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.Repos[repoID]
	if !ok || r.Org != orgID {
		return "", orgs.ErrNotFound
	}
	return r.Slug, nil
}

// Agents lists the organization's agents by name.
func (s *Store) Agents(_ context.Context, orgID uuid.UUID) ([]agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agents.Agent
	for _, a := range s.agents {
		if a.OrgID == orgID {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b agents.Agent) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID.String(), b.ID.String()))
	})
	return out, nil
}

// Agent finds one of the organization's agents.
func (s *Store) Agent(_ context.Context, orgID, id uuid.UUID) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.agents[id]
	if !ok || a.OrgID != orgID {
		return agents.Agent{}, orgs.ErrNotFound
	}
	return a, nil
}

// taken reports whether another of the organization's agents than id has the name, in any case.
func (s *Store) taken(orgID, id uuid.UUID, name string) bool {
	for _, a := range s.agents {
		if a.OrgID == orgID && a.ID != id && strings.EqualFold(a.Name, name) {
			return true
		}
	}
	return false
}

// usernameTaken reports whether an agent other than id holds username.
func (s *Store) usernameTaken(id uuid.UUID, username string) bool {
	for _, a := range s.agents {
		if a.ID != id && a.Username == username {
			return true
		}
	}
	return false
}

// CreateAgent records a, with its name shaped to fit for its username when it names none; ErrNameTaken for a name
// taken, auth.ErrUsernameTaken for a username another agent holds.
func (s *Store) CreateAgent(_ context.Context, actor uuid.UUID, a agents.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taken(a.OrgID, a.ID, a.Name) {
		return agents.ErrNameTaken
	}
	a.Username = cmp.Or(a.Username, auth.SuggestUsername(a.Name, auth.MaxUsernameLength))
	if s.usernameTaken(a.ID, a.Username) {
		return auth.ErrUsernameTaken
	}
	a.CreatedAt, a.UpdatedAt, a.Version = s.Now, s.Now, 1
	if k, ok := s.defaultModel(a.OrgID); ok {
		a.Provider, a.Model = k.provider, k.model
	}
	slices.SortStableFunc(a.Grants, func(x, y agents.Grant) int { return cmp.Compare(x.RepoSlug, y.RepoSlug) })
	s.agents[a.ID] = a
	s.Names[a.ID] = a.Name
	s.Events = append(s.Events, "agent.created "+a.Name+" by "+s.Names[actor])
	return nil
}

// UpdateAgent changes one of the organization's agents at version; auth.ErrUsernameTaken for a username another agent
// holds.
func (s *Store) UpdateAgent(_ context.Context, actor, orgID, id uuid.UUID, version int64, c agents.Change) (agents.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.agents[id]
	switch {
	case !ok || a.OrgID != orgID:
		return agents.Agent{}, orgs.ErrNotFound
	case version >= 0 && a.Version != version:
		return agents.Agent{}, agents.ErrChanged
	case c.Name != nil && s.taken(orgID, id, *c.Name):
		return agents.Agent{}, agents.ErrNameTaken
	case c.Username != nil && s.usernameTaken(id, *c.Username):
		return agents.Agent{}, auth.ErrUsernameTaken
	}
	for field, value := range map[*string]*string{&a.Name: c.Name, &a.Username: c.Username, &a.Description: c.Description, &a.Instructions: c.Instructions} {
		if value != nil {
			*field = *value
		}
	}
	if c.Cap != nil {
		a.Cap = *c.Cap
	}
	a.UpdatedAt = s.Now
	a.Version++
	s.agents[id] = a
	s.Names[id] = a.Name
	s.Events = append(s.Events, "agent.updated "+a.Name+" by "+s.Names[actor])
	return a, nil
}

// DeleteAgent deletes one of the organization's agents at version, with its tasks.
func (s *Store) DeleteAgent(_ context.Context, actor, orgID, id uuid.UUID, version int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.agents[id]
	switch {
	case !ok || a.OrgID != orgID:
		return orgs.ErrNotFound
	case version >= 0 && a.Version != version:
		return agents.ErrChanged
	}
	delete(s.agents, id)
	s.tasks = slices.DeleteFunc(s.tasks, func(t agents.Task) bool { return t.Agent.ID == id })
	s.Events = append(s.Events, "agent.deleted "+a.Name+" by "+s.Names[actor])
	return nil
}

// GrantRole gives one of the organization's agents a role at the organization; orgs.ErrGranted when it holds it.
func (s *Store) GrantRole(_ context.Context, actor, orgID, id, roleID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.agents[id]
	if !ok || a.OrgID != orgID {
		return orgs.ErrNotFound
	}
	if slices.ContainsFunc(a.Grants, func(g agents.Grant) bool { return g.RepoID == uuid.Nil && g.RoleID == roleID }) {
		return orgs.ErrGranted
	}
	i := slices.IndexFunc(s.OrgRoles, func(r orgs.Role) bool { return r.ID == roleID })
	if i < 0 {
		return orgs.ErrNotFound
	}
	a.Grants = append([]agents.Grant{{RoleID: roleID, RoleName: s.OrgRoles[i].Name}}, a.Grants...)
	s.agents[id] = a
	s.Events = append(s.Events, "agent.role_granted "+a.Name+" "+s.OrgRoles[i].Name+" by "+s.Names[actor])
	return nil
}

// RevokeRole takes a role at the organization from one of its agents: orgs.ErrNotFound when it doesn't hold it, and
// agents.ErrSeesOrganization when it would then hold none there that reads the organization.
func (s *Store) RevokeRole(_ context.Context, actor, orgID, id, roleID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.agents[id]
	if !ok || a.OrgID != orgID {
		return orgs.ErrNotFound
	}
	i := slices.IndexFunc(a.Grants, func(g agents.Grant) bool { return g.RepoID == uuid.Nil && g.RoleID == roleID })
	if i < 0 {
		return orgs.ErrNotFound
	}
	kept := slices.Delete(slices.Clone(a.Grants), i, i+1)
	seesOrganization := slices.ContainsFunc(kept, func(g agents.Grant) bool {
		j := slices.IndexFunc(s.OrgRoles, func(r orgs.Role) bool { return r.ID == g.RoleID })
		return g.RepoID == uuid.Nil && j >= 0 && slices.Contains(s.OrgRoles[j].Permissions, orgs.PermRead)
	})
	if !seesOrganization {
		return agents.ErrSeesOrganization
	}
	s.Events = append(s.Events, "agent.role_revoked "+a.Name+" "+a.Grants[i].RoleName+" by "+s.Names[actor])
	a.Grants = kept
	s.agents[id] = a
	return nil
}

// Branch finds one of the repository's live branches by ID, or else by name.
func (s *Store) Branch(_ context.Context, repoID, id uuid.UUID, name string) (uuid.UUID, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for bid, b := range s.Branches {
		if b.Repo == repoID && !b.Archived && (bid == id || (id == uuid.Nil && b.Name == name)) {
			return bid, b.Name, nil
		}
	}
	return uuid.Nil, "", orgs.ErrNotFound
}

// ArchivedBranch finds one of the repository's archived Branches by its ID, and answers its name and head.
func (s *Store) ArchivedBranch(_ context.Context, repoID, id uuid.UUID) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.Branches[id]; ok && b.Repo == repoID && b.Archived {
		return b.Name, b.Head, nil
	}
	return "", "", orgs.ErrNotFound
}

// ThreadBranch answers the branch of a thread in Threads.
func (s *Store) ThreadBranch(_ context.Context, threadID uuid.UUID) (uuid.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.Threads[threadID]
	if !ok {
		return uuid.Nil, orgs.ErrNotFound
	}
	return b, nil
}

// Tasks lists at most limit of the organization's tasks, newest first, that match f and that readable lets
// their reader see.
func (s *Store) Tasks(_ context.Context, orgID uuid.UUID, f agents.TaskFilter, readable agents.ReadableTasks, limit int) ([]agents.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []agents.Task
	for _, t := range slices.Backward(s.tasks) {
		t = s.placed(t)
		match := t.OrgID == orgID && (f.AgentID == uuid.Nil || t.Agent.ID == f.AgentID) &&
			(len(f.States) == 0 || slices.Contains(f.States, t.State)) && (f.RepoID == uuid.Nil || t.RepoID == f.RepoID) &&
			(f.BranchID == uuid.Nil || t.BranchID == f.BranchID) &&
			readable.Reads(t) &&
			(f.Before == 0 || t.Number < f.Before)
		if match && len(out) < limit {
			out = append(out, s.read(t))
		}
	}
	return out, nil
}

// task finds the index of the organization's task of number; -1 for none.
func (s *Store) task(orgID uuid.UUID, number int64) int {
	return slices.IndexFunc(s.tasks, func(t agents.Task) bool { return t.OrgID == orgID && t.Number == number })
}

// Task finds one of the organization's tasks by its number.
func (s *Store) Task(_ context.Context, orgID uuid.UUID, number int64) (agents.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.task(orgID, number)
	if i < 0 {
		return agents.Task{}, orgs.ErrNotFound
	}
	return s.read(s.tasks[i]), nil
}

// read is task t as a read answers it: with its agent's cap and its organization's slug from OrgSlugs.
func (s *Store) read(t agents.Task) agents.Task {
	t = s.placed(s.spending(t))
	t.OrgSlug = s.OrgSlugs[t.OrgID]
	return t
}

// placed is task t with the issue it works on as its subject, and the repository the issue is in now, from IssueOf.
func (s *Store) placed(t agents.Task) agents.Task {
	if t.IssueID != uuid.Nil && s.IssueOf != nil {
		t.SubjectIssueID = t.IssueID
		_, _, t.IssueRepoID = s.IssueOf(t.IssueID)
	}
	return t
}

// TaskByID finds a task by its ID, with its organization's slug from OrgSlugs, its agent's instructions and email, and
// its issue's key and number from IssueOf.
func (s *Store) TaskByID(_ context.Context, id uuid.UUID) (agents.Work, error) {
	s.mu.Lock()
	i := slices.IndexFunc(s.tasks, func(t agents.Task) bool { return t.ID == id })
	if i < 0 {
		s.mu.Unlock()
		return agents.Work{}, orgs.ErrNotFound
	}
	t := s.tasks[i]
	w := agents.Work{Task: t, OrgSlug: s.OrgSlugs[t.OrgID], AgentInstructions: s.agents[t.Agent.ID].Instructions,
		AgentEmail: agents.Email(t.Agent.ID)}
	s.mu.Unlock()
	if t.IssueID != uuid.Nil && s.IssueOf != nil {
		w.IssueKey, w.IssueNumber, w.Task.IssueRepoID = s.IssueOf(t.IssueID)
	}
	return w, nil
}

// Entries lists at most limit of a task's entries numbered above after.
func (s *Store) Entries(_ context.Context, taskID uuid.UUID, after, limit int) ([]agents.Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.entries[taskID]
	out := []agents.Entry{}
	for _, e := range all[min(after, len(all)):] {
		if len(out) == limit {
			break
		}
		out = append(out, e)
	}
	return out, nil
}

// Append records e as the task's next entry, or answers the one numbered e.Seq, and moves the task as change says.
func (s *Store) Append(_ context.Context, actor, taskID uuid.UUID, e agents.Entry, change *agents.StateChange) (agents.Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.tasks, func(t agents.Task) bool { return t.ID == taskID })
	all := s.entries[taskID]
	switch {
	case i < 0:
		return agents.Entry{}, false, orgs.ErrNotFound
	case e.Seq <= len(all):
		return all[e.Seq-1], false, nil
	case !s.tasks[i].State.Active():
		return agents.Entry{}, false, agents.ErrEnded
	case e.Seq > len(all)+1:
		return agents.Entry{}, false, &orgs.ValidationError{Field: "seq", Code: "transcript.seq_invalid", Message: "not the next entry"}
	case change != nil && !slices.Contains(change.From(), s.tasks[i].State):
		return agents.Entry{}, false, agents.ErrTransition
	}
	e.CreatedAt = s.Now
	s.entries[taskID] = append(all, e)
	if change != nil {
		t := &s.tasks[i]
		t.State, t.Summary, t.Reason = change.State, change.Summary, change.Reason
		if !change.State.Active() {
			t.EndedAt = s.Now
		}
		t.Version++
		s.Events = append(s.Events, "task."+string(change.State)+" "+t.Title+" by "+s.Names[actor])
	}
	return e, true, nil
}

// Assign numbers t in its organization and records it.
func (s *Store) Assign(_ context.Context, actor uuid.UUID, t agents.Task) (agents.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.numbers[t.OrgID]++
	t.Number, t.CreatedAt, t.Version = s.numbers[t.OrgID], s.Now, 1
	s.tasks = append(s.tasks, t)
	s.Events = append(s.Events, "task.assigned "+t.Title+" by "+s.Names[actor])
	return t, nil
}

// ActiveTask answers the number of a task that talks in the thread and has yet to end, or orgs.ErrNotFound.
func (s *Store) ActiveTask(_ context.Context, threadID uuid.UUID) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tasks {
		if t.ThreadID == threadID && t.State.Active() {
			return t.Number, nil
		}
	}
	return 0, orgs.ErrNotFound
}

// Cancel cancels one of the organization's active tasks at version.
func (s *Store) Cancel(_ context.Context, actor, orgID uuid.UUID, number, version int64) (agents.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.task(orgID, number)
	switch {
	case i < 0:
		return agents.Task{}, orgs.ErrNotFound
	case !s.tasks[i].State.Active():
		return agents.Task{}, agents.ErrEnded
	case version >= 0 && s.tasks[i].Version != version:
		return agents.Task{}, agents.ErrChanged
	}
	t := &s.tasks[i]
	t.State, t.EndedAt, t.Reason = agents.TaskCancelled, s.Now, "Cancelled"
	t.CancelledBy = &agents.Principal{ID: actor, DisplayName: s.Names[actor]}
	t.Version++
	s.Events = append(s.Events, "task.cancelled "+t.Title+" by "+s.Names[actor])
	return *t, nil
}
