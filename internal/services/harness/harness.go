// Package harness works an agent's task in its pod. It asks the agent's model for its next turn, runs the tools the
// model calls, and records each step in the task's transcript through Cobranch's API before it takes the next, so a pod
// that restarts rebuilds the conversation from the transcript and carries on. Cobranch's API, the model and the tools
// are its ports, which adapters implement: the loop is the same whatever the provider.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"

	"cobranch.dev/internal/services/agents"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/harness")

// Limits of a task's work.
const (
	// MaxOutput is the most bytes of a tool's output that the transcript keeps and the model sees; a result says so when
	// it cut the rest.
	MaxOutput = 64 << 10
	// DefaultMaxTurns is the most turns of its model a task takes, unless the harness is told otherwise.
	DefaultMaxTurns = 200
)

// ErrRefused is Cobranch refusing the task's token: the task ended, someone cancelled it, or the token expired.
var ErrRefused = errors.New("cobranch refused the task's token")

// ErrModelRefused is the model's provider refusing a request it would refuse again, such as one for a model it doesn't
// know or with a key it doesn't take, unlike a failure that a retry may get past.
var ErrModelRefused = errors.New("the model's provider refused the request")

// Cobranch is the API the harness works its task through, as the task's own token.
type Cobranch interface {
	// Work answers the task the token works.
	Work(ctx context.Context) (agents.Work, error)
	// Transcript lists every entry of the organization's task, in order.
	Transcript(ctx context.Context, org string, number int64) ([]agents.Entry, error)
	// Append records e, the next entry of the organization's task, and answers it; an entry already numbered e.Seq
	// answers that one.
	Append(ctx context.Context, org string, number int64, e agents.Entry) (agents.Entry, error)
	// Thread lists the messages of a thread of one of the organization's chats, in the order they were posted.
	Thread(ctx context.Context, org string, chat Chat, threadID uuid.UUID) ([]ChatMessage, error)
	// StartThread starts thread id of one of the organization's chats with its first message, which names the
	// artifact as its card unless it is uuid.Nil; starting it again changes nothing.
	StartThread(ctx context.Context, org string, chat Chat, id uuid.UUID, body string, artifact uuid.UUID) error
	// Post posts message id to a thread of one of the organization's chats, naming the artifact as its card unless it
	// is uuid.Nil; posting it again changes nothing.
	Post(ctx context.Context, org string, chat Chat, threadID, id uuid.UUID, body string, artifact uuid.UUID) error
	// ChatCursor answers where the updates of one of the organization's chats stand now.
	ChatCursor(ctx context.Context, org string, chat Chat) (string, error)
	// ChatUpdates waits a while for updates of one of the organization's chats after the cursor, and answers the threads
	// they changed, none when it waited in vain, and the cursor after them.
	ChatUpdates(ctx context.Context, org string, chat Chat, after string) ([]uuid.UUID, string, error)
	// Tasks lists the tasks of one of the organization's agents in the states named, newest first, at most limit of
	// them: those private to another than the task's assigner redacted (agents.Task.Redacted).
	Tasks(ctx context.Context, org string, agent uuid.UUID, states []agents.TaskState, limit int) ([]agents.Task, error)
	// CreateArtifact makes an artifact of the organization with its first version, both named a.ID, attached to a.Repo
	// or to none, and answers it; making it again answers it as it is.
	CreateArtifact(ctx context.Context, org string, a NewArtifact) (Artifact, error)
	// Artifact reads one of the organization's artifacts with its version number n, 0 for its newest.
	Artifact(ctx context.Context, org string, id uuid.UUID, n int) (Artifact, error)
	// AddArtifactVersion adds the next version of one of the organization's artifacts, made from the artifact as etag
	// names it, and answers its number and the artifact's ETag now; adding it again answers it as it is.
	// ErrArtifactChanged when the artifact changed since etag.
	AddArtifactVersion(ctx context.Context, org string, id uuid.UUID, etag string, v ArtifactVersion) (int, string, error)
	// ArtifactBody answers the bytes of the newest version of one of the organization's artifacts; the caller closes them.
	ArtifactBody(ctx context.Context, org string, id uuid.UUID) (io.ReadCloser, error)
	// AddIssueFile adds a file to one of the organization's issues, by its number, and answers the artifact it became.
	AddIssueFile(ctx context.Context, org string, number int64, f IssueFile) (uuid.UUID, error)
	// Queue answers the head of the queue of one of the organization's agents: its oldest queued tasks, at most limit,
	// oldest first as it takes them, redacted as Tasks does, and how many tasks the queue holds in all.
	Queue(ctx context.Context, org string, agent uuid.UUID, limit int) ([]agents.Task, int, error)
	// Branches lists the live branches of one of the organization's repositories, main first and then the latest
	// pushed first, without their issues.
	Branches(ctx context.Context, org, repo string) ([]Branch, error)
	// Branch reads one of the repository's live branches by its name, with its issue; ErrNotFound for none.
	Branch(ctx context.Context, org, repo, name string) (Branch, error)
	// ArchivedBranches lists the repository's archived branches that q keeps, the latest archived first, at most
	// q.Limit of them, without their issues, and whether more follow.
	ArchivedBranches(ctx context.Context, org, repo string, q ArchivedBranchQuery) ([]Branch, bool, error)
	// ArchivedBranch reads one of the repository's archived branches by its ID, with its issue; ErrNotFound for none,
	// a live branch's ID included.
	ArchivedBranch(ctx context.Context, org, repo string, id uuid.UUID) (Branch, error)
	// NumberedBranch reads the repository's branch of a number, live or archived, with its issue; ErrNotFound for none.
	NumberedBranch(ctx context.Context, org, repo string, number int32) (Branch, error)
	// DescribeBranch replaces the description of one of the repository's live branches with markdown, whatever it holds
	// now; ErrNotFound for no such branch.
	DescribeBranch(ctx context.Context, org, repo, name, markdown string) error
	// Commit reads one of the repository's commits by its full name, with its first push and the branch that brought
	// it; ErrNotFound for none.
	Commit(ctx context.Context, org, repo, sha string) (Commit, error)
	// IssueBranches lists the branches linked to one of the organization's issues, by its number, of the repositories
	// the token reads; ErrNotFound for no issue.
	IssueBranches(ctx context.Context, org string, number int64) ([]IssueBranch, error)
	// Members lists the organization's members.
	Members(ctx context.Context, org string) ([]agents.Principal, error)
	// Threads lists the threads of one of the organization's chats, newest first, each with its messages, at most limit
	// of them, and whether more follow.
	Threads(ctx context.Context, org string, chat Chat, limit int) ([]ChatThread, bool, error)
}

// ErrNotFound is a branch, a commit or an issue that Cobranch has none of, or that the task's token may not read.
var ErrNotFound = errors.New("not found")

// Branch is one of a repository's branches, live or archived, as the branches tool reads it.
type Branch struct {
	// ID names the branch for good, archived too; Name is its name, which an archived branch's shares with any branch
	// pushed under it since. Number is its running number in the repository, which it keeps for good too.
	ID       uuid.UUID
	Number   int
	Name     string
	Archived bool
	// Head is the commit it is at, or was archived at, and Commit that commit as a push recorded it; zero when none
	// did.
	Head   string
	Commit Commit
	// CreatedAt is when a push created it, and UpdatedAt when a push last moved a live one.
	CreatedAt, UpdatedAt time.Time
	// Status is a live branch's, as a request to merge into main, and Ahead and Behind its commits main lacks and
	// main's it lacks; empty and nil for main, and the counts nil until a push works them out.
	Status        string
	Ahead, Behind *int
	// ArchivedAt, ArchivedBy and Cause say when an archived branch was archived, by whom, nil once gone, and why:
	// request or push. Base is main's tip then, and Ahead its commits main lacked.
	ArchivedAt time.Time
	ArchivedBy *agents.Principal
	Cause      string
	Base       string
	// Merged is whether it merged at its head, and Merge its last merge into main; nil for none.
	Merged bool
	Merge  *BranchMerge
	// Issues are the issues it works on, which a branch read alone carries: none in a list.
	Issues []BranchIssue
	// Description is what its people wrote it changes and why, in Markdown, which a branch read alone carries; empty
	// for none, or in a list.
	Description string
}

// BranchMerge is a branch's last merge into its base: the head it brought, by whom, nil once gone, and when.
type BranchMerge struct {
	Head string
	By   *agents.Principal
	At   time.Time
}

// BranchIssue is an issue a branch works on: its key and number, such as ACME-42, title and status, and its link: the
// verb, fixes or part-of, and what made the link, the branch's name, its description or a hand.
type BranchIssue struct {
	Identifier, Title, Status, Verb, LinkOrigin string
	Number                                      int64
}

// ArchivedBranchQuery keeps the archived branches whose name holds Name, ignoring case, that Person archived, merged
// or wrote the head of, and that work on the issue of number Issue; each left out by its zero.
type ArchivedBranchQuery struct {
	Name string
	// ExactName keeps only the branches named Name itself.
	ExactName bool
	Person    uuid.UUID
	Issue     int64
	Limit     int
}

// Commit is a commit as a push recorded it.
type Commit struct {
	SHA, Subject string
	// Author is the name the commit gives its author, and AuthorPrincipal who is behind it; nil until known.
	Author          string
	AuthorPrincipal *agents.Principal
	AuthoredAt      time.Time
	// Pusher is who pushed it first, which a commit read alone carries; nil otherwise, or once gone.
	Pusher *agents.Principal
	// Branch is the branch that brought it, which a commit read alone carries; nil for none.
	Branch *CommitBranch
}

// CommitBranch is the branch that brought a commit: its ID, its name and whether it is archived.
type CommitBranch struct {
	ID       uuid.UUID
	Name     string
	Archived bool
}

// IssueBranch is a branch linked to an issue: its repository's slug, its name, and whether it was deleted since.
type IssueBranch struct {
	Repo, Name string
	Deleted    bool
}

// ChatThread is a thread of a chat with its messages.
type ChatThread struct {
	ID uuid.UUID
	// StartedBy is who started it; empty once they are gone.
	StartedBy string
	At        time.Time
	Resolved  bool
	// Anchor is the lines it is about, when it has any, and Review whether it is a review's comment.
	Anchor   *ChatAnchor
	Review   bool
	Messages []ChatMessage
}

// ChatAnchor is the lines StartLine to EndLine of the file at Path of commit SHA that a thread is about.
type ChatAnchor struct {
	SHA, Path          string
	StartLine, EndLine int
}

// ErrArtifactChanged is an artifact that changed since the version a new one was made from.
var ErrArtifactChanged = errors.New("the artifact changed since it was read")

// NewArtifact is an artifact the agent writes, with its first version.
type NewArtifact struct {
	// ID names the artifact and its first version: the call's key, so that the call run again makes nothing more.
	ID uuid.UUID
	// Repo is the slug of the repository it is attached to; empty for none.
	Repo string
	// Branch is the branch the task works on, which it came from; empty for none.
	Branch                       string
	Title, Summary, Kind, Format string
	Body, Note                   string
}

// Artifact is one of the organization's artifacts as the harness reads it.
type Artifact struct {
	ID          uuid.UUID
	Title, Kind string
	// Repo is the slug of the repository it is attached to; empty for none.
	Repo string
	// LatestVersion is its newest version's number.
	LatestVersion int
	// ETag names it as it is, for a version made from it.
	ETag string
	// Version is the version read, with its body; zero when none was.
	Version ArtifactVersion
}

// ArtifactVersion is a version of an artifact.
type ArtifactVersion struct {
	// ID names it: for a new one, the call's key.
	ID     uuid.UUID
	Number int
	// Format is its media type: text/markdown, image/svg+xml or text/html.
	Format, Body, Note string
}

// Chat names one of an organization's chats: a branch's, by its repository and name, or an archived branch's by its
// ArchivedBranchID, whose name may be another's; an issue's, by its number; or, with InConversation, the private
// conversation of the task's assigner, about the organization, about the repository Repo names or with the agent
// AgentID names.
type Chat struct {
	Repo, Branch     string
	ArchivedBranchID uuid.UUID
	IssueNumber      int64
	InConversation   bool
	AgentID          uuid.UUID
}

// ChatMessage is a message of a chat's thread, as the model reads it.
type ChatMessage struct {
	ID uuid.UUID
	// Author is who posted it; empty once they are gone.
	Author string
	// Task is the number of the agent's task it came from; 0 for a person's message.
	Task    int64
	At      time.Time
	Body    string
	Deleted bool
}

// UnfitError is a workspace that can't work any task, such as one whose image lacks a tool the harness needs: the task
// fails with its reason, at once, instead of failing again in every pod.
type UnfitError struct {
	Reason string
}

// Error is the reason the workspace is unfit.
func (e *UnfitError) Error() string { return e.Reason }

// Checkout readies the task's workspace before the harness works it, and opens and saves its files.
type Checkout interface {
	// Prepare readies the workspace for the task: Git's identity, the agent's, and its credentials; and, when the task
	// names a repository that the workspace doesn't hold yet, the repository, cloned on the branch its work goes to
	// (agents.Work.Branch). It answers the clone the workspace holds; an *UnfitError when no task can work in it.
	Prepare(ctx context.Context, w agents.Work) (Clone, error)
	// Open opens one of the workspace's files by its path there, and answers its size; the caller closes it.
	Open(path string) (io.ReadCloser, int64, error)
	// Save writes body to a file of the workspace, making its directories, and answers its size; a body that breaks off
	// leaves what was there.
	Save(path string, body io.Reader) (int64, error)
}

// Clone is the clone of the task's repository that its workspace holds.
type Clone struct {
	// Branch is the branch the clone is on, which the task's work goes to; empty when the workspace holds no clone,
	// for a task without a repository or an installation without a Git server.
	Branch string
	// Commit is the commit the clone is at, detached, for a task that works at one, such as a review; empty for a clone
	// on Branch's head.
	Commit string
	// Fresh is whether Prepare just made the clone.
	Fresh bool
}

// Model is the agent's model, behind its provider's adapter.
type Model interface {
	// Next asks the model for its next turn of the conversation r holds.
	Next(ctx context.Context, r Request) (Turn, error)
}

// Tool is a tool the model may call.
type Tool interface {
	// Spec describes the tool to the model.
	Spec() Spec
	// Run runs the call and answers its output for the model. An error is shown to the model as the call's failure.
	Run(ctx context.Context, c Call) (string, error)
}

// Kind fits the harness to one kind of task, such as the reviews of the agents that reviewers name: what its tasks get
// beside the agent's own tools and instructions, and what one must have done before it succeeds.
type Kind interface {
	// Prepare readies the task w, as each pod starts it, and answers the kit it works with; or, through Kit.End, how it
	// ends without asking the model at all. An error is one a restart may get past.
	Prepare(ctx context.Context, w agents.Work) (Kit, error)
}

// Kit is what a Kind gives a task.
type Kit struct {
	// Tools are offered beside the agent's own.
	Tools []Tool
	// Lead precedes the agent's own instructions in the system prompt: what the kind asks of every task of it, which the
	// agent's own refine.
	Lead string
	// Instructions follow the agent's own in the system prompt.
	Instructions string
	// End, when set, ends the task as it says before the model is asked: its kind did the task itself.
	End *agents.StateChange
	// Unfinished answers what the task still has to do before it may succeed, empty once nothing; finish's succeeded
	// outcome is refused until it is. An error is one a restart may get past. Nil for nothing.
	Unfinished func(ctx context.Context) (string, error)
	// Timeout is how long the task may run from its start, after which it fails; 0 for as long as the controller lets
	// its pod run.
	Timeout time.Duration
	// MayCall answers whether the task may call a tool of the tool server; nil for all of them.
	MayCall func(ServerTool) bool
	// Quiet keeps the task out of its chat, without its tools or a prompt that sends it there: for a kind whose work
	// reaches people another way, such as a review, whose comments open threads of the branch's chat themselves.
	Quiet bool
}

// Spec describes a tool to the model: its name, what it does, and the JSON Schema of the object its arguments are.
type Spec struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// Role is who speaks a message of the conversation.
type Role string

// The roles.
const (
	// RoleUser speaks for the task: its instructions and the tools' results.
	RoleUser Role = "user"
	// RoleAssistant is the model.
	RoleAssistant Role = "assistant"
)

// Request is what the model is asked for its next turn: the system prompt, the conversation so far, which ends with
// one of RoleUser's messages, and the tools it may call.
type Request struct {
	System   string
	Messages []Message
	Tools    []Spec
}

// Message is a message of the conversation: RoleUser's text and the results of the calls of the turn before it, or
// RoleAssistant's text and calls.
type Message struct {
	Role    Role
	Text    string
	Calls   []Call
	Results []Result
	// Signature is what the provider asked to be sent back with the assistant's text, opaque; empty for most.
	Signature string
}

// Turn is a turn of the model, as a turn entry of the transcript records it.
type Turn struct {
	Text  string `json:"text,omitempty"`
	Calls []Call `json:"calls,omitempty"`
	// Stop is why the model ended its turn, in its provider's words.
	Stop string `json:"stop,omitempty"`
	// Signature is what the provider asks to be sent back with the turn's text, opaque; empty for most.
	Signature string `json:"signature,omitempty"`
}

// Call is a call of a tool that a turn asks for.
type Call struct {
	// ID is the call's ID in the conversation, which its result names.
	ID   string `json:"id"`
	Name string `json:"name"`
	// Arguments are a JSON object, which the tool's Spec describes.
	Arguments json.RawMessage `json:"arguments"`
	// Signature is what the provider asks to be sent back with the call, opaque; empty for most.
	Signature string `json:"signature,omitempty"`
	// Key is the call's own ID, a UUID the harness gives it as it records the turn: a tool that changes something
	// outside the pod names it, so that running the call again after a restart changes nothing more.
	Key string `json:"key,omitempty"`
	// Dropped says the turn was too large to record whole, so the call's arguments were left out and it isn't run.
	Dropped bool `json:"dropped,omitempty"`
}

// Result is a call's result, as the model sees it.
type Result struct {
	CallID string
	Name   string
	Text   string
	// Failed says the call failed, Text saying why.
	Failed bool
}
