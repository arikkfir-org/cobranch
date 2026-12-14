package mcpserver

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestConversationToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	tests := []struct {
		tool         string
		wantRequired []string
		// wantOptional are arguments the tool takes without needing them; it may take others, such as a request's
		// conditions.
		wantOptional []string
		wantReadOnly bool
		wantAnswered string
	}{
		{tool: "list_branch_threads", wantRequired: []string{"branch", "org", "repo"}, wantOptional: []string{"cursor", "limit"}, wantReadOnly: true,
			wantAnswered: "updatesCursor"},
		{tool: "start_branch_thread", wantRequired: []string{"body", "branch", "org", "repo"}, wantOptional: []string{"anchor", "artifactID", "askedAgentID", "id"},
			wantAnswered: "messages"},
		{tool: "post_branch_message", wantRequired: []string{"body", "branch", "org", "repo", "thread"}, wantOptional: []string{"artifactID", "askedAgentID", "id"},
			wantAnswered: "author"},
		{tool: "list_branch_chat_updates", wantRequired: []string{"branch", "org", "repo", "updatesCursor"}, wantReadOnly: true, wantAnswered: "updates"},
		// The archived branch's ID and the thread's own travel apart: one in the path, one in the body.
		{tool: "start_archived_branch_thread", wantRequired: []string{"archivedBranchID", "body", "org", "repo"},
			wantOptional: []string{"anchor", "artifactID", "askedAgentID", "id"}, wantAnswered: "messages"},
		{tool: "post_archived_branch_message", wantRequired: []string{"archivedBranchID", "body", "org", "repo", "thread"},
			wantOptional: []string{"artifactID", "askedAgentID", "id"}, wantAnswered: "author"},
		{tool: "get_issue_thread", wantRequired: []string{"number", "org", "thread"}, wantReadOnly: true, wantAnswered: "messages"},
		{tool: "list_repository_conversation_threads", wantRequired: []string{"org", "repo"}, wantOptional: []string{"cursor", "limit"}, wantReadOnly: true,
			wantAnswered: "threads"},
		{tool: "start_organization_conversation_thread", wantRequired: []string{"body", "org"}, wantAnswered: "messages"},
		{tool: "get_agent_conversation_message", wantRequired: []string{"agent", "message", "org", "thread"}, wantReadOnly: true, wantAnswered: "body"},
		{tool: "list_reviews", wantRequired: []string{"org", "repo", "sha"}, wantOptional: []string{"cursor", "limit"}, wantReadOnly: true, wantAnswered: "reviews"},
		{tool: "submit_review", wantRequired: []string{"org", "repo", "sha", "state"}, wantOptional: []string{"body", "branch", "comments"}, wantAnswered: "state"},
		{tool: "request_review", wantRequired: []string{"branch", "org", "repo"}, wantAnswered: "taskNumber"},
		{tool: "get_viewed_files", wantRequired: []string{"branch", "org", "repo"}, wantReadOnly: true, wantAnswered: "files"},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			t.Parallel()
			at := slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == tt.tool })
			if at < 0 {
				t.Fatalf("the server lists no tool %s", tt.tool)
			}
			checkListedTool(t, listed.Tools[at], tt.wantRequired, tt.wantOptional, tt.wantReadOnly, tt.wantAnswered)
		})
	}
}

// checkListedTool fails t unless tool requires exactly wantRequired, takes each of wantOptional without needing it,
// is read-only as wantReadOnly says, and answers an object with wantAnswered among its properties.
func checkListedTool(t *testing.T, tool *mcp.Tool, wantRequired, wantOptional []string, wantReadOnly bool, wantAnswered string) {
	t.Helper()
	required, optional := argumentNames(t, tool.InputSchema)
	if !slices.Equal(required, wantRequired) {
		t.Errorf("required %v, want %v", required, wantRequired)
	}
	for _, name := range wantOptional {
		if !slices.Contains(optional, name) {
			t.Errorf("optional %v, want it to hold %s", optional, name)
		}
	}
	if _, found := decodeSchema(t, tool.OutputSchema).Properties[wantAnswered]; !found {
		t.Errorf("the output schema lacks %s", wantAnswered)
	}
	if tool.Annotations == nil || tool.Annotations.ReadOnlyHint != wantReadOnly {
		t.Errorf("annotations = %+v, want read-only %t", tool.Annotations, wantReadOnly)
	}
}

// The IDs and the commit that the conversation tools' calls name.
const (
	chatThreadID     = "0193b1c2-0000-7000-8000-000000000001"
	chatMessageID    = "0193b1c2-0000-7000-8000-000000000002"
	archivedBranchID = "0193b1c2-0000-7000-8000-000000000003"
	agentID          = "0193b1c2-0000-7000-8000-000000000004"
	reviewedSHA      = "8f3a5c1e9b2d4f6a7c8e0b1d3f5a7c9e1b3d5f7a"
)

func TestConversationToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, conversationCalls)
}

// conversationCalls are calls of the conversation tools, each with the REST request it makes.
var conversationCalls = []toolCall{
	{name: "a branch's threads, on a branch whose name holds a slash", tool: "list_branch_threads",
		arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "limit": 10},
		at:        "GET /v1/orgs/acme/repos/api/branches/feature/login/chat", answer: fakeAnswer{status: 200, body: `{"threads":[],"updatesCursor":"u1"}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/branches/feature%2Flogin/chat?limit=10"}, wantResult: `{"threads":[],"updatesCursor":"u1"}`},
	{name: "a comment on lines of a file", tool: "start_branch_thread",
		arguments: map[string]any{"org": "acme", "repo": "api", "branch": "fix", "body": "Off by one?",
			"anchor": map[string]any{"sha": reviewedSHA, "path": "main.go", "startLine": 3, "endLine": 4}},
		at: "POST /v1/orgs/acme/repos/api/branches/fix/chat/threads", answer: fakeAnswer{status: 201, body: `{"id":"` + chatThreadID + `"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/branches/fix/chat/threads",
			body: `{"anchor":{"endLine":4,"path":"main.go","sha":"` + reviewedSHA + `","startLine":3},"body":"Off by one?"}`},
		wantResult: `{"id":"` + chatThreadID + `"}`},
	{name: "a reply that asks an agent", tool: "post_branch_message",
		arguments: map[string]any{"org": "acme", "repo": "api", "branch": "fix", "thread": chatThreadID, "body": "Can you fix it?", "askedAgentID": agentID},
		at:        "POST /v1/orgs/acme/repos/api/branches/fix/chat/threads/" + chatThreadID + "/messages", answer: fakeAnswer{status: 201, body: `{"id":"` + chatMessageID + `"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/branches/fix/chat/threads/" + chatThreadID + "/messages",
			body: `{"askedAgentID":"` + agentID + `","body":"Can you fix it?"}`},
		wantResult: `{"id":"` + chatMessageID + `"}`},
	{name: "a branch's chat after a cursor", tool: "list_branch_chat_updates",
		arguments: map[string]any{"org": "acme", "repo": "api", "branch": "fix", "updatesCursor": "u1"},
		at:        "GET /v1/orgs/acme/repos/api/branches/fix/chat/updates", answer: fakeAnswer{status: 200, body: `{"updates":[],"updatesCursor":"u1"}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/branches/fix/chat/updates?updatesCursor=u1"}, wantResult: `{"updates":[],"updatesCursor":"u1"}`},
	{name: "a thread on an archived branch, which picks its own ID", tool: "start_archived_branch_thread",
		arguments: map[string]any{"org": "acme", "repo": "api", "archivedBranchID": archivedBranchID, "id": chatThreadID, "body": "Why was this dropped?"},
		at:        "POST /v1/orgs/acme/repos/api/archived-branches/" + archivedBranchID + "/chat/threads", answer: fakeAnswer{status: 201, body: `{"id":"` + chatThreadID + `"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/archived-branches/" + archivedBranchID + "/chat/threads",
			body: `{"body":"Why was this dropped?","id":"` + chatThreadID + `"}`},
		wantResult: `{"id":"` + chatThreadID + `"}`},
	{name: "an issue's thread, by the issue's number", tool: "get_issue_thread",
		arguments: map[string]any{"org": "acme", "number": 42, "thread": chatThreadID},
		at:        "GET /v1/orgs/acme/issues/42/chat/threads/" + chatThreadID, answer: fakeAnswer{status: 200, body: `{"id":"` + chatThreadID + `","messages":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/issues/42/chat/threads/" + chatThreadID}, wantResult: `{"id":"` + chatThreadID + `","messages":[]}`},
	{name: "the caller's own conversation about a repository", tool: "post_repository_conversation_message",
		arguments: map[string]any{"org": "acme", "repo": "api", "thread": chatThreadID, "body": "Note to self"},
		at:        "POST /v1/orgs/acme/repos/api/conversation/threads/" + chatThreadID + "/messages", answer: fakeAnswer{status: 201, body: `{"id":"` + chatMessageID + `"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/repos/api/conversation/threads/" + chatThreadID + "/messages", body: `{"body":"Note to self"}`},
		wantResult: `{"id":"` + chatMessageID + `"}`},
	{name: "a conversation with an agent", tool: "start_agent_conversation_thread",
		arguments: map[string]any{"org": "acme", "agent": agentID, "body": "What is in your queue?"},
		at:        "POST /v1/orgs/acme/agents/" + agentID + "/conversation/threads", answer: fakeAnswer{status: 201, body: `{"id":"` + chatThreadID + `"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/agents/" + agentID + "/conversation/threads", body: `{"body":"What is in your queue?"}`},
		wantResult: `{"id":"` + chatThreadID + `"}`},
	{name: "the reviews of a commit", tool: "list_reviews", arguments: map[string]any{"org": "acme", "repo": "api", "sha": reviewedSHA, "limit": 5},
		at: "GET /v1/orgs/acme/repos/api/commits/" + reviewedSHA + "/reviews", answer: fakeAnswer{status: 200, body: `{"reviews":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/commits/" + reviewedSHA + "/reviews?limit=5"}, wantResult: `{"reviews":[]}`},
	{name: "a review with a comment", tool: "submit_review",
		arguments: map[string]any{"org": "acme", "repo": "api", "sha": reviewedSHA, "state": "changes_requested", "branch": "fix",
			"comments": []any{map[string]any{"body": "Check the bound.", "anchor": map[string]any{"sha": reviewedSHA, "path": "main.go", "startLine": 3, "endLine": 3}}}},
		at: "POST /v1/orgs/acme/repos/api/commits/" + reviewedSHA + "/reviews", answer: fakeAnswer{status: 201, body: `{"state":"changes_requested"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/commits/" + reviewedSHA + "/reviews",
			body: `{"branch":"fix","comments":[{"anchor":{"endLine":3,"path":"main.go","sha":"` + reviewedSHA + `","startLine":3},"body":"Check the bound."}],"state":"changes_requested"}`},
		wantResult: `{"state":"changes_requested"}`},
	{name: "another review by the AI reviewer, refused", tool: "request_review", arguments: map[string]any{"org": "acme", "repo": "api", "branch": "fix"},
		at: "POST /v1/orgs/acme/repos/api/branches/fix/review", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"review.off"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/branches/fix/review"}, wantError: "review.off"},
	{name: "a required argument left out", tool: "post_issue_message", arguments: map[string]any{"org": "acme", "number": 42, "thread": chatThreadID},
		wantError: "argument body is required"},
}
