package rest

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/oapi-codegen/nullable"

	"cobranch.dev/internal/services/agents"
)

// Agents is what the API needs of the agents' service.
type Agents interface {
	Models
	Agents(ctx context.Context, v agents.Viewer, orgID uuid.UUID) ([]agents.Agent, error)
	FollowAgents(ctx context.Context, v agents.Viewer, orgID uuid.UUID) (<-chan []agents.Agent, error)
	Agent(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID) (agents.Agent, error)
	CreateAgent(ctx context.Context, v agents.Viewer, orgID uuid.UUID, in agents.Input) (agents.Agent, error)
	UpdateAgent(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID, version int64, c agents.Change) (agents.Agent, error)
	DeleteAgent(ctx context.Context, v agents.Viewer, orgID, id uuid.UUID, version int64) error
	GrantRole(ctx context.Context, v agents.Viewer, orgID, id, roleID uuid.UUID) error
	RevokeRole(ctx context.Context, v agents.Viewer, orgID, id, roleID uuid.UUID) error
	Tasks(ctx context.Context, v agents.Viewer, orgID uuid.UUID, f agents.TaskFilter, limit int) (agents.TaskPage, error)
	FollowTasks(ctx context.Context, v agents.Viewer, orgID uuid.UUID, f agents.TaskFilter, limit int) (<-chan agents.TaskPage, error)
	Task(ctx context.Context, v agents.Viewer, orgID uuid.UUID, number int64) (agents.Task, error)
	Assign(ctx context.Context, v agents.Viewer, orgID, agentID uuid.UUID, in agents.TaskInput) (agents.Task, error)
	CancelTask(ctx context.Context, v agents.Viewer, orgID uuid.UUID, number, version int64) (agents.Task, error)
	Work(ctx context.Context, v agents.Viewer) (agents.Work, error)
	Transcript(ctx context.Context, v agents.Viewer, orgID uuid.UUID, number int64, after, limit int) ([]agents.Entry, error)
	FollowTranscript(ctx context.Context, v agents.Viewer, orgID uuid.UUID, number int64, after int) (<-chan agents.TranscriptEvent, error)
	Append(ctx context.Context, v agents.Viewer, orgID uuid.UUID, number int64, e agents.Entry) (agents.Entry, bool, error)
}

// defaultTaskPage is how many tasks a page holds unless the request names a limit.
const defaultTaskPage = 30

func agentPrincipal(p *agents.Principal) *Principal {
	if p == nil {
		return nil
	}
	return &Principal{Id: p.ID, DisplayName: p.DisplayName, Username: optional(p.Username)}
}

// optionalID is a pointer to id, or nil for uuid.Nil.
func optionalID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// orEmpty is *s, or empty for nil.
func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func agent(a agents.Agent) Agent {
	out := Agent{Id: a.ID, Name: a.Name, Username: optional(a.Username), Description: a.Description, Instructions: a.Instructions, BuiltIn: a.BuiltIn,
		CreatedBy: agentPrincipal(a.CreatedBy), CreatedAt: a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(), Version: a.Version,
		Grants: make([]AgentGrant, 0, len(a.Grants))}
	for _, g := range a.Grants {
		out.Grants = append(out.Grants, AgentGrant{RoleID: g.RoleID, RoleName: g.RoleName, RepositoryID: optionalID(g.RepoID),
			RepositorySlug: optional(g.RepoSlug)})
	}
	if a.Provider != "" {
		out.Provider, out.Model = &a.Provider, &a.Model
	}
	out.Image = optional(a.Image)
	out.Cap = optionalUSD(a.Cap)
	out.Secrets = make(map[string]uuid.UUID, len(a.Secrets))
	maps.Copy(out.Secrets, a.Secrets)
	if a.Declared() {
		permissions, line := append([]string{}, a.Permissions...), a.Line
		out.RepositoryID, out.RepositorySlug, out.Permissions, out.Line = &a.RepoID, &a.RepoSlug, &permissions, &line
		if a.RetiredAt != nil {
			at := a.RetiredAt.UTC()
			out.RetiredAt = &at
		}
	}
	return out
}

func task(t agents.Task) Task {
	out := Task{Id: t.ID, Number: t.Number, Agent: *agentPrincipal(&t.Agent), Kind: t.Kind, AssignedBy: agentPrincipal(t.AssignedBy),
		Title: t.Title, Instructions: t.Instructions, RepositoryID: optionalID(t.RepoID), RepositorySlug: optional(t.RepoSlug),
		BranchID: optionalID(t.BranchID), Branch: optional(t.Branch), ThreadID: optionalID(t.ThreadID), Sha: optional(t.SHA), State: TaskState(t.State),
		Reason: t.Reason, Summary: t.Summary, CancelledBy: agentPrincipal(t.CancelledBy), SpentUSD: usd(t.Spent), InputTokens: t.InputTokens,
		CacheReadTokens: t.CacheReadTokens, CacheWriteTokens: t.CacheWriteTokens, OutputTokens: t.OutputTokens, Cap: optionalUSD(t.Cap), CreatedAt: t.CreatedAt.UTC(), Version: t.Version, Private: &t.Private,
		SummaryHTML: optional(t.SummaryHTML), StartProblem: startProblem(t.StartProblem)}
	if t.RunNumber != 0 {
		out.Run = &t.RunNumber
	}
	if !t.StartedAt.IsZero() {
		at := t.StartedAt.UTC()
		out.StartedAt = &at
	}
	if !t.EndedAt.IsZero() {
		at := t.EndedAt.UTC()
		out.EndedAt = &at
	}
	return out
}

// agentPath is the path of one of the organization's agents from the API's base.
func agentPath(org string, id uuid.UUID) string {
	return BaseURL + "/orgs/" + url.PathEscape(org) + "/agents/" + id.String()
}

// taskPath is the path of one of the organization's tasks from the API's base.
func taskPath(org string, number int64) string {
	return BaseURL + "/orgs/" + url.PathEscape(org) + "/tasks/" + strconv.FormatInt(number, 10)
}

// agentOrg finds the organization the path names for the viewer, and answers both.
func (a api) agentOrg(ctx context.Context, slug string) (agents.Viewer, uuid.UUID, string, error) {
	v, err := viewer(ctx)
	if err != nil {
		return agents.Viewer{}, uuid.Nil, "", err
	}
	org, err := a.org(ctx, v, slug)
	if err != nil {
		return agents.Viewer{}, uuid.Nil, "", err
	}
	return v, org.ID, org.Slug, nil
}

// ListAgents lists the organization's agents, each with its grants; with If-None-Match and wait, it waits up to wait
// seconds for the list to change before it answers 304.
func (a api) ListAgents(ctx context.Context, req ListAgentsRequestObject) (ListAgentsResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]agents.Agent, error) {
		list, err := a.agents.Agents(ctx, v, orgID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []agents.Agent, error) {
		lists, err := a.agents.FollowAgents(ctx, v, orgID)
		return lists, fail(err, "organization")
	}, func(list []agents.Agent) (ListAgentsResponseObject, bool, error) {
		out := ListAgents200JSONResponse{}
		out.Body.Agents = mapAll(list, agent)
		return listAnswer("agents", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListAgentsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListAgentsResponseObject {
				return ListAgents304Response{Headers: ListAgents304ResponseHeaders{ETag: etag}}
			})
	})
}

// taggedAgent is a as the API shows it, with its ETag.
func taggedAgent(a agents.Agent) (Agent, string, error) {
	body := agent(a)
	tag, err := versionTag(a.Version, body)
	return body, tag, err
}

// taggedTask is t as the API shows it, with its ETag.
func taggedTask(t agents.Task) (Task, string, error) {
	body := task(t)
	tag, err := versionTag(t.Version, body)
	return body, tag, err
}

// CreateAgent makes an agent of the organization with its first grants.
func (a api) CreateAgent(ctx context.Context, req CreateAgentRequestObject) (CreateAgentResponseObject, error) {
	v, orgID, slug, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	in := agents.Input{Name: req.Body.Name, Username: orEmpty(req.Body.Username), Description: orEmpty(req.Body.Description),
		Instructions: orEmpty(req.Body.Instructions)}
	if req.Body.Grants != nil {
		for _, g := range *req.Body.Grants {
			in.Grants = append(in.Grants, agents.Grant{RoleID: g.RoleID, RepoID: deref(g.RepositoryID)})
		}
	}
	createdAgent, err := a.agents.CreateAgent(ctx, v, orgID, in)
	if err != nil {
		return nil, fail(err, "organization")
	}
	body, tag, err := taggedAgent(createdAgent)
	if err != nil {
		return nil, err
	}
	return CreateAgent201JSONResponse{Body: body, Headers: CreateAgent201ResponseHeaders{ETag: tag, Location: agentPath(slug, createdAgent.ID)}}, nil
}

// GetAgent answers one of the organization's agents.
func (a api) GetAgent(ctx context.Context, req GetAgentRequestObject) (GetAgentResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	found, err := a.agents.Agent(ctx, v, orgID, req.AgentID)
	if err != nil {
		return nil, fail(err, "agent")
	}
	body, tag, err := taggedAgent(found)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetAgent304Response{Headers: GetAgent304ResponseHeaders{ETag: tag}}, nil
	}
	return GetAgent200JSONResponse{Body: body, Headers: GetAgent200ResponseHeaders{ETag: tag}}, nil
}

// UpdateAgent changes what the body names about an agent and keeps the rest.
func (a api) UpdateAgent(ctx context.Context, req UpdateAgentRequestObject) (UpdateAgentResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	c := agents.Change{Name: req.Body.Name, Username: req.Body.Username, Description: req.Body.Description, Instructions: req.Body.Instructions}
	if c.Cap, err = capOrClear(req.Body.Cap); err != nil {
		return nil, err
	}
	updatedAgent, err := a.agents.UpdateAgent(ctx, v, orgID, req.AgentID, match, c)
	if err != nil {
		return nil, fail(err, "agent")
	}
	body, tag, err := taggedAgent(updatedAgent)
	if err != nil {
		return nil, err
	}
	return UpdateAgent200JSONResponse{Body: body, Headers: UpdateAgent200ResponseHeaders{ETag: tag}}, nil
}

// capOrClear is the cap a merge patch's field names, 0 for null, or nil when it is left out.
func capOrClear(field nullable.Nullable[string]) (*agents.USD, error) {
	switch {
	case !field.IsSpecified():
		return nil, nil
	case field.IsNull():
		return new(agents.USD(0)), nil
	}
	u, err := parseUSD(field.MustGet(), "cap", "agent.cap_invalid")
	return &u, err
}

// DeleteAgent deletes an agent with its grants and tasks.
func (a api) DeleteAgent(ctx context.Context, req DeleteAgentRequestObject) (DeleteAgentResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := versionMatch(req.Params.IfMatch, agents.AnyVersion)
	if err != nil {
		return nil, err
	}
	if err := a.agents.DeleteAgent(ctx, v, orgID, req.AgentID, match); err != nil {
		return nil, fail(err, "agent")
	}
	return DeleteAgent204Response{}, nil
}

// GrantAgentRole gives one of the organization's agents another role at the organization.
func (a api) GrantAgentRole(ctx context.Context, req GrantAgentRoleRequestObject) (GrantAgentRoleResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.agents.GrantRole(ctx, v, orgID, req.AgentID, req.Body.RoleID); err != nil {
		return nil, fail(err, "agent")
	}
	return GrantAgentRole204Response{}, nil
}

// RevokeAgentRole takes a role at the organization from one of its agents.
func (a api) RevokeAgentRole(ctx context.Context, req RevokeAgentRoleRequestObject) (RevokeAgentRoleResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	if err := a.agents.RevokeRole(ctx, v, orgID, req.AgentID, req.RoleID); err != nil {
		return nil, fail(err, "grant")
	}
	return RevokeAgentRole204Response{}, nil
}

// taskFilter reads a list's filter, page start and limit from its query.
func taskFilter(p ListTasksParams) (agents.TaskFilter, int, error) {
	f := agents.TaskFilter{AgentID: deref(p.AgentID), RepoID: deref(p.RepositoryID), BranchID: deref(p.BranchID)}
	if p.State != nil {
		for _, s := range *p.State {
			f.States = append(f.States, agents.TaskState(s))
		}
	}
	if p.Cursor != nil {
		before, err := strconv.ParseInt(*p.Cursor, 10, 64)
		if err != nil || before < 1 {
			return f, 0, refuse(http.StatusBadRequest, "cursor.invalid", "Start from the cursor the previous page's Link names.")
		}
		f.Before = before
	}
	limit := defaultTaskPage
	if p.Limit != nil {
		limit = *p.Limit
	}
	return f, limit, nil
}

// ListTasks lists a page of the organization's tasks, and links the next; with If-None-Match and wait, once the page
// changes.
func (a api) ListTasks(ctx context.Context, req ListTasksRequestObject) (ListTasksResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	f, limit, err := taskFilter(req.Params)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (agents.TaskPage, error) {
		page, err := a.agents.Tasks(ctx, v, orgID, f, limit)
		return page, fail(err, "organization")
	}, func(ctx context.Context) (<-chan agents.TaskPage, error) {
		pages, err := a.agents.FollowTasks(ctx, v, orgID, f, limit)
		return pages, fail(err, "organization")
	}, func(page agents.TaskPage) (ListTasksResponseObject, bool, error) {
		out := ListTasks200JSONResponse{}
		out.Body.Tasks = mapAll(page.Tasks, task)
		out.Headers.Link = taskLink(req.Params, f, limit, page.Next)
		return listAnswer("tasks", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListTasksResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListTasksResponseObject {
				return ListTasks304Response{Headers: ListTasks304ResponseHeaders{ETag: etag}}
			})
	})
}

// taskLink is the Link to the page of tasks after the one that ends at next, with the same filter and limit, or nil
// after the last page.
func taskLink(p ListTasksParams, f agents.TaskFilter, limit int, next int64) *string {
	if next == 0 {
		return nil
	}
	query := url.Values{"cursor": {strconv.FormatInt(next, 10)}}
	for name, id := range map[string]uuid.UUID{"agent": f.AgentID, "repositoryID": f.RepoID, "branchID": f.BranchID} {
		if id != uuid.Nil {
			query.Set(name, id.String())
		}
	}
	for _, s := range f.States {
		query.Add("state", string(s))
	}
	if p.Limit != nil {
		query.Set("limit", strconv.Itoa(limit))
	}
	link := `<?` + query.Encode() + `>; rel="next"`
	return &link
}

// AssignTask assigns a task to one of the organization's agents.
func (a api) AssignTask(ctx context.Context, req AssignTaskRequestObject) (AssignTaskResponseObject, error) {
	v, orgID, slug, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	b := req.Body
	in := agents.TaskInput{Title: b.Title, Instructions: orEmpty(b.Instructions), RepoID: deref(b.RepositoryID), BranchID: deref(b.BranchID),
		Branch: orEmpty(b.Branch), ThreadID: deref(b.ThreadID)}
	t, err := a.agents.Assign(ctx, v, orgID, b.AgentID, in)
	if err != nil {
		return nil, fail(err, "organization")
	}
	body, tag, err := taggedTask(t)
	if err != nil {
		return nil, err
	}
	return AssignTask201JSONResponse{Body: body, Headers: AssignTask201ResponseHeaders{ETag: tag, Location: taskPath(slug, t.Number)}}, nil
}

// GetTask answers one of the organization's tasks.
func (a api) GetTask(ctx context.Context, req GetTaskRequestObject) (GetTaskResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	t, err := a.agents.Task(ctx, v, orgID, req.Number)
	if err != nil {
		return nil, fail(err, "task")
	}
	body, tag, err := taggedTask(t)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetTask304Response{Headers: GetTask304ResponseHeaders{ETag: tag}}, nil
	}
	return GetTask200JSONResponse{Body: body, Headers: GetTask200ResponseHeaders{ETag: tag}}, nil
}

// CancelTask cancels one of the organization's tasks that hasn't ended.
func (a api) CancelTask(ctx context.Context, req CancelTaskRequestObject) (CancelTaskResponseObject, error) {
	v, orgID, _, err := a.agentOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	match := agents.AnyVersion
	if h := req.Params.IfMatch; h != nil && strings.TrimSpace(*h) != "" {
		if match, err = versionMatch(h, agents.AnyVersion); err != nil {
			return nil, err
		}
	}
	t, err := a.agents.CancelTask(ctx, v, orgID, req.Number, match)
	if err != nil {
		return nil, fail(err, "task")
	}
	body, tag, err := taggedTask(t)
	if err != nil {
		return nil, err
	}
	return CancelTask200JSONResponse{Body: body, Headers: CancelTask200ResponseHeaders{ETag: tag}}, nil
}
