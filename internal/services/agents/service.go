package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/agents")

// Store keeps the agents and their tasks. Lookups of what isn't there answer orgs.ErrNotFound.
type Store interface {
	// Roles lists the roles the organization grants at a scope, the organization or its repositories, the built-in ones
	// first.
	Roles(ctx context.Context, orgID uuid.UUID, scope auth.Scope) ([]orgs.Role, error)
	// Repository finds one of the organization's repositories by ID and answers its slug.
	Repository(ctx context.Context, orgID, repoID uuid.UUID) (string, error)
	// Agents lists the organization's agents by name, each with its grants.
	Agents(ctx context.Context, orgID uuid.UUID) ([]Agent, error)
	// Agent finds one of the organization's agents with its grants.
	Agent(ctx context.Context, orgID, id uuid.UUID) (Agent, error)
	// CreateAgent records the agent, its principal and its grants for actor; ErrNameTaken for a name taken.
	CreateAgent(ctx context.Context, actor uuid.UUID, a Agent) error
	// UpdateAgent changes one of the organization's agents for actor, at version or at any version for AnyVersion, and
	// answers it; ErrChanged, or ErrNameTaken for a name taken.
	UpdateAgent(ctx context.Context, actor, orgID, id uuid.UUID, version int64, c Change) (Agent, error)
	// DeleteAgent deletes one of the organization's agents for actor, with its principal, grants and tasks, at version
	// or at any version for AnyVersion; ErrChanged.
	DeleteAgent(ctx context.Context, actor, orgID, id uuid.UUID, version int64) error
	// GrantRole gives one of the organization's agents a role at the organization for actor; orgs.ErrGranted when it
	// holds it.
	GrantRole(ctx context.Context, actor, orgID, id, roleID uuid.UUID) error
	// RevokeRole takes a role at the organization from one of its agents for actor; orgs.ErrNotFound when it doesn't
	// hold it, and ErrSeesOrganization when it would then hold none there that reads the organization.
	RevokeRole(ctx context.Context, actor, orgID, id, roleID uuid.UUID) error
	// Branch finds one of the repository's live branches, by ID or else by name, and answers both.
	Branch(ctx context.Context, repoID, id uuid.UUID, name string) (uuid.UUID, string, error)
	// ArchivedBranch finds one of the repository's archived branches by its ID, and answers its name and the head it was
	// archived at.
	ArchivedBranch(ctx context.Context, repoID, id uuid.UUID) (string, string, error)
	// ThreadBranch answers the branch a chat thread belongs to; uuid.Nil for one of an issue's chat, which belongs to none.
	ThreadBranch(ctx context.Context, threadID uuid.UUID) (uuid.UUID, error)
	// Tasks lists a page of at most limit of the organization's tasks, newest first, that match the filter and that
	// readable lets their reader see.
	Tasks(ctx context.Context, orgID uuid.UUID, f TaskFilter, readable ReadableTasks, limit int) ([]Task, error)
	// Task finds one of the organization's tasks by its number.
	Task(ctx context.Context, orgID uuid.UUID, number int64) (Task, error)
	// TaskByID finds a task by its ID, with its organization's slug, its agent's standing instructions and email, and
	// its issue's number.
	TaskByID(ctx context.Context, id uuid.UUID) (Work, error)
	// Assign numbers the task in its organization and records it for actor, Queued, and answers it.
	Assign(ctx context.Context, actor uuid.UUID, t Task) (Task, error)
	// Cancel cancels one of the organization's active tasks for actor, at version or at any version for AnyVersion,
	// and answers it; ErrEnded once it has ended, ErrChanged.
	Cancel(ctx context.Context, actor, orgID uuid.UUID, number, version int64) (Task, error)
	// ModelProviders lists the providers the organization added, by name.
	ModelProviders(ctx context.Context, orgID uuid.UUID) ([]ModelProvider, error)
	// ModelProvider finds a provider the organization added, by name.
	ModelProvider(ctx context.Context, orgID uuid.UUID, name string) (ModelProvider, error)
	// SetModelProvider adds the provider for actor with its secret, or names another secret for the one there, as
	// Service.SetModelProvider's version says, and answers it and whether it added it; ErrChanged.
	SetModelProvider(ctx context.Context, actor, orgID uuid.UUID, name string, secretID uuid.UUID, version int64) (ModelProvider, bool, error)
	// RemoveModelProvider removes the provider for actor, at version or at any version for AnyVersion; ErrChanged,
	// ErrProviderInUse while agents run on it.
	RemoveModelProvider(ctx context.Context, actor, orgID uuid.UUID, name string, version int64) error
	// SecretRepository finds one of the organization's secrets and answers the repository holding it: uuid.Nil for
	// the organization's own.
	SecretRepository(ctx context.Context, orgID, secretID uuid.UUID) (uuid.UUID, error)
	// SetModel puts one of the organization's agents on a model of a provider it added, or on none with both empty,
	// for actor, at version or at any version for AnyVersion, and answers it; ErrChanged, and a validation error for a
	// provider the organization hasn't added or a model the catalog doesn't list.
	SetModel(ctx context.Context, actor, orgID, id uuid.UUID, version int64, provider, model string) (Agent, error)
	// SetSecrets names the secrets one of the organization's agents' tasks receive, for actor, at version or at any
	// version for AnyVersion, and answers it; ErrChanged.
	SetSecrets(ctx context.Context, actor, orgID, id uuid.UUID, version int64, secretIDsByEnv map[string]uuid.UUID) (Agent, error)
	// SetImage names the image one of the organization's agents' tasks run in, or the installation's with an empty
	// one, for actor, at version or at any version for AnyVersion, and answers it; ErrChanged.
	SetImage(ctx context.Context, actor, orgID, id uuid.UUID, version int64, image string) (Agent, error)
	// Models lists the catalog's models of the providers the organization connected, as Service.Models does.
	Models(ctx context.Context, orgID uuid.UUID) ([]Model, error)
	// Model finds one of the models Models lists.
	Model(ctx context.Context, orgID uuid.UUID, provider, name string) (Model, error)
	// SetDefaultModel makes the model the organization's default for actor, or leaves it with none if the model is its
	// default and isDefault is false, if match finds it the model the caller read, and answers it;
	// ErrChanged, and a validation error for a model the catalog no longer lists made the default.
	SetDefaultModel(ctx context.Context, actor, orgID uuid.UUID, provider, name string, isDefault bool, match ModelMatch) (Model, error)
	// RecordSpend records a call of the task's model, priced at the catalog's prices, unless the task has one of
	// that ID, and answers what the task spent; it ends a task that reaches its cap Failed. ErrEnded for a task that has
	// ended, orgs.ErrNotFound for none.
	RecordSpend(ctx context.Context, taskID uuid.UUID, u Usage) (Spend, error)
	// Spend reports what the organization's agents spent from since until until, as Report says, naming as an agent's
	// costliest task only one the viewer v describes sees.
	Spend(ctx context.Context, orgID uuid.UUID, since, until time.Time, v SpendVisibility) (Report, error)
	// Entries lists at most limit of a task's transcript entries numbered above after, in order.
	Entries(ctx context.Context, taskID uuid.UUID, after, limit int) ([]Entry, error)
	// Append records entry e of a task for actor, the next of its transcript, and, given change, moves the task to
	// change.State from one of change.From(), in one transaction; it answers the entry and whether it recorded it, or
	// the entry already numbered e.Seq unchanged. ErrEnded once the task has ended, ErrTransition, and a validation
	// error for a number past the next.
	Append(ctx context.Context, actor, taskID uuid.UUID, e Entry, change *StateChange) (Entry, bool, error)
}

// Service keeps an organization's agents and tasks for the viewers who read the organization: every operation checks
// org.read through the authorizer first, and answers orgs.ErrNotFound without it, as for an organization that isn't
// there. A task that names a repository is the same to a viewer who doesn't read the repository, and a task of a
// guarded kind to a viewer who doesn't read the issue it is about (Guard).
type Service struct {
	store Store
	authz *auth.Authorizer
	// providers are the names of the model providers the installation knows, sorted.
	providers []string
	// issueKinds are the kinds of the tasks that are about an issue (Guard).
	issueKinds []string
	// notifier says when an organization's settings or tasks may have changed, for those who follow them; nil, which
	// never says, leaves followers to read again once a minute.
	notifier live.Notifier
	// markdown renders its tasks' summaries and transcripts; nil leaves their HTML empty.
	markdown Markdown
}

// NewService returns a Service over store that checks permissions with authz.
func NewService(store Store, authz *auth.Authorizer) *Service {
	return &Service{store: store, authz: authz}
}

// Guard has the service show a task of kind, which is about an issue, only to viewers who read that issue, beside
// repo.read on the repository it names: they hold issues.read at the organization, on the repository the issue
// belongs to now, or on the issue itself. A slice whose tasks carry an issue's title, description or chat guards their kind, so the tasks show
// no more than the issue does. Call it while wiring, before the service serves.
func (s *Service) Guard(kind string) {
	s.issueKinds = append(s.issueKinds, kind)
}

// ReadableTasks says which of an organization's tasks a viewer may read: those that name no repository or one of
// RepoIDs, and, of the kinds in IssueKinds, only those about an issue in one of IssueScopeIDs, repositories and single issues. IssueKinds is empty for a
// viewer who reads every issue of the organization.
type ReadableTasks struct {
	RepoIDs       []uuid.UUID
	IssueKinds    []string
	IssueScopeIDs []uuid.UUID
}

// Reads reports whether the viewer may read the task.
func (r ReadableTasks) Reads(t Task) bool {
	if t.RepoID != uuid.Nil && !slices.Contains(r.RepoIDs, t.RepoID) {
		return false
	}
	return !slices.Contains(r.IssueKinds, t.Kind) || slices.Contains(r.IssueScopeIDs, t.IssueRepoID) || slices.Contains(r.IssueScopeIDs, t.SubjectIssueID)
}

// readableTasks says which of the organization's tasks v, who holds permissions there, may read.
func (s *Service) readableTasks(ctx context.Context, v Viewer, orgID uuid.UUID, permissions []string) (ReadableTasks, error) {
	repoIDs, err := s.authz.Repositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return ReadableTasks{}, fmt.Errorf("listing the repositories the viewer reads: %w", err)
	}
	out := ReadableTasks{RepoIDs: repoIDs}
	if len(s.issueKinds) == 0 || slices.Contains(permissions, permIssuesRead) {
		return out, nil
	}
	out.IssueKinds = s.issueKinds
	out.IssueScopeIDs, err = s.authz.IssueScopes(ctx, v.ID, orgID, permIssuesRead)
	if err != nil {
		return ReadableTasks{}, fmt.Errorf("listing the scopes whose issues the viewer reads: %w", err)
	}
	return out, nil
}

// orgPermissions returns what v holds at the organization, or orgs.ErrNotFound without org.read.
func (s *Service) orgPermissions(ctx context.Context, v Viewer, orgID uuid.UUID) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeOrganization, orgID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, orgs.PermRead) {
		return nil, orgs.ErrNotFound
	}
	return permissions, nil
}

// require returns what v holds at the organization, orgs.ErrNotFound without org.read and auth.ErrForbidden without
// permission.
func (s *Service) require(ctx context.Context, v Viewer, orgID uuid.UUID, permission string) ([]string, error) {
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(permissions, permission) {
		return nil, fmt.Errorf("%w: %s at the organization", auth.ErrForbidden, permission)
	}
	return permissions, nil
}

// person refuses an agent acting as itself: an agent's task acts within its assigner's permissions, and an agent that
// made agents or assigned tasks would give them its own instead.
func person(v Viewer, what string) error {
	if v.Kind == auth.KindAgent {
		return fmt.Errorf("%w: an agent %s; a person does", auth.ErrForbidden, what)
	}
	return nil
}

// reads reports whether v reads the repository, which takes repo.read there.
func (s *Service) reads(ctx context.Context, v Viewer, repoID uuid.UUID) (bool, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return false, fmt.Errorf("reading the viewer's permissions on the repository: %w", err)
	}
	return slices.Contains(permissions, repos.PermRead), nil
}

// onOrg gives the span of an operation on the organization's agents or tasks the organization's ID and attrs.
func onOrg(orgID uuid.UUID, attrs ...attribute.KeyValue) trace.SpanStartOption {
	return trace.WithAttributes(append(attrs, attribute.String("cobranch.organization.id", orgID.String()))...)
}

// recordFailure records err on span, wrapped with what the operation was doing unless it is one of the domain's own, and
// returns it.
func recordFailure(span trace.Span, what string, err error) error {
	if err == nil {
		return nil
	}
	err = wrap(what, err)
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
	return err
}

// wrap keeps the domain's own errors as they are and gives any other what's context.
func wrap(what string, err error) error {
	var verr *orgs.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &verr), errors.Is(err, orgs.ErrNotFound), errors.Is(err, auth.ErrForbidden), errors.Is(err, ErrNameTaken),
		errors.Is(err, ErrBuiltIn), errors.Is(err, ErrEnded), errors.Is(err, ErrChanged), errors.Is(err, ErrProviderInUse),
		errors.Is(err, ErrDeclared), errors.Is(err, ErrSeesOrganization), errors.Is(err, orgs.ErrGranted):
		return err
	}
	return fmt.Errorf("%s: %w", what, err)
}

// Agents lists the organization's agents by name, each with its grants: its own, and those of the repositories v
// reads; it takes org.read.
func (s *Service) Agents(ctx context.Context, v Viewer, orgID uuid.UUID) ([]Agent, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Agents", onOrg(orgID))
	defer span.End()
	if _, err := s.orgPermissions(ctx, v, orgID); err != nil {
		return nil, recordFailure(span, "listing the agents", err)
	}
	list, err := s.store.Agents(ctx, orgID)
	if err != nil || !slices.ContainsFunc(list, Agent.Declared) {
		return list, recordFailure(span, "listing the agents", err)
	}
	readable, err := s.authz.Repositories(ctx, v.ID, orgID, repos.PermRead)
	if err != nil {
		return nil, recordFailure(span, "listing the repositories the viewer reads", err)
	}
	return slices.DeleteFunc(list, func(a Agent) bool { return a.Declared() && !slices.Contains(readable, a.RepoID) }), nil
}

// Agent finds one of the organization's agents with its grants; it takes org.read, and repo.read on the repository
// that declares it.
func (s *Service) Agent(ctx context.Context, v Viewer, orgID, id uuid.UUID) (Agent, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Agent", onOrg(orgID, attribute.String("cobranch.agent.id", id.String())))
	defer span.End()
	if _, err := s.orgPermissions(ctx, v, orgID); err != nil {
		return Agent{}, recordFailure(span, "finding the agent", err)
	}
	a, err := s.store.Agent(ctx, orgID, id)
	if err == nil && a.Declared() {
		var reads bool
		if reads, err = s.reads(ctx, v, a.RepoID); err == nil && !reads {
			err = orgs.ErrNotFound
		}
	}
	if err != nil {
		return Agent{}, recordFailure(span, "finding the agent", err)
	}
	return a, nil
}

// orgAgent finds one of the organization's own agents, which its settings pages define: ErrDeclared for one a
// repository declares, which the API changes nothing of.
func (s *Service) orgAgent(ctx context.Context, orgID, id uuid.UUID) (Agent, error) {
	a, err := s.store.Agent(ctx, orgID, id)
	switch {
	case err != nil:
		return Agent{}, fmt.Errorf("finding the agent: %w", err)
	case a.Declared():
		return Agent{}, ErrDeclared
	}
	return a, nil
}

// roles holds the roles an organization grants at each scope, read once each.
type roles struct {
	store   Store
	orgID   uuid.UUID
	byScope map[auth.Scope][]orgs.Role
}

// find finds the role of id the organization grants where a grant on repoID applies: at the organization for
// uuid.Nil, and otherwise on its repositories.
func (r *roles) find(ctx context.Context, id, repoID uuid.UUID) (orgs.Role, bool, error) {
	scope := auth.ScopeOrganization
	if repoID != uuid.Nil {
		scope = auth.ScopeRepository
	}
	list, ok := r.byScope[scope]
	if !ok {
		var err error
		if list, err = r.store.Roles(ctx, r.orgID, scope); err != nil {
			return orgs.Role{}, false, fmt.Errorf("listing the roles: %w", err)
		}
		r.byScope[scope] = list
	}
	i := slices.IndexFunc(list, func(role orgs.Role) bool { return role.ID == id })
	if i < 0 {
		return orgs.Role{}, false, nil
	}
	return list[i], true, nil
}

// grant checks one of a new agent's first grants: a role the organization grants where it applies, which v, holding
// atOrg at the organization, holds every permission of; on a repository, the role's repository permissions, on one
// of the organization's repositories v reads. It answers the grant with its names.
func (s *Service) grant(ctx context.Context, v Viewer, orgID uuid.UUID, knownRoles *roles, orgPermissions []string, g Grant) (Grant, error) {
	role, ok, err := knownRoles.find(ctx, g.RoleID, g.RepoID)
	if err != nil {
		return g, err
	}
	if !ok {
		return g, invalid("grants", "role.invalid", "not a role this organization grants there")
	}
	g.RoleName = role.Name
	if g.RepoID == uuid.Nil {
		if !auth.Covers(orgPermissions, role.Permissions) {
			return g, fmt.Errorf("%w: giving an agent %s takes every permission of the role", auth.ErrForbidden, role.Name)
		}
		return g, nil
	}
	slug, err := s.store.Repository(ctx, orgID, g.RepoID)
	if errors.Is(err, orgs.ErrNotFound) {
		return g, invalid("grants", "repository.invalid", "not a repository of this organization")
	}
	if err != nil {
		return g, fmt.Errorf("finding the repository: %w", err)
	}
	g.RepoSlug = slug
	onRepo, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, g.RepoID)
	if err != nil {
		return g, fmt.Errorf("reading the viewer's permissions on the repository: %w", err)
	}
	permissions := repos.RepositoryPermissions(role.Permissions)
	switch {
	case !slices.Contains(onRepo, repos.PermRead):
		return g, invalid("grants", "repository.invalid", "not a repository of this organization")
	case len(permissions) == 0:
		return g, invalid("grants", "role.invalid", "not a role this repository grants")
	case !auth.Covers(onRepo, permissions):
		return g, fmt.Errorf("%w: giving an agent %s on %s takes every permission it gives there", auth.ErrForbidden, role.Name, slug)
	}
	return g, nil
}

// withReadGrants is grants with Guest at the organization added unless one of them already reads it: every agent sees its
// organization, as its members do, or it couldn't read the conversations it is asked in. Its creator holds org.read,
// so Guest is always theirs to give.
func withReadGrants(ctx context.Context, knownRoles *roles, grants []Grant) ([]Grant, error) {
	for _, g := range grants {
		if g.RepoID != uuid.Nil {
			continue
		}
		role, ok, err := knownRoles.find(ctx, g.RoleID, uuid.Nil)
		if err != nil {
			return nil, err
		}
		if ok && slices.Contains(role.Permissions, orgs.PermRead) {
			return grants, nil
		}
	}
	return append([]Grant{{RoleID: auth.RoleGuest, RoleName: "Guest"}}, grants...), nil
}

// CreateAgent makes an agent of the organization with in's first grants, each a role whose permissions v holds where
// it applies, and Guest at the organization unless one of them reads it; it takes agents.create, and no
// org.grants.manage. An agent makes no agents.
func (s *Service) CreateAgent(ctx context.Context, v Viewer, orgID uuid.UUID, in Input) (Agent, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.CreateAgent", onOrg(orgID))
	defer span.End()
	if err := person(v, "makes no agents"); err != nil {
		return Agent{}, recordFailure(span, "creating the agent", err)
	}
	orgPermissions, err := s.require(ctx, v, orgID, PermCreate)
	if err != nil {
		return Agent{}, recordFailure(span, "creating the agent", err)
	}
	if in, err = ValidateInput(in); err != nil {
		return Agent{}, recordFailure(span, "creating the agent", err)
	}
	knownRoles := &roles{store: s.store, orgID: orgID, byScope: map[auth.Scope][]orgs.Role{}}
	a := Agent{OrgID: orgID, Name: in.Name, Username: in.Username, Description: in.Description, Instructions: in.Instructions,
		CreatedBy: &Principal{ID: v.ID, DisplayName: v.DisplayName, Username: v.Username}, Version: 1}
	for _, g := range in.Grants {
		g, err := s.grant(ctx, v, orgID, knownRoles, orgPermissions, g)
		if err != nil {
			return Agent{}, recordFailure(span, "checking the agent's grants", err)
		}
		a.Grants = append(a.Grants, g)
	}
	if a.Grants, err = withReadGrants(ctx, knownRoles, a.Grants); err != nil {
		return Agent{}, recordFailure(span, "checking the agent's grants", err)
	}
	if a.ID, err = uuid.NewV7(); err != nil {
		return Agent{}, recordFailure(span, "making the agent's ID", err)
	}
	span.SetAttributes(attribute.String("cobranch.agent.id", a.ID.String()))
	if err := s.store.CreateAgent(ctx, v.ID, a); err != nil {
		return Agent{}, recordFailure(span, "recording the agent", err)
	}
	agent, err := s.store.Agent(ctx, orgID, a.ID)
	return agent, recordFailure(span, "reading the agent", err)
}

// UpdateAgent changes one of the organization's agents from version, or from any version for AnyVersion; it takes
// being its creator, or org.principals.manage. Its cap is a budget, so changing it takes a person holding
// org.principals.manage, as picking its model does: neither its creator alone nor an agent, which a task's token acts as,
// lifts it.
func (s *Service) UpdateAgent(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64, c Change) (Agent, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.UpdateAgent", onOrg(orgID, attribute.String("cobranch.agent.id", id.String())))
	defer span.End()
	if c.Cap != nil {
		if err := person(v, "sets no cap"); err != nil {
			return Agent{}, recordFailure(span, "changing the agent", err)
		}
	}
	permissions, err := s.orgPermissions(ctx, v, orgID)
	if err != nil {
		return Agent{}, recordFailure(span, "changing the agent", err)
	}
	a, err := s.orgAgent(ctx, orgID, id)
	if err != nil {
		return Agent{}, recordFailure(span, "finding the agent", err)
	}
	manages := slices.Contains(permissions, orgs.PermPrincipalsManage)
	switch {
	case !manages && (a.CreatedBy == nil || a.CreatedBy.ID != v.ID):
		return Agent{}, recordFailure(span, "changing the agent", fmt.Errorf("%w: changing another's agent takes %s", auth.ErrForbidden, orgs.PermPrincipalsManage))
	case !manages && c.Cap != nil:
		return Agent{}, recordFailure(span, "changing the agent", fmt.Errorf("%w: setting an agent's cap takes %s", auth.ErrForbidden, orgs.PermPrincipalsManage))
	}
	if c, err = ValidateChange(c); err != nil {
		return Agent{}, recordFailure(span, "changing the agent", err)
	}
	a, err = s.store.UpdateAgent(ctx, v.ID, orgID, id, version, c)
	return a, recordFailure(span, "changing the agent", err)
}

// DeleteAgent deletes one of the organization's agents with its grants and tasks, from version, or from any version
// for AnyVersion; it takes org.principals.manage and every permission of the roles the agent holds where they apply,
// as removing a member does. A built-in agent is never deleted: ErrBuiltIn; nor a repository's, which main's
// /cobranch.yaml retires: ErrDeclared.
func (s *Service) DeleteAgent(ctx context.Context, v Viewer, orgID, id uuid.UUID, version int64) error {
	ctx, span := tracer.Start(ctx, "agents.Service.DeleteAgent", onOrg(orgID, attribute.String("cobranch.agent.id", id.String())))
	defer span.End()
	orgPermissions, err := s.require(ctx, v, orgID, orgs.PermPrincipalsManage)
	if err != nil {
		return recordFailure(span, "deleting the agent", err)
	}
	a, err := s.orgAgent(ctx, orgID, id)
	if err != nil {
		return recordFailure(span, "finding the agent", err)
	}
	if a.BuiltIn {
		return recordFailure(span, "deleting the agent", ErrBuiltIn)
	}
	if err := s.coversGrants(ctx, v, orgID, orgPermissions, a.Grants); err != nil {
		return recordFailure(span, "deleting the agent", err)
	}
	return recordFailure(span, "deleting the agent", s.store.DeleteAgent(ctx, v.ID, orgID, id, version))
}

// GrantRole gives one of the organization's agents another role at the organization, as granting a member one does:
// it takes org.grants.manage and every permission of the role. A repository's agent holds what main's /cobranch.yaml
// declares: ErrDeclared. It answers orgs.ErrGranted when the agent holds the role.
func (s *Service) GrantRole(ctx context.Context, v Viewer, orgID, id, roleID uuid.UUID) error {
	ctx, span := tracer.Start(ctx, "agents.Service.GrantRole", onOrg(orgID, attribute.String("cobranch.agent.id", id.String()),
		attribute.String("cobranch.role.id", roleID.String())))
	defer span.End()
	if err := s.orgRole(ctx, v, orgID, id, roleID, "giving an agent"); err != nil {
		return recordFailure(span, "granting the agent the role", err)
	}
	return recordFailure(span, "granting the agent the role", s.store.GrantRole(ctx, v.ID, orgID, id, roleID))
}

// RevokeRole takes a role at the organization from one of its agents, under the same rules as GrantRole. The agent
// keeps a role that reads the organization (ErrSeesOrganization), as it gets one when it is made: grant it another
// first. It answers orgs.ErrNotFound when the agent doesn't hold the role.
func (s *Service) RevokeRole(ctx context.Context, v Viewer, orgID, id, roleID uuid.UUID) error {
	ctx, span := tracer.Start(ctx, "agents.Service.RevokeRole", onOrg(orgID, attribute.String("cobranch.agent.id", id.String()),
		attribute.String("cobranch.role.id", roleID.String())))
	defer span.End()
	if err := s.orgRole(ctx, v, orgID, id, roleID, "taking from an agent"); err != nil {
		return recordFailure(span, "revoking the agent's role", err)
	}
	return recordFailure(span, "revoking the agent's role", s.store.RevokeRole(ctx, v.ID, orgID, id, roleID))
}

// orgRole holds the checks of GrantRole and RevokeRole: v holds org.grants.manage and every permission of roleID, a
// role the organization grants at the organization, and id is one of the organization's own agents; what names the
// change in a refusal.
func (s *Service) orgRole(ctx context.Context, v Viewer, orgID, id, roleID uuid.UUID, what string) error {
	orgPermissions, err := s.require(ctx, v, orgID, orgs.PermGrantsManage)
	if err != nil {
		return err
	}
	if _, err := s.orgAgent(ctx, orgID, id); err != nil {
		return err
	}
	knownRoles := &roles{store: s.store, orgID: orgID, byScope: map[auth.Scope][]orgs.Role{}}
	role, ok, err := knownRoles.find(ctx, roleID, uuid.Nil)
	switch {
	case err != nil:
		return err
	case !ok:
		return invalid("roleID", "role.invalid", "not a role this organization grants")
	case !auth.Covers(orgPermissions, role.Permissions):
		return fmt.Errorf("%w: %s %s takes every permission of the role", auth.ErrForbidden, what, role.Name)
	}
	return nil
}

// coversGrants refuses grants v, holding atOrg at the organization, doesn't hold every permission of where they apply.
func (s *Service) coversGrants(ctx context.Context, v Viewer, orgID uuid.UUID, orgPermissions []string, grants []Grant) error {
	knownRoles := &roles{store: s.store, orgID: orgID, byScope: map[auth.Scope][]orgs.Role{}}
	for _, g := range grants {
		role, ok, err := knownRoles.find(ctx, g.RoleID, g.RepoID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		viewerPermissions, permissions := orgPermissions, role.Permissions
		if g.RepoID != uuid.Nil {
			if viewerPermissions, err = s.authz.Holds(ctx, v.ID, auth.ScopeRepository, g.RepoID); err != nil {
				return fmt.Errorf("reading the viewer's permissions on the repository: %w", err)
			}
			permissions = repos.RepositoryPermissions(permissions)
		}
		if !auth.Covers(viewerPermissions, permissions) {
			return fmt.Errorf("%w: deleting an agent that holds %s takes every permission it gives", auth.ErrForbidden, g.RoleName)
		}
	}
	return nil
}
