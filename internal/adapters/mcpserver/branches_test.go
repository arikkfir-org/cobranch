package mcpserver

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestBranchToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	listed := listTools(t)
	tests := []struct {
		tool            string
		wantRequired    []string
		wantOptional    []string
		wantReadOnly    bool
		wantDestructive bool
	}{
		{tool: "list_branches", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "get_branch", wantRequired: []string{"branch", "org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "get_branch_diff", wantRequired: []string{"branch", "org", "repo"}, wantOptional: []string{"ifNoneMatch", "path", "whitespace"}, wantReadOnly: true},
		{tool: "set_branch_description", wantRequired: []string{"branch", "description", "ifMatch", "org", "repo"}, wantOptional: []string{}},
		{tool: "merge_branch", wantRequired: []string{"branch", "org", "repo"}, wantOptional: []string{"head", "method", "skipQueue"}},
		{tool: "get_merge_queue", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "find_branch_by_number", wantRequired: []string{"number", "org", "repo"}, wantOptional: []string{}, wantReadOnly: true},
		{tool: "delete_branch", wantRequired: []string{"branch", "ifMatch", "org", "repo"}, wantOptional: []string{"cancelTasks"}, wantDestructive: true},
		{tool: "list_annotations", wantRequired: []string{"org", "repo", "sha"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "set_annotation", wantRequired: []string{"name", "org", "repo", "sha", "status"}, wantOptional: []string{"ifMatch", "ifNoneMatch", "link", "summary"}},
		{tool: "delete_annotation", wantRequired: []string{"ifMatch", "name", "org", "repo", "sha"}, wantOptional: []string{}, wantDestructive: true},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			t.Parallel()
			at := slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == tt.tool })
			if at < 0 {
				t.Fatalf("the server lists no tool %s", tt.tool)
			}
			tool := listed.Tools[at]
			required, optional := argumentNames(t, tool.InputSchema)
			if !slices.Equal(required, tt.wantRequired) || !slices.Equal(optional, tt.wantOptional) {
				t.Errorf("required %v, optional %v; want %v, %v", required, optional, tt.wantRequired, tt.wantOptional)
			}
			annotations := tool.Annotations
			if annotations == nil || annotations.ReadOnlyHint != tt.wantReadOnly || annotations.DestructiveHint == nil || *annotations.DestructiveHint != tt.wantDestructive {
				t.Errorf("annotations = %+v, want read-only %t, destructive %t", annotations, tt.wantReadOnly, tt.wantDestructive)
			}
		})
	}
}

func TestBranchToolsCallTheRESTAPIAsTheCaller(t *testing.T) {
	t.Parallel()
	// The fake finds its answers by the decoded path, and the REST API saw the escaped one.
	branch, at := "/v1/orgs/acme/repos/api/branches/feature%2Flogin", "/v1/orgs/acme/repos/api/branches/feature/login"
	checkCalls(t, []toolCall{
		{name: "a branch whose name holds a slash", tool: "get_branch", arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login"},
			at: "GET " + at, answer: fakeAnswer{status: 200, etag: `"4b82-9f"`, body: `{"name":"feature/login","status":"ready"}`},
			wantCall: &seen{method: "GET", target: branch}, wantResult: `{"etag":"\"4b82-9f\"","name":"feature/login","status":"ready"}`},
		{name: "a branch by its number", tool: "find_branch_by_number", arguments: map[string]any{"org": "acme", "repo": "api", "number": 412},
			at: "GET /v1/orgs/acme/repos/api/branch-numbers/412", answer: fakeAnswer{status: 200, body: `{"name":"feature/login","number":412}`},
			wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/branch-numbers/412"}, wantResult: `{"name":"feature/login","number":412}`},
		{name: "a diff held to named paths", tool: "get_branch_diff",
			arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "path": []any{"docs", "README.md"}},
			at:        "GET " + at + "/diff", answer: fakeAnswer{status: 200, etag: `"d-1"`, body: `{"files":[]}`},
			wantCall: &seen{method: "GET", target: branch + "/diff?path=docs&path=README.md"}, wantResult: `{"etag":"\"d-1\"","files":[]}`},
		{name: "a diff that ignores whitespace", tool: "get_branch_diff",
			arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "whitespace": "ignore"},
			at:        "GET " + at + "/diff", answer: fakeAnswer{status: 200, etag: `"d-2"`, body: `{"files":[]}`},
			wantCall: &seen{method: "GET", target: branch + "/diff?whitespace=ignore"}, wantResult: `{"etag":"\"d-2\"","files":[]}`},
		{name: "a description, at the version read", tool: "set_branch_description",
			arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "description": "Adds sign-in.", "ifMatch": 0},
			at:        "PUT " + at + "/description", answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"description":"Adds sign-in.","version":1}`},
			wantCall:   &seen{method: "PUT", target: branch + "/description", body: `{"description":"Adds sign-in."}`, ifMatch: `"0"`},
			wantResult: `{"description":"Adds sign-in.","etag":"\"1\"","version":1}`},
		{name: "a merge of the head reviewed", tool: "merge_branch",
			arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "head": "4b825dc6", "method": "merge"},
			at:        "POST " + at + "/merge", answer: fakeAnswer{status: 200, body: `{"commit":"9f3a"}`},
			wantCall: &seen{method: "POST", target: branch + "/merge", body: `{"head":"4b825dc6","method":"merge"}`}, wantResult: `{"commit":"9f3a"}`},
		{name: "a merge the branch isn't ready for", tool: "merge_branch", arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login"},
			at: "POST " + at + "/merge", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"branch.not_ready"}`},
			wantCall: &seen{method: "POST", target: branch + "/merge", body: `{}`}, wantError: "branch.not_ready"},
		{name: "a deletion at the head seen", tool: "delete_branch", arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login", "ifMatch": "4b825dc6"},
			at: "DELETE " + at, answer: fakeAnswer{status: 204},
			wantCall: &seen{method: "DELETE", target: branch, ifMatch: `"4b825dc6"`}, wantResult: "Done."},
		{name: "a deletion without the head seen", tool: "delete_branch", arguments: map[string]any{"org": "acme", "repo": "api", "branch": "feature/login"},
			wantError: "argument ifMatch is required"},
		{name: "a new annotation", tool: "set_annotation",
			arguments: map[string]any{"org": "acme", "repo": "api", "sha": "4b825dc6", "name": "ci/build", "status": "successful", "ifNoneMatch": "*"},
			at:        "PUT /v1/orgs/acme/repos/api/commits/4b825dc6/annotations/ci/build", answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"name":"ci/build","version":1}`},
			wantCall:   &seen{method: "PUT", target: "/v1/orgs/acme/repos/api/commits/4b825dc6/annotations/ci%2Fbuild", body: `{"status":"successful"}`, ifNoneMatch: "*"},
			wantResult: `{"etag":"\"1\"","name":"ci/build","version":1}`},
	})
}

// TestClaudeTakesABranchFromPushToMerge walks the loop the tools are for: Claude describes a branch it pushed, waits
// for its status to turn Ready, and merges the head it saw.
func TestClaudeTakesABranchFromPushToMerge(t *testing.T) {
	t.Parallel()
	fake, endpoint := serve(t, "")
	branch, at := "/v1/orgs/acme/repos/api/branches/feature%2Flogin", "/v1/orgs/acme/repos/api/branches/feature/login"
	fake.answers["PUT "+at+"/description"] = fakeAnswer{status: 200, etag: `"1"`, body: `{"description":"Adds sign-in.","version":1}`}
	fake.answers["GET "+at] = fakeAnswer{status: 200, etag: `"4b82-2"`, body: `{"name":"feature/login","head":"4b82","status":"ready"}`, unchanged: 1}
	fake.answers["POST "+at+"/merge"] = fakeAnswer{status: 200, body: `{"commit":"9f3a"}`}
	session := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey))
	steps := []struct {
		tool       string
		arguments  map[string]any
		wantResult string
	}{
		{tool: "set_branch_description", arguments: map[string]any{"description": "Adds sign-in.", "ifMatch": "*"},
			wantResult: `{"description":"Adds sign-in.","etag":"\"1\"","version":1}`},
		{tool: "get_branch", arguments: map[string]any{"ifNoneMatch": `"4b82-1"`, "waitSeconds": 30},
			wantResult: `{"etag":"\"4b82-2\"","head":"4b82","name":"feature/login","status":"ready"}`},
		{tool: "merge_branch", arguments: map[string]any{"head": "4b82"}, wantResult: `{"commit":"9f3a"}`},
	}
	for _, step := range steps {
		got, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: step.tool,
			Arguments: joined(map[string]any{"org": "acme", "repo": "api", "branch": "feature/login"}, step.arguments)})
		if err != nil {
			t.Fatalf("CallTool(%s) = %v", step.tool, err)
		}
		checkResult(t, got, step.wantResult, "")
	}
	var asked []string
	for _, call := range fake.calls() {
		asked = append(asked, call.method+" "+call.target)
	}
	want := []string{"PUT " + branch + "/description", "GET " + branch + "?waitSeconds=15", "GET " + branch + "?waitSeconds=15", "POST " + branch + "/merge"}
	if !slices.Equal(asked, want) {
		t.Errorf("the REST API was asked %q, want %q", asked, want)
	}
}
