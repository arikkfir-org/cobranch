package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// AgentStore keeps an organization's agents and their tasks in PostgreSQL. A store method called with the context of
// another store's transaction joins it, so a slice that assigns tasks along with changes of its own records both at
// once.
type AgentStore struct {
	db *DB
}

// NewAgentStore returns the agents' store on pool's database.
func NewAgentStore(pool *pgxpool.Pool) *AgentStore {
	return &AgentStore{db: newDB(pool)}
}

var _ agents.Store = (*AgentStore)(nil)

// notFound is orgs.ErrNotFound for a row that isn't there, and err otherwise.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return orgs.ErrNotFound
	}
	return err
}

// nameTaken is agents.ErrNameTaken for a name another of the organization's agents has, auth.ErrUsernameTaken for a
// username another principal holds, and err otherwise.
func nameTaken(err error) error {
	var conflict *ConflictError
	if errors.As(err, &conflict) && conflict.Constraint == "agents_name" {
		return agents.ErrNameTaken
	}
	return usernameTaken(err)
}

// Roles lists the roles the organization grants at a scope, the organization or its repositories, the built-in ones
// first (agents.Store).
func (s *AgentStore) Roles(ctx context.Context, orgID uuid.UUID, scope auth.Scope) ([]orgs.Role, error) {
	list := s.db.In(orgID).OrganizationRoles
	if scope == auth.ScopeRepository {
		list = s.db.In(orgID).RepositoryRoles
	}
	rows, err := list(ctx, orgID, auth.AnonymousRoles)
	if err != nil {
		return nil, fmt.Errorf("listing the roles: %w", err)
	}
	out := make([]orgs.Role, 0, len(rows))
	for _, r := range rows {
		out = append(out, role(r))
	}
	return out, nil
}

// Repository finds one of the organization's repositories by ID and answers its slug (agents.Store).
func (s *AgentStore) Repository(ctx context.Context, orgID, repoID uuid.UUID) (string, error) {
	slug, err := s.db.In(orgID).RepositorySlug(ctx, repoID, orgID)
	if err != nil {
		return "", fmt.Errorf("finding repository %s: %w", repoID, notFound(err))
	}
	return slug, nil
}

// agent is the domain's view of an agents row, with its creator's name and its repository's slug.
func agent(a queries.Agent, username, creator, creatorUsername, repoSlug *string) (agents.Agent, error) {
	out := agents.Agent{ID: a.PrincipalID, OrgID: a.OrgID, Name: a.Name, Username: orEmpty(username), Description: a.Description, Instructions: a.Instructions,
		BuiltIn: a.BuiltIn, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, Version: a.Version,
		Image: a.Image, Secrets: map[string]uuid.UUID{}, Cap: usd(a.Cap), RetiredAt: a.RetiredAt}
	if a.RepoID != nil {
		out.RepoID, out.RepoSlug, out.Permissions, out.Line = *a.RepoID, orEmpty(repoSlug), a.Permissions, int(a.DeclarationLine)
	}
	if a.CreatedBy != nil && creator != nil {
		out.CreatedBy = &agents.Principal{ID: *a.CreatedBy, DisplayName: *creator, Username: orEmpty(creatorUsername)}
	}
	if a.Provider != nil && a.Model != nil {
		out.Provider, out.Model = *a.Provider, *a.Model
	}
	if err := json.Unmarshal(a.Secrets, &out.Secrets); err != nil {
		return agents.Agent{}, fmt.Errorf("reading agent %s's secrets: %w", a.PrincipalID, err)
	}
	return out, nil
}

// withGrants fills in the grants of each of list.
func withGrants(ctx context.Context, q *queries.Queries, list []agents.Agent) error {
	ids := make([]uuid.UUID, 0, len(list))
	at := make(map[uuid.UUID]int, len(list))
	for i, a := range list {
		ids, at[a.ID] = append(ids, a.ID), i
	}
	rows, err := q.AgentGrants(ctx, ids)
	if err != nil {
		return fmt.Errorf("listing the agents' grants: %w", err)
	}
	for _, r := range rows {
		g := agents.Grant{RoleID: r.RoleID, RoleName: r.RoleName}
		if r.RepoSlug != nil && r.ScopeID != nil {
			g.RepoID, g.RepoSlug = *r.ScopeID, *r.RepoSlug
		}
		a := &list[at[r.PrincipalID]]
		a.Grants = append(a.Grants, g)
	}
	return nil
}

// Agents lists the organization's agents by name, each with its grants (agents.Store).
func (s *AgentStore) Agents(ctx context.Context, orgID uuid.UUID) ([]agents.Agent, error) {
	rows, err := s.db.In(orgID).Agents(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the agents: %w", err)
	}
	out := make([]agents.Agent, 0, len(rows))
	for _, r := range rows {
		a, err := agent(r.Agent, r.Username, r.CreatorName, r.CreatorUsername, r.RepoSlug)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, withGrants(ctx, s.db.In(orgID).Queries, out)
}

// Agent finds one of the organization's agents with its grants (agents.Store).
func (s *AgentStore) Agent(ctx context.Context, orgID, id uuid.UUID) (agents.Agent, error) {
	return findAgent(ctx, s.db.In(orgID).Queries, orgID, id)
}

// findAgent finds one of the organization's agents with its grants.
func findAgent(ctx context.Context, q *queries.Queries, orgID, id uuid.UUID) (agents.Agent, error) {
	row, err := q.Agent(ctx, id, orgID)
	if err != nil {
		return agents.Agent{}, fmt.Errorf("finding agent %s: %w", id, notFound(err))
	}
	a, err := agent(row.Agent, row.Username, row.CreatorName, row.CreatorUsername, row.RepoSlug)
	if err != nil {
		return agents.Agent{}, err
	}
	out := []agents.Agent{a}
	if err := withGrants(ctx, q, out); err != nil {
		return agents.Agent{}, err
	}
	return out[0], nil
}

// CreateAgent records the agent, its principal and its grants for actor, under its organization's lock, as every
// grant is, and works out again the status of the organization's branches, whose requirements may name it, then that
// of other organizations' branches that require its username; agents.ErrNameTaken for a name taken (agents.Store).
func (s *AgentStore) CreateAgent(ctx context.Context, actor uuid.UUID, a agents.Agent) error {
	var username string
	err := s.db.In(a.OrgID).Transact(ctx, "recording the agent", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := insertAgent(ctx, q, actor, a); err != nil {
			return err
		}
		p, err := q.Principal(ctx, a.ID)
		if err != nil {
			return fmt.Errorf("reading the agent's principal: %w", err)
		}
		username = derefString(p.Username)
		return restatusOrg(ctx, q, a.OrgID)
	})
	if err != nil {
		return nameTaken(err)
	}
	return restatusNamingApart(ctx, s.db, actor, username)
}

// insertAgent records the agent, its principal and its grants for actor in q's transaction, under its organization's
// lock, as every grant is: CreateAgent's, or that of the organization a built-in agent is made with. The agent starts on
// the organization's default model, when it has one.
func insertAgent(ctx context.Context, q *queries.Queries, actor uuid.UUID, a agents.Agent) error {
	var creator *uuid.UUID
	if a.CreatedBy != nil {
		creator = &a.CreatedBy.ID
	}
	if _, err := q.LockOrganization(ctx, a.OrgID); err != nil {
		return fmt.Errorf("locking the organization: %w", notFound(err))
	}
	username, err := agentUsername(ctx, q, a)
	if err != nil {
		return err
	}
	if err := q.InsertAgentPrincipal(ctx, queries.InsertAgentPrincipalParams{ID: a.ID, Name: a.Name, Username: &username, OrgID: &a.OrgID,
		CreatedBy: creator}); err != nil {
		return fmt.Errorf("inserting the agent's principal: %w", err)
	}
	if err := q.InsertAgent(ctx, queries.InsertAgentParams{ID: a.ID, OrgID: a.OrgID, Name: a.Name, Description: a.Description,
		Instructions: a.Instructions, BuiltIn: a.BuiltIn, CreatedBy: creator}); err != nil {
		return fmt.Errorf("inserting the agent: %w", err)
	}
	// The organization's lock holds its default; these hold the default's provider against removal and its model
	// against a sync, as a pick does (pickModel).
	if err := q.ShareDefaultModelProvider(ctx, a.OrgID); err != nil {
		return fmt.Errorf("holding the provider of the organization's default model: %w", err)
	}
	if err := q.ShareModelCatalog(ctx); err != nil {
		return fmt.Errorf("holding the model catalog: %w", err)
	}
	if err := q.StartOnDefaultModel(ctx, a.ID); err != nil {
		return fmt.Errorf("putting the agent on the organization's default model: %w", err)
	}
	grants := make([]map[string]any, 0, len(a.Grants))
	for _, g := range a.Grants {
		scope, scopeID := auth.ScopeOrganization, a.OrgID
		if g.RepoID != uuid.Nil {
			scope, scopeID = auth.ScopeRepository, g.RepoID
		}
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: a.ID, RoleID: g.RoleID, Scope: string(scope), ScopeID: &scopeID,
			Source: string(auth.SourceGrant)}); err != nil {
			return fmt.Errorf("inserting the agent's grant: %w", err)
		}
		grants = append(grants, map[string]any{"role": g.RoleID, "scope": scope, "scopeId": scopeID})
	}
	return orgEvent(ctx, q, &a.OrgID, actor, "agent.created", a.ID, map[string]any{"name": a.Name, "username": username, "grants": grants})
}

// agentUsername is the username the new agent a takes: the one it names, or else its name shaped to fit, or that
// name after its organization's slug when taken, numbered when that is taken too
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/usernames.mdx, "A username").
func agentUsername(ctx context.Context, q *queries.Queries, a agents.Agent) (string, error) {
	if a.Username != "" {
		return a.Username, nil
	}
	base := cmp.Or(auth.SuggestUsername(a.Name, auth.MaxUsernameLength), "agent")
	if !slices.Contains(auth.ReservedUsernames, base) {
		taken, err := q.UsernameTaken(ctx, base)
		if err != nil {
			return "", fmt.Errorf("finding whether %s is taken: %w", base, err)
		}
		if !taken {
			return base, nil
		}
	}
	org, err := q.OrganizationByID(ctx, a.OrgID)
	if err != nil {
		return "", fmt.Errorf("reading the agent's organization: %w", notFound(err))
	}
	return freeUsername(ctx, q, cmp.Or(auth.SuggestUsername(org.Organization.Slug+"-"+a.Name, auth.MaxUsernameLength), org.Organization.Slug))
}

// UpdateAgent changes one of the organization's agents for actor, at version or at any version for
// agents.AnyVersion, and answers it; agents.ErrChanged, agents.ErrNameTaken for a name taken, or
// auth.ErrUsernameTaken for a username another principal holds (agents.Store). A new name works out the organization's
// branches' statuses again, since main's files require agents by name, and a new username then other organizations'
// branches that require the old one or the new one.
func (s *AgentStore) UpdateAgent(ctx context.Context, actor, orgID, id uuid.UUID, version int64, c agents.Change) (agents.Agent, error) {
	var out agents.Agent
	var moved []string
	err := s.db.In(orgID).Transact(ctx, "changing the agent", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockAgent(ctx, id, orgID); err != nil {
			return fmt.Errorf("locking agent %s: %w", id, notFound(err))
		}
		p := queries.UpdateAgentParams{Name: c.Name, Description: c.Description, Instructions: c.Instructions, ID: id, OrgID: orgID, Version: version}
		if c.Cap != nil {
			p.SetCap, p.Cap = true, nullUSD(*c.Cap)
		}
		_, err := q.UpdateAgent(ctx, p)
		if errors.Is(err, pgx.ErrNoRows) {
			return agents.ErrChanged
		}
		if err != nil {
			return fmt.Errorf("changing agent %s: %w", id, err)
		}
		if moved, err = changeAgentPrincipal(ctx, q, orgID, id, c); err != nil {
			return err
		}
		if err := orgEvent(ctx, q, &orgID, actor, "agent.updated", id, map[string]any{"name": c.Name != nil, "username": c.Username != nil,
			"description": c.Description != nil, "instructions": c.Instructions != nil, "cap": c.Cap != nil}); err != nil {
			return err
		}
		out, err = findAgent(ctx, q, orgID, id)
		return err
	})
	if err != nil {
		return out, nameTaken(err)
	}
	return out, restatusNamingApart(ctx, s.db, actor, moved...)
}

// changeAgentPrincipal gives the principal of the organization's agent id the name and username c changes, works out
// the organization's branches' statuses again for a new name or username, and returns the usernames the agent left and
// took.
func changeAgentPrincipal(ctx context.Context, q *queries.Queries, orgID, id uuid.UUID, c agents.Change) ([]string, error) {
	if c.Name != nil {
		if err := q.RenameAgentPrincipal(ctx, *c.Name, id); err != nil {
			return nil, fmt.Errorf("renaming agent %s's principal: %w", id, err)
		}
	}
	var moved []string
	if c.Username != nil {
		before, err := q.Principal(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("reading agent %s's principal: %w", id, err)
		}
		if _, err := q.SetUsername(ctx, c.Username, id, auth.AnyVersion); err != nil {
			return nil, fmt.Errorf("changing agent %s's username: %w", id, err)
		}
		moved = []string{derefString(before.Username), *c.Username}
	}
	if c.Name == nil && c.Username == nil {
		return nil, nil
	}
	return moved, restatusOrg(ctx, q, orgID)
}

// DeleteAgent deletes one of the organization's agents for actor, with its principal, grants, tasks and reviewers, at
// version or at any version for agents.AnyVersion, and works out the organization's branches' statuses again, which
// its review tasks or its approval may have held, then other organizations' branches that require the username it
// frees; agents.ErrChanged (agents.Store).
func (s *AgentStore) DeleteAgent(ctx context.Context, actor, orgID, id uuid.UUID, version int64) error {
	var username string
	err := s.db.In(orgID).Transact(ctx, "deleting the agent", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, orgID); err != nil {
			return fmt.Errorf("locking the organization: %w", notFound(err))
		}
		at, err := q.LockAgent(ctx, id, orgID)
		if err != nil {
			return fmt.Errorf("locking agent %s: %w", id, notFound(err))
		}
		if version >= 0 && version != at {
			return agents.ErrChanged
		}
		p, err := q.Principal(ctx, id)
		if err != nil {
			return fmt.Errorf("reading agent %s's principal: %w", id, err)
		}
		username = derefString(p.Username)
		if _, err := q.DeleteAgentPrincipal(ctx, id, orgID); err != nil {
			return fmt.Errorf("deleting agent %s: %w", id, err)
		}
		if err := restatusOrg(ctx, q, orgID); err != nil {
			return err
		}
		return orgEvent(ctx, q, &orgID, actor, "agent.deleted", id, nil)
	})
	if err != nil {
		return err
	}
	return restatusNamingApart(ctx, s.db, actor, username)
}

// GrantRole gives one of the organization's agents a role at the organization for actor, under the organization's lock,
// as every grant is, so the role can't be deleted meanwhile; orgs.ErrGranted when the agent holds it (agents.Store).
func (s *AgentStore) GrantRole(ctx context.Context, actor, orgID, id, roleID uuid.UUID) error {
	return s.db.In(orgID).Transact(ctx, "granting the agent the role", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := lockAgentGrants(ctx, q, orgID, id); err != nil {
			return err
		}
		if _, err := q.Role(ctx, roleID); err != nil {
			return fmt.Errorf("reading the role: %w", notFound(err))
		}
		grantedCount, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: id, RoleID: roleID, Scope: string(auth.ScopeOrganization),
			ScopeID: &orgID, Source: string(auth.SourceGrant)})
		if err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		if grantedCount == 0 {
			return orgs.ErrGranted
		}
		return orgEvent(ctx, q, &orgID, actor, "agent.role_granted", id, map[string]any{"role": roleID})
	})
}

// RevokeRole takes a role at the organization from one of its agents for actor: orgs.ErrNotFound when the agent doesn't
// hold it, and agents.ErrSeesOrganization when the agent would then hold no role there that reads the organization,
// decided under the organization's lock, so two revocations at once can't leave it with none (agents.Store).
func (s *AgentStore) RevokeRole(ctx context.Context, actor, orgID, id, roleID uuid.UUID) error {
	return s.db.In(orgID).Transact(ctx, "revoking the agent's role", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := lockAgentGrants(ctx, q, orgID, id); err != nil {
			return err
		}
		revokedCount, err := q.DeleteOrganizationGrant(ctx, id, roleID, orgID)
		if err != nil {
			return fmt.Errorf("deleting the grant: %w", err)
		}
		if revokedCount == 0 {
			return orgs.ErrNotFound
		}
		seesOrganization, err := q.AgentSeesOrganization(ctx, id, orgID)
		if err != nil {
			return fmt.Errorf("finding whether the agent still reads its organization: %w", err)
		}
		if !seesOrganization {
			return agents.ErrSeesOrganization
		}
		return orgEvent(ctx, q, &orgID, actor, "agent.role_revoked", id, map[string]any{"role": roleID})
	})
}

// lockAgentGrants holds the organization, as every change of a grant does, then one of its agents, which must be there.
func lockAgentGrants(ctx context.Context, q *queries.Queries, orgID, id uuid.UUID) error {
	if _, err := q.LockOrganization(ctx, orgID); err != nil {
		return fmt.Errorf("locking the organization: %w", notFound(err))
	}
	if _, err := q.LockAgent(ctx, id, orgID); err != nil {
		return fmt.Errorf("locking agent %s: %w", id, notFound(err))
	}
	return nil
}

// Branch finds one of the repository's live branches, by ID or else by name, and answers both (agents.Store).
func (s *AgentStore) Branch(ctx context.Context, repoID, id uuid.UUID, name string) (uuid.UUID, string, error) {
	row, err := s.db.Of(Repositories, repoID).TaskBranch(ctx, repoID, idOrNil(id), name)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("finding the branch: %w", notFound(err))
	}
	return row.ID, row.Name, nil
}

// ArchivedBranch finds one of the repository's archived branches by its ID, and answers its name and the head it was
// archived at (agents.Store).
func (s *AgentStore) ArchivedBranch(ctx context.Context, repoID, id uuid.UUID) (string, string, error) {
	row, err := s.db.Of(Repositories, repoID).ArchivedTaskBranch(ctx, repoID, id)
	if err != nil {
		return "", "", fmt.Errorf("finding the archived branch: %w", notFound(err))
	}
	return row.Name, row.Head, nil
}

// ThreadBranch answers the branch a chat thread belongs to, uuid.Nil for an issue's (agents.Store).
func (s *AgentStore) ThreadBranch(ctx context.Context, threadID uuid.UUID) (uuid.UUID, error) {
	id, err := s.db.Of(ChatThreads, threadID).ThreadBranch(ctx, threadID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("finding thread %s: %w", threadID, notFound(err))
	}
	if id == nil {
		return uuid.Nil, nil
	}
	return *id, nil
}

// ActiveTask answers the number of a task that talks in the thread and has yet to end, or orgs.ErrNotFound. Called
// with the context of another store's transaction, it reads in that transaction (agents.Store).
func (s *AgentStore) ActiveTask(ctx context.Context, threadID uuid.UUID) (int64, error) {
	var number int64
	err := s.db.Of(ChatThreads, threadID).Transact(ctx, "finding the thread's task", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		var err error
		number, err = q.ActiveThreadTask(ctx, &threadID)
		return notFound(err)
	})
	return number, err
}

// taskRow is what a read of a task answers: the row, the names around it, what it spent and its cap.
type taskRow struct {
	t queries.AgentTask
	// org is its organization's slug, and agent its agent's name.
	org, agent                          string
	assigner, canceller, repo, branchOf *string
	// agentUsername, assignerUsername and cancellerUsername are the usernames of the agent, the assigner and the
	// canceller.
	agentUsername, assignerUsername, cancellerUsername *string
	spent, input, output, cacheRead, cacheWrite, cap   int64
	run                                                *int64
	subjectIssueID, issueRepoID                        *uuid.UUID
	// wait is what its pod's row keeps of the pod waiting for the cluster; empty for a task without a pod.
	wait taskPodWait
}

// taskPodWait is what a task pod's row keeps of the pod waiting for the cluster, as a read of the task answers it.
type taskPodWait struct {
	since, failsAt, stalledAt *time.Time
	reason                    *string
}

// task is the domain's view of a task's row.
func task(r taskRow) agents.Task {
	t := r.t
	agent := agents.Principal{ID: t.AgentID, DisplayName: r.agent, Username: orEmpty(r.agentUsername)}
	out := agents.Task{ID: t.ID, OrgID: t.OrgID, OrgSlug: r.org, Number: t.Number, Agent: agent, Kind: t.Kind,
		Title: t.Title, Instructions: t.Instructions, Private: t.Private, State: agents.TaskState(t.State), Reason: t.Reason, Summary: t.Summary,
		CreatedAt: t.CreatedAt, StartedAt: zero(t.StartedAt), EndedAt: zero(t.EndedAt), Version: t.Version}
	out.AssignedBy = taskPrincipal(t.AssignedBy, r.assigner, r.assignerUsername)
	out.CancelledBy = taskPrincipal(t.CancelledBy, r.canceller, r.cancellerUsername)
	if t.RepoID != nil && r.repo != nil {
		out.RepoID, out.RepoSlug = *t.RepoID, *r.repo
	}
	if t.BranchID != nil && r.branchOf != nil {
		out.BranchID, out.Branch = *t.BranchID, *r.branchOf
	}
	if t.ThreadID != nil {
		out.ThreadID = *t.ThreadID
	}
	if t.IssueID != nil {
		out.IssueID = *t.IssueID
	}
	out.SubjectIssueID, out.IssueRepoID = orNil(r.subjectIssueID), orNil(r.issueRepoID)
	out.SHA = orEmpty(t.Sha)
	if t.RunID != nil && r.run != nil {
		out.RunID, out.RunNumber = *t.RunID, *r.run
	}
	out.Spent, out.InputTokens, out.OutputTokens, out.Cap = agents.USD(r.spent), r.input, r.output, agents.USD(r.cap)
	out.CacheReadTokens, out.CacheWriteTokens = r.cacheRead, r.cacheWrite
	if out.State.Active() {
		out.StartProblem = startProblem(orEmpty(r.wait.reason), r.wait.since, 0, r.wait.failsAt, r.wait.stalledAt)
	}
	return out
}

// taskPrincipal is the principal of id, name and username, or nil without an id or a name.
func taskPrincipal(id *uuid.UUID, name, username *string) *agents.Principal {
	if id == nil || name == nil {
		return nil
	}
	return &agents.Principal{ID: *id, DisplayName: *name, Username: orEmpty(username)}
}

// zero is *at, or the zero time for nil.
func zero(at *time.Time) time.Time {
	if at == nil {
		return time.Time{}
	}
	return *at
}

// Tasks lists a page of at most limit of the organization's tasks, newest first, that match the filter and that
// readable lets their reader see (agents.Store).
func (s *AgentStore) Tasks(ctx context.Context, orgID uuid.UUID, f agents.TaskFilter, readable agents.ReadableTasks, limit int) ([]agents.Task, error) {
	p := queries.TasksParams{OrgID: orgID, States: make([]string, 0, len(f.States)), ReadableRepoIDs: arrayOf(readable.RepoIDs), IssueKinds: arrayOf(readable.IssueKinds),
		IssueScopeIDs: arrayOf(readable.IssueScopeIDs), Lim: int32(min(limit, agents.MaxPage+1))} //nolint:gosec // a page is small
	if f.AgentID != uuid.Nil {
		p.AgentID = &f.AgentID
	}
	if f.RepoID != uuid.Nil {
		p.RepoID = &f.RepoID
	}
	if f.BranchID != uuid.Nil {
		p.BranchID = &f.BranchID
	}
	for _, state := range f.States {
		p.States = append(p.States, string(state))
	}
	if f.Before > 0 {
		p.Before = &f.Before
	}
	rows, err := s.db.In(orgID).Tasks(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("listing the tasks: %w", err)
	}
	out := make([]agents.Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, task(taskRow{t: r.AgentTask, org: r.OrgSlug, agent: r.AgentName, assigner: r.AssignerName, canceller: r.CancellerName, repo: r.RepoSlug,
			branchOf: r.BranchName, agentUsername: r.AgentUsername, assignerUsername: r.AssignerUsername, cancellerUsername: r.CancellerUsername,
			spent: r.Spent, input: r.InputTokens, output: r.OutputTokens, cacheRead: r.CacheReadTokens, cacheWrite: r.CacheWriteTokens,
			cap: r.Cap, run: r.RunNumber, subjectIssueID: r.SubjectIssueID, issueRepoID: r.IssueRepoID, wait: taskPodWait{since: r.WaitSince, failsAt: r.WaitFailsAt, stalledAt: r.WaitStalledAt, reason: r.WaitReason}}))
	}
	return out, nil
}

// Task finds one of the organization's tasks by its number (agents.Store).
func (s *AgentStore) Task(ctx context.Context, orgID uuid.UUID, number int64) (agents.Task, error) {
	return findTask(ctx, s.db.In(orgID).Queries, orgID, number)
}

// findTask finds one of the organization's tasks by its number.
func findTask(ctx context.Context, q *queries.Queries, orgID uuid.UUID, number int64) (agents.Task, error) {
	r, err := q.Task(ctx, orgID, number)
	if err != nil {
		return agents.Task{}, fmt.Errorf("finding task %d: %w", number, notFound(err))
	}
	return task(taskRow{t: r.AgentTask, org: r.OrgSlug, agent: r.AgentName, assigner: r.AssignerName, canceller: r.CancellerName, repo: r.RepoSlug,
		branchOf: r.BranchName, agentUsername: r.AgentUsername, assignerUsername: r.AssignerUsername, cancellerUsername: r.CancellerUsername,
		spent: r.Spent, input: r.InputTokens, output: r.OutputTokens, cacheRead: r.CacheReadTokens, cacheWrite: r.CacheWriteTokens,
		cap: r.Cap, run: r.RunNumber, subjectIssueID: r.SubjectIssueID, issueRepoID: r.IssueRepoID, wait: taskPodWait{since: r.WaitSince, failsAt: r.WaitFailsAt, stalledAt: r.WaitStalledAt, reason: r.WaitReason}}), nil
}

// Assign numbers the task in its organization and records it for actor, Queued, and answers it; orgs.ErrNotFound
// once the organization, or the repository the task works in, is being deleted. Called with the context of another
// store's transaction, it records the task in that transaction (agents.Store).
func (s *AgentStore) Assign(ctx context.Context, actor uuid.UUID, t agents.Task) (agents.Task, error) {
	var out agents.Task
	err := s.db.In(t.OrgID).Transact(ctx, "recording the task", actor, func(ctx context.Context, q *queries.Queries) error {
		live, err := liveTaskScope(ctx, q, t)
		if err != nil {
			return err
		}
		if !live {
			return orgs.ErrNotFound
		}
		number, err := q.NextTaskNumber(ctx, t.OrgID)
		if err != nil {
			return fmt.Errorf("numbering the task: %w", err)
		}
		p := queries.InsertTaskParams{ID: t.ID, OrgID: t.OrgID, Number: number, AgentID: t.Agent.ID, Kind: t.Kind, Title: t.Title,
			Instructions: t.Instructions, RepoID: idOrNil(t.RepoID), BranchID: idOrNil(t.BranchID), ThreadID: idOrNil(t.ThreadID),
			IssueID: idOrNil(t.IssueID), Sha: optional(t.SHA), Private: t.Private}
		if t.AssignedBy != nil {
			p.AssignedBy = &t.AssignedBy.ID
		}
		if err := q.InsertTask(ctx, p); err != nil {
			return fmt.Errorf("inserting the task: %w", err)
		}
		if err := orgEvent(ctx, q, &t.OrgID, actor, "task.assigned", t.ID, map[string]any{"number": number, "agent": t.Agent.ID, "kind": t.Kind}); err != nil {
			return err
		}
		out, err = findTask(ctx, q, t.OrgID, number)
		return err
	})
	return out, err
}

// liveTaskScope holds what a task works in against its deletion, as liveRepository does, and answers whether it is
// live: its repository and organization for a task in a repository, its organization for any other.
func liveTaskScope(ctx context.Context, q *queries.Queries, t agents.Task) (bool, error) {
	if t.RepoID != uuid.Nil {
		return liveRepository(ctx, q, t.RepoID)
	}
	return liveOrg(ctx, q, t.OrgID)
}

// orEmpty is *s, or empty for nil.
func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// idOrNil is &id, or nil for uuid.Nil.
func idOrNil(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// Cancel cancels one of the organization's active tasks for actor, at version or at any version for
// agents.AnyVersion, and answers it; agents.ErrEnded once it has ended, agents.ErrChanged, orgs.ErrNotFound once the
// organization is being deleted (agents.Store). It holds the organization before it locks the task, as a deletion
// locks them, so a transaction that cancels a task and then assigns another, as an issue handed to another agent does,
// never deadlocks with a deletion.
func (s *AgentStore) Cancel(ctx context.Context, actor, orgID uuid.UUID, number, version int64) (agents.Task, error) {
	var out agents.Task
	err := s.db.In(orgID).Transact(ctx, "cancelling the task", actor, func(ctx context.Context, q *queries.Queries) error {
		live, err := liveOrg(ctx, q, orgID)
		if err != nil {
			return err
		}
		if !live {
			return orgs.ErrNotFound
		}
		row, err := q.CancelTask(ctx, queries.CancelTaskParams{CancelledBy: &actor, Reason: "Cancelled", OrgID: orgID, Number: number, Version: version})
		if errors.Is(err, pgx.ErrNoRows) {
			current, err := findTask(ctx, q, orgID, number)
			switch {
			case err != nil:
				return err
			case !current.State.Active():
				return agents.ErrEnded
			}
			return agents.ErrChanged
		}
		if err != nil {
			return fmt.Errorf("cancelling task %d: %w", number, err)
		}
		if err := orgEvent(ctx, q, &orgID, actor, "task.cancelled", row.ID, map[string]any{"number": number}); err != nil {
			return err
		}
		if err := restatusReviewed(ctx, q, row.Kind, row.RepoID, row.Sha); err != nil {
			return err
		}
		out, err = findTask(ctx, q, orgID, number)
		return err
	})
	return out, err
}
