// Package agents holds an organization's agents and their tasks: an agent is a principal its organization owns, which
// members create and assign tasks to, and a task does no more than both its agent and its assigner may
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/agents.mdx, "Agents" and "Tasks").
package agents

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
)

// The permissions agents take, at the organization.
const (
	// PermCreate creates agents, each with grants its creator holds.
	PermCreate = "agents.create"
	// PermAssign assigns tasks to the organization's agents.
	PermAssign = "agents.assign"
	// permIssuesRead is the issues' own, issues.PermRead, named here since the issues service uses this one: it reads
	// the issue a task is about (Service.Guard).
	permIssuesRead = "issues.read"
)

// KindAssigned is the kind of a task a principal assigned. Other slices add kinds of their own for the tasks Cobranch
// starts itself.
const KindAssigned = "assigned"

// Limits of what an agent and a task hold.
const (
	MaxName         = 100
	MaxDescription  = 1000
	MaxInstructions = 20000
	MaxTitle        = 200
	MaxGrants       = 20
	// MaxPage is the most tasks a page lists.
	MaxPage = 100
)

// The domain's own errors, beside orgs.ErrNotFound for an agent or a task that isn't there or the viewer may not see.
var (
	// ErrNameTaken is a name another of the organization's agents has, in any case.
	ErrNameTaken = errors.New("another agent of the organization has this name")
	// ErrBuiltIn is a change that a built-in agent refuses: it is never deleted.
	ErrBuiltIn = errors.New("a built-in agent is never deleted")
	// ErrEnded is a cancellation of a task that has ended.
	ErrEnded = errors.New("the task has ended")
	// ErrChanged is a change from a version that is no longer the latest.
	ErrChanged = errors.New("it changed since it was read")
	// ErrSeesOrganization is a revocation that would leave an agent without a role that reads its organization; it is
	// the organizations' own error, which an edit of a role that does so answers too.
	ErrSeesOrganization = orgs.ErrAgentSeesOrganization
)

// AnyVersion changes whichever version is there (If-Match: *).
const AnyVersion int64 = -1

// Viewer is who an operation runs for: a signed-in user, or the user or API key a credential acts as.
type Viewer = auth.User

// EmailDomain is the domain of every agent's email, which migration 00042's trigger gives it as it is made: a
// top-level domain that never resolves, so no mail goes anywhere, the same whatever the installation's host.
const EmailDomain = "agents.cobranch.invalid"

// Email is the email of the agent id, verified, with which its harness commits, so that the push worker maps the
// agent's commits to the agent.
func Email(id uuid.UUID) string {
	return id.String() + "@" + EmailDomain
}

// Principal is who created an agent, assigned a task or cancelled it.
type Principal struct {
	ID          uuid.UUID
	DisplayName string
	// Username is its username; empty for a principal that holds none.
	Username string
}

// Grant is a role an agent holds: at its organization, or on one of the organization's repositories.
type Grant struct {
	RoleID   uuid.UUID
	RoleName string
	// RepoID is the repository the grant is on; uuid.Nil at the organization.
	RepoID uuid.UUID
	// RepoSlug is that repository's slug; empty at the organization.
	RepoSlug string
}

// Agent is one of an organization's agents, by the principal of kind agent it is: the organization's own, which its
// settings pages define, or one of its repositories', which the repository's main /cobranch.yaml declares.
type Agent struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// RepoID is the repository whose main /cobranch.yaml declares it, and RepoSlug its slug; uuid.Nil and empty for an
	// organization's agent.
	RepoID   uuid.UUID
	RepoSlug string
	Name     string
	// Username names it installation-wide, a repository's agent by its name in main's /cobranch.yaml; empty for a
	// repository's agent whose name another principal held first, which doesn't resolve until the file renames it.
	Username    string
	Description string
	// Instructions are the standing instructions, in Markdown, that every task of it starts from.
	Instructions string
	// BuiltIn is whether Cobranch made it for the organization: it is never deleted.
	BuiltIn bool
	// CreatedBy is who created it; nil for a built-in agent, and once its creator is gone.
	CreatedBy *Principal
	CreatedAt time.Time
	UpdatedAt time.Time
	// Version counts its changes from 1: it is its ETag.
	Version int64
	// Grants are the roles it holds, those at the organization first.
	Grants []Grant
	// Provider and Model are the provider and the model its tasks run on; empty until an admin picks them.
	Provider string
	Model    string
	// Image is the container image its tasks run in; empty for the installation's.
	Image string
	// Secrets are the secrets its tasks receive, each an environment variable named by its key from the secret its
	// value names.
	Secrets map[string]uuid.UUID
	// Cap is the most one of its tasks may spend; 0 for none.
	Cap USD
	// Permissions are what a repository's agent declares it may do on its repository, sorted; nil for an
	// organization's agent, whose grants say what it may do.
	Permissions []string
	// Line is the line of a repository's agent's name in main's /cobranch.yaml; 0 for an organization's agent.
	Line int
	// RetiredAt is when main's /cobranch.yaml stopped declaring a repository's agent, which then takes no task; nil
	// while it declares it, and for an organization's agent.
	RetiredAt *time.Time
}

// Declared reports whether a's repository's main /cobranch.yaml declares it, rather than its organization's settings
// pages: the API changes nothing of it.
func (a Agent) Declared() bool {
	return a.RepoID != uuid.Nil
}

// Input is what a new agent holds: its name, username, description, instructions and first grants.
type Input struct {
	Name string
	// Username is the username it takes, which nobody may hold; empty for its name shaped to fit, after its
	// organization's slug when taken, numbered when that is taken too.
	Username     string
	Description  string
	Instructions string
	// Grants are the roles it starts with, each one its creator holds every permission of where it applies.
	Grants []Grant
}

// Change is a change to an agent: each field that isn't nil replaces its own.
type Change struct {
	Name *string
	// Username is a new username for it; its old one is free at once.
	Username     *string
	Description  *string
	Instructions *string
	// Cap is the agent's own cap; 0 for none.
	Cap *USD
}

// TaskState is where a task stands.
type TaskState string

// The task states.
const (
	// TaskQueued waits for the controller to run it.
	TaskQueued TaskState = "queued"
	// TaskRunning runs in its pod.
	TaskRunning TaskState = "running"
	// TaskWaiting waits for an answer in its thread.
	TaskWaiting TaskState = "waiting"
	// TaskSucceeded ended with the agent's summary.
	TaskSucceeded TaskState = "succeeded"
	// TaskFailed ended without finishing, for the reason it gives.
	TaskFailed TaskState = "failed"
	// TaskCancelled ended because someone cancelled it.
	TaskCancelled TaskState = "cancelled"
)

// TaskStates are the task states, in the order a task goes through them.
var TaskStates = []TaskState{TaskQueued, TaskRunning, TaskWaiting, TaskSucceeded, TaskFailed, TaskCancelled}

// Active reports whether a task in the state has yet to end.
func (s TaskState) Active() bool {
	return s == TaskQueued || s == TaskRunning || s == TaskWaiting
}

// Task is a task of one of the organization's agents, which its organization numbers.
type Task struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// OrgSlug is its organization's slug, which its rendered Markdown's relative links resolve under.
	OrgSlug string
	Number  int64
	Agent   Principal
	// Kind is what the task is for: KindAssigned, or the kind of a task Cobranch starts itself.
	Kind string
	// AssignedBy is its assigner, whose permissions cap it: the agent itself for a task Cobranch starts, and nil once
	// the assigner is gone, when the task may do nothing.
	AssignedBy   *Principal
	Title        string
	Instructions string
	// RepoID and RepoSlug name the repository it works in; uuid.Nil and empty for none.
	RepoID   uuid.UUID
	RepoSlug string
	// BranchID and Branch name the branch of that repository it works on; uuid.Nil and empty for none.
	BranchID uuid.UUID
	Branch   string
	// ThreadID is the thread of that branch's chat it talks in; uuid.Nil for none.
	ThreadID uuid.UUID
	// IssueID is the issue it works on, for a task its assignment to the issue gave it; uuid.Nil for none.
	IssueID uuid.UUID
	// SubjectIssueID is the issue it is about, whether it works on it or talks in its chat; uuid.Nil for none, and for
	// an issue deleted since.
	SubjectIssueID uuid.UUID
	// IssueRepoID is the repository that the issue it is about belongs to now; uuid.Nil for none, and for an issue without one or deleted since.
	IssueRepoID uuid.UUID
	// SHA is the commit it works at, such as the head a review task reviews; empty for none.
	SHA string
	// RunID and RunNumber name the job's run a task of KindJob is; uuid.Nil and 0 for none, and once the run is gone.
	RunID     uuid.UUID
	RunNumber int64
	// Private is whether its assigner asked for it in their private conversation: it shows what it is and where it
	// works to them alone, and to others only Redacted, as a place in its agent's queue.
	Private bool
	State   TaskState
	// Reason says why it failed or was cancelled; empty otherwise.
	Reason string
	// StartProblem is what its newest pod, which the cluster took and hasn't started, waits for while the task runs or
	// waits; nil otherwise.
	StartProblem *jobs.StartProblem
	// Summary is what the agent said it did, once it ended, in Markdown, and SummaryHTML that rendered (Markdown);
	// empty for none, or where the service renders no Markdown.
	Summary     string
	SummaryHTML string
	CancelledBy *Principal
	CreatedAt   time.Time
	// StartedAt and EndedAt are zero until it starts, and until it ends.
	StartedAt time.Time
	EndedAt   time.Time
	// Version counts its changes from 1: it is its ETag.
	Version int64
	// Spent is what its model's calls cost so far, at its organization's prices, and InputTokens and OutputTokens the
	// tokens they read and wrote.
	Spent        USD
	InputTokens  int64
	OutputTokens int64
	// CacheReadTokens and CacheWriteTokens are those of InputTokens read from the provider's cache and written to it.
	CacheReadTokens  int64
	CacheWriteTokens int64
	// Cap is the most it may spend, as its agent now caps it; 0 for none.
	Cap USD
}

// ByCobranch reports whether Cobranch started the task itself, so its agent's own grants alone cap it.
func (t Task) ByCobranch() bool {
	return t.AssignedBy != nil && t.AssignedBy.ID == t.Agent.ID
}

// HiddenFrom reports whether the task is private to someone other than viewer, the principal whose private records a
// request reads (auth.PrivateFor): a private task once its assigner is gone is everyone's to keep out of.
func (t Task) HiddenFrom(viewer uuid.UUID) bool {
	return t.Private && (t.AssignedBy == nil || t.AssignedBy.ID != viewer)
}

// Redacted is the task as others than its assigner see a private one: its number, agent, kind, state and times, which
// place it in its agent's queue, and nothing of who asked for it, what it is, where it works or how it went.
func (t Task) Redacted() Task {
	return Task{ID: t.ID, OrgID: t.OrgID, OrgSlug: t.OrgSlug, Number: t.Number, Agent: t.Agent, Kind: t.Kind, Private: true, State: t.State,
		CreatedAt: t.CreatedAt, StartedAt: t.StartedAt, EndedAt: t.EndedAt, Version: t.Version}
}

// TaskInput is a task to assign: its title and instructions, and perhaps where it works. A branch takes its repository,
// by its ID or its name, and a thread takes its branch.
type TaskInput struct {
	Title        string
	Instructions string
	RepoID       uuid.UUID
	BranchID     uuid.UUID
	// Branch names the branch, without refs/heads/, when BranchID doesn't.
	Branch string
	// Archived says BranchID names one of the repository's archived branches, which the task reads at the head it was
	// archived at and pushes nothing to; a live branch otherwise. An archived branch takes its ID, since its name may
	// be another's.
	Archived bool
	ThreadID uuid.UUID
}

// TaskFilter narrows a list of tasks: each field set keeps only the tasks that match it.
type TaskFilter struct {
	AgentID uuid.UUID
	States  []TaskState
	RepoID  uuid.UUID
	// BranchID keeps the tasks that work on one branch, live or archived.
	BranchID uuid.UUID
	// Before keeps the tasks numbered below it, for the next page; 0 for the newest.
	Before int64
}

// TaskPage is a page of tasks, newest first, and the number the next page starts below; 0 after the last.
type TaskPage struct {
	Tasks []Task
	Next  int64
}

// invalid is a validation error of field.
func invalid(field, code, message string) error {
	return &orgs.ValidationError{Field: field, Code: code, Message: message}
}

// username reads an agent's username as auth.ParseUsername reads anyone's, refusing it with a *ValidationError of
// field username.
func username(s string) (string, error) {
	name, err := auth.ParseUsername("username", s)
	if err != nil {
		return "", fmt.Errorf("reading the username: %w", err)
	}
	return name, nil
}

// text trims s and refuses it when it runs past most characters, or is empty while required.
func text(s string, required bool, most int, field, code, message string) (string, error) {
	s = strings.TrimSpace(s)
	if (required && s == "") || utf8.RuneCountInString(s) > most || !utf8.ValidString(s) {
		return s, invalid(field, code, message)
	}
	return s, nil
}

// ValidateInput normalizes in, or refuses it: a name of 1 to 100 characters, a description of at most 1000, standing
// instructions of at most 20000, and at most 20 grants, none twice.
func ValidateInput(in Input) (Input, error) {
	var err error
	if in.Name, err = text(in.Name, true, MaxName, "name", "agent.name_invalid", "an agent's name is 1 to 100 characters"); err != nil {
		return in, err
	}
	if in.Description, err = text(in.Description, false, MaxDescription, "description", "agent.description_invalid", "an agent's description is at most 1000 characters"); err != nil {
		return in, err
	}
	if in.Instructions, err = text(in.Instructions, false, MaxInstructions, "instructions", "agent.instructions_invalid", "an agent's instructions are at most 20000 characters"); err != nil {
		return in, err
	}
	if in.Username != "" {
		if in.Username, err = username(in.Username); err != nil {
			return in, err
		}
	}
	if len(in.Grants) > MaxGrants {
		return in, invalid("grants", "agent.grants_invalid", "an agent starts with at most 20 grants")
	}
	for i, g := range in.Grants {
		if slices.ContainsFunc(in.Grants[:i], func(o Grant) bool { return o.RoleID == g.RoleID && o.RepoID == g.RepoID }) {
			return in, invalid("grants", "agent.grants_invalid", "each grant is given once")
		}
	}
	return in, nil
}

// ValidateChange normalizes c, or refuses it as ValidateInput refuses an agent's fields and ValidateCap its cap.
func ValidateChange(c Change) (Change, error) {
	in, err := ValidateInput(Input{Name: deref(c.Name, "-"), Description: deref(c.Description, ""), Instructions: deref(c.Instructions, "")})
	if err != nil {
		return c, err
	}
	if c.Name != nil {
		c.Name = &in.Name
	}
	if c.Username != nil {
		name, err := username(*c.Username)
		if err != nil {
			return c, err
		}
		c.Username = &name
	}
	if c.Description != nil {
		c.Description = &in.Description
	}
	if c.Instructions != nil {
		c.Instructions = &in.Instructions
	}
	if c.Cap != nil {
		if err := ValidateCap(*c.Cap); err != nil {
			return c, err
		}
	}
	return c, nil
}

// deref is *p, or otherwise for nil.
func deref(p *string, otherwise string) string {
	if p == nil {
		return otherwise
	}
	return *p
}

// ValidateTask normalizes in, or refuses it: a title of 1 to 200 characters, instructions of at most 20000, a branch
// only with its repository and a thread only with its branch.
func ValidateTask(in TaskInput) (TaskInput, error) {
	var err error
	if in.Title, err = text(in.Title, true, MaxTitle, "title", "task.title_invalid", "a task's title is 1 to 200 characters"); err != nil {
		return in, err
	}
	if in.Instructions, err = text(in.Instructions, false, MaxInstructions, "instructions", "task.instructions_invalid", "a task's instructions are at most 20000 characters"); err != nil {
		return in, err
	}
	in.Branch = strings.TrimPrefix(strings.TrimSpace(in.Branch), "refs/heads/")
	hasBranch := in.BranchID != uuid.Nil || in.Branch != ""
	switch {
	case hasBranch && in.RepoID == uuid.Nil:
		return in, invalid("branch", "task.branch_invalid", "a branch takes its repository")
	case in.ThreadID != uuid.Nil && !hasBranch:
		return in, invalid("threadID", "task.thread_invalid", "a thread takes its branch")
	case in.Archived && in.BranchID == uuid.Nil:
		return in, invalid("branch", "task.branch_invalid", "an archived branch takes its ID")
	}
	return in, nil
}
