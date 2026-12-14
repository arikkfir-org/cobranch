package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestHeaderArgument(t *testing.T) {
	t.Parallel()
	tests := []struct {
		header string
		want   string
	}{
		{header: "If-Match", want: "ifMatch"},
		{header: "If-None-Match", want: "ifNoneMatch"},
		{header: "Accept", want: "accept"},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			t.Parallel()
			if got := headerArgument(tt.header); got != tt.want {
				t.Errorf("headerArgument(%q) = %q, want %q", tt.header, got, tt.want)
			}
		})
	}
}

func TestToolsSendTheirConditionsAsHeaders(t *testing.T) {
	t.Parallel()
	spec, err := contract()
	if err != nil {
		t.Fatalf("contract() = %v", err)
	}
	branch := map[string]any{"org": "acme", "repo": "api", "branch": "feature/x"}
	with := func(arguments map[string]any) map[string]any { return joined(branch, arguments) }
	tests := []struct {
		name            string
		operation       string
		arguments       map[string]any
		wantIfMatch     string
		wantIfNoneMatch string
		wantRefusal     string
	}{
		{name: "a bare version, quoted", operation: "describeBranch", arguments: with(map[string]any{"description": "x", "ifMatch": "4"}), wantIfMatch: `"4"`},
		{name: "a version as a number, quoted", operation: "describeBranch", arguments: with(map[string]any{"description": "x", "ifMatch": 4}), wantIfMatch: `"4"`},
		{name: "an etag a read answered, as it is", operation: "archiveBranch", arguments: with(map[string]any{"ifMatch": `"4b82-9f3a"`}), wantIfMatch: `"4b82-9f3a"`},
		{name: "a bare head, quoted", operation: "archiveBranch", arguments: with(map[string]any{"ifMatch": "4b825dc6"}), wantIfMatch: `"4b825dc6"`},
		{name: "a weak tag, as it is", operation: "archiveBranch", arguments: with(map[string]any{"ifMatch": `W/"4b82"`}), wantIfMatch: `W/"4b82"`},
		{name: "any version, as it is", operation: "describeBranch", arguments: with(map[string]any{"description": "x", "ifMatch": "*"}), wantIfMatch: "*"},
		{name: "a change the API refuses without If-Match needs ifMatch", operation: "describeBranch", arguments: with(map[string]any{"description": "x"}),
			wantRefusal: "argument ifMatch is required"},
		{name: "a change that may make what isn't there takes ifNoneMatch instead", operation: "setAnnotation",
			arguments:       map[string]any{"org": "acme", "repo": "api", "sha": "4b825dc6", "name": "ci/build", "status": "success", "ifNoneMatch": "*"},
			wantIfNoneMatch: "*"},
		{name: "a read names the etag it holds", operation: "getBranch", arguments: with(map[string]any{"ifNoneMatch": "4b82-9f3a"}), wantIfNoneMatch: `"4b82-9f3a"`},
		{name: "a read without one sends none", operation: "getBranch", arguments: branch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := requestOf(t, spec, tt.operation, tt.arguments)
			if tt.wantRefusal != "" {
				if err == nil || err.Error() != tt.wantRefusal {
					t.Errorf("request() = %v, want %q", err, tt.wantRefusal)
				}
				return
			}
			if err != nil {
				t.Fatalf("request() = %v", err)
			}
			if got.header.Get("If-Match") != tt.wantIfMatch || got.header.Get("If-None-Match") != tt.wantIfNoneMatch {
				t.Errorf("If-Match %q, If-None-Match %q; want %q, %q", got.header.Get("If-Match"), got.header.Get("If-None-Match"), tt.wantIfMatch, tt.wantIfNoneMatch)
			}
		})
	}
}

func TestWaits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		waitSeconds string
		restMax     int
		want        []int
		wantErr     bool
	}{
		{name: "no wait", want: []int{-1}},
		{name: "none at all", waitSeconds: "0", restMax: 15, want: []int{0}},
		{name: "within the REST API's own", waitSeconds: "15", restMax: 15, want: []int{15}},
		{name: "past the REST API's own", waitSeconds: "16", restMax: 15, want: []int{15, 1}},
		{name: "the longest", waitSeconds: "50", restMax: 15, want: []int{15, 15, 15, 5}},
		{name: "a tool that doesn't wait for a change", waitSeconds: "15", want: []int{-1}},
		{name: "past the longest", waitSeconds: "51", restMax: 15, wantErr: true},
		{name: "negative", waitSeconds: "-1", restMax: 15, wantErr: true},
		{name: "not a number", waitSeconds: "soon", restMax: 15, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			query := url.Values{}
			if tt.waitSeconds != "" {
				query.Set(waitParameter, tt.waitSeconds)
			}
			got, err := waits(query, tt.restMax)
			if (err != nil) != tt.wantErr || !slices.Equal(got, tt.want) {
				t.Errorf("waits(%s, %d) = %v, %v; want %v, error %t", tt.waitSeconds, tt.restMax, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestOnlyReadsThatWaitForAChangeWaitLonger(t *testing.T) {
	t.Parallel()
	spec, err := contract()
	if err != nil {
		t.Fatalf("contract() = %v", err)
	}
	tests := []struct {
		name            string
		operation       string
		wantMaximum     string
		wantRESTMaximum int
	}{
		{name: "a read that waits for its answer to change", operation: "getRepository", wantMaximum: "50", wantRESTMaximum: 15},
		{name: "a conversation's updates, which wait for one of their own", operation: "listOrganizationConversationUpdates", wantMaximum: "15"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			bound, err := bind(spec, Tool{Name: tt.operation, Operation: tt.operation})
			if err != nil {
				t.Fatalf("bind(%s) = %v", tt.operation, err)
			}
			at := slices.IndexFunc(bound.arguments, func(a argument) bool { return a.name == waitParameter })
			if at < 0 {
				t.Fatalf("%s takes no %s", tt.operation, waitParameter)
			}
			schema, _ := bound.arguments[at].schema.(map[string]any)
			if maximum := fmt.Sprint(schema["maximum"]); maximum != tt.wantMaximum {
				t.Errorf("%s's %s is at most %s, want %s", tt.operation, waitParameter, maximum, tt.wantMaximum)
			}
			if bound.restWaitSeconds != tt.wantRESTMaximum {
				t.Errorf("%s waits for a change at most %d seconds a request, want %d", tt.operation, bound.restWaitSeconds, tt.wantRESTMaximum)
			}
		})
	}
}

func TestToolsWaitForAChange(t *testing.T) {
	t.Parallel()
	repository := "GET /v1/orgs/acme/repos/api"
	held := map[string]any{"org": "acme", "repo": "api", "ifNoneMatch": `"r-1"`}
	tests := []struct {
		name        string
		waitSeconds any
		answer      fakeAnswer
		wantWaits   []string
		wantResult  string
		wantError   string
	}{
		{name: "a change within the first wait", waitSeconds: 10, answer: fakeAnswer{status: 200, etag: `"r-2"`, body: `{"slug":"api"}`},
			wantWaits: []string{"10"}, wantResult: `{"etag":"\"r-2\"","slug":"api"}`},
		{name: "a change after waiting longer than the REST API waits", waitSeconds: 50, answer: fakeAnswer{status: 200, etag: `"r-2"`, body: `{"slug":"api"}`, unchanged: 2},
			wantWaits: []string{"15", "15", "15"}, wantResult: `{"etag":"\"r-2\"","slug":"api"}`},
		{name: "no change in the time asked", waitSeconds: 50, answer: fakeAnswer{status: 200, etag: `"r-2"`, body: `{"slug":"api"}`, unchanged: 9},
			wantWaits: []string{"15", "15", "15", "5"}, wantResult: `{"etag":"\"r-2\"","unchanged":true}`},
		{name: "no change, asked without waiting", answer: fakeAnswer{status: 200, body: `{"slug":"api"}`, unchanged: 1},
			wantWaits: []string{""}, wantResult: `{"etag":"\"r-1\"","unchanged":true}`},
		{name: "longer than the tool waits", waitSeconds: 51, wantError: "argument waitSeconds is a whole number of seconds from 0 to 50"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, endpoint := serve(t, "")
			fake.answers[repository] = tt.answer
			arguments := joined(held, map[string]any{})
			if tt.waitSeconds != nil {
				arguments["waitSeconds"] = tt.waitSeconds
			}
			session := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey))
			got, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_repository", Arguments: arguments})
			if err != nil {
				t.Fatalf("CallTool(get_repository) = %v", err)
			}
			checkResult(t, got, tt.wantResult, tt.wantError)
			if waited := waitsAsked(t, fake, `"r-1"`); !slices.Equal(waited, tt.wantWaits) {
				t.Errorf("the REST API was asked to wait %q, want %q", waited, tt.wantWaits)
			}
			if tt.wantError == "" {
				checkAgainstOutputSchema(t, session, "get_repository", got)
			}
		})
	}
}

func TestToolsPageWithTheirOwnWait(t *testing.T) {
	t.Parallel()
	checkCalls(t, []toolCall{
		{name: "the call's own wait goes with its cursor's page", tool: "list_commits",
			arguments: map[string]any{"org": "acme", "repo": "api", "waitSeconds": 5, "ifNoneMatch": `"c-1"`, "cursor": pageCursor("cursor=abc&limit=2&waitSeconds=15")},
			at:        "GET /v1/orgs/acme/repos/api/commits", answer: fakeAnswer{status: 200, body: `{"commits":[]}`},
			wantCall:   &seen{method: "GET", target: "/v1/orgs/acme/repos/api/commits?cursor=abc&limit=2&waitSeconds=5", ifNoneMatch: `"c-1"`},
			wantResult: `{"commits":[]}`},
	})
}

func TestResultsCarryTheirETag(t *testing.T) {
	t.Parallel()
	checkCalls(t, []toolCall{
		{name: "an answer with an ETag", tool: "get_repository", arguments: map[string]any{"org": "acme", "repo": "api"},
			at: "GET /v1/orgs/acme/repos/api", answer: fakeAnswer{status: 200, etag: `"r-1"`, body: `{"slug":"api"}`},
			wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api"}, wantResult: `{"etag":"\"r-1\"","slug":"api"}`},
		{name: "an answer without one", tool: "create_repository", arguments: map[string]any{"org": "acme", "slug": "api"},
			at: "POST /v1/orgs/acme/repos", answer: fakeAnswer{status: 201, body: `{"slug":"api"}`},
			wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos", body: `{"slug":"api"}`}, wantResult: `{"slug":"api"}`},
	})
}

func TestOutputSchemasSayWhatConditionsAnswer(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	tests := []struct {
		tool          string
		wantEtag      bool
		wantUnchanged bool
	}{
		{tool: "get_repository", wantEtag: true, wantUnchanged: true},
		{tool: "list_commits", wantEtag: true, wantUnchanged: true},
		{tool: "create_repository"},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			t.Parallel()
			at := slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == tt.tool })
			if at < 0 {
				t.Fatalf("the server lists no tool %s", tt.tool)
			}
			schema := decodeSchema(t, listed.Tools[at].OutputSchema)
			_, etag := schema.Properties[etagProperty]
			_, unchanged := schema.Properties[unchangedProperty]
			if etag != tt.wantEtag || unchanged != tt.wantUnchanged || (unchanged && len(schema.Required) > 0) || (!unchanged && len(schema.Required) == 0) {
				t.Errorf("etag %t, unchanged %t, required %v; want etag %t, unchanged %t, and required properties only without unchanged",
					etag, unchanged, schema.Required, tt.wantEtag, tt.wantUnchanged)
			}
		})
	}
}

// joined is a copy of arguments with more's beside them, more's winning.
func joined(arguments, more map[string]any) map[string]any {
	copied := maps.Clone(arguments)
	maps.Copy(copied, more)
	return copied
}

// waitsAsked are the waits the fake's requests asked for, "" for one that asked for none, in the order it got them;
// it fails t for a request that held another ETag than held.
func waitsAsked(t *testing.T, fake *fakeREST, held string) []string {
	t.Helper()
	var waited []string
	for _, call := range fake.calls() {
		target, _ := url.Parse(call.target) // the fake's own request's
		waited = append(waited, target.Query().Get(waitParameter))
		if call.ifNoneMatch != held {
			t.Errorf("a request named If-None-Match %q, want %q", call.ifNoneMatch, held)
		}
	}
	return waited
}

// checkAgainstOutputSchema fails t unless got's structured content holds to the output schema the server lists for
// tool, as clients check it.
func checkAgainstOutputSchema(t *testing.T, session *mcp.ClientSession, tool string, got *mcp.CallToolResult) {
	t.Helper()
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	at := slices.IndexFunc(listed.Tools, func(each *mcp.Tool) bool { return each.Name == tool })
	if at < 0 {
		t.Fatalf("the server lists no tool %s", tool)
	}
	encoded, err := json.Marshal(listed.Tools[at].OutputSchema)
	if err != nil {
		t.Fatalf("Marshal(output schema) = %v", err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(encoded, &schema); err != nil {
		t.Fatalf("Unmarshal(output schema) = %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve(output schema) = %v", err)
	}
	var structured map[string]any
	encodedResult, _ := json.Marshal(got.StructuredContent) // the SDK decoded it from JSON
	if err := json.Unmarshal(encodedResult, &structured); err != nil {
		t.Fatalf("the structured content %s is no object: %v", encodedResult, err)
	}
	if err := resolved.Validate(structured); err != nil {
		t.Errorf("the structured content %s breaks the output schema: %v", encodedResult, err)
	}
}
