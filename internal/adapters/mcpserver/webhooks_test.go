package mcpserver

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestWebhookToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	tests := []struct {
		tool            string
		wantRequired    []string
		wantOptional    []string
		wantReadOnly    bool
		wantDestructive bool
	}{
		{tool: "list_webhooks", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "list_repository_webhooks", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true},
		{tool: "create_webhook", wantRequired: []string{"events", "org", "url"}, wantOptional: []string{"bodyFormat", "branches", "headers", "issues"}},
		{tool: "create_repository_webhook", wantRequired: []string{"events", "org", "repo", "url"}, wantOptional: []string{"bodyFormat", "branches", "headers", "issues"}},
		{tool: "get_webhook", wantRequired: []string{"org", "webhookID"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true},
		{tool: "replace_webhook", wantRequired: []string{"bodyFormat", "events", "headers", "ifMatch", "org", "url", "webhookID"},
			wantOptional: []string{"branches", "issues"}},
		{tool: "delete_webhook", wantRequired: []string{"ifMatch", "org", "webhookID"}, wantOptional: []string{}, wantDestructive: true},
		{tool: "replace_webhook_signing_secret", wantRequired: []string{"org", "webhookID"}, wantOptional: []string{}},
		{tool: "list_webhook_deliveries", wantRequired: []string{"org", "webhookID"}, wantOptional: []string{"cursor", "ifNoneMatch", "limit", "waitSeconds"}, wantReadOnly: true},
		{tool: "list_organization_webhook_events", wantRequired: []string{"kind", "org"}, wantOptional: []string{"cursor", "limit", "waitSeconds"}, wantReadOnly: true},
		{tool: "list_repository_webhook_events", wantRequired: []string{"kind", "org", "repo"}, wantOptional: []string{"branch", "cursor", "limit", "waitSeconds"},
			wantReadOnly: true},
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

// TestClaudeSubscribesToReviews follows Claude as it points a webhook of an organization at its own routine's trigger,
// so a review starts it, and later replaces the webhook it read.
func TestClaudeSubscribesToReviews(t *testing.T) {
	t.Parallel()
	const webhook = "/v1/orgs/acme/webhooks/0193c3a0-0000-7000-8000-000000000001"
	checkCalls(t, []toolCall{
		{name: "a webhook that starts a routine", tool: "create_webhook",
			arguments: map[string]any{"org": "acme", "url": "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire", "events": []any{"review.submitted"},
				"bodyFormat": "text", "headers": []any{map[string]any{"name": "Authorization", "value": "Bearer sk-ant-oat01-x"}}},
			at:     "POST /v1/orgs/acme/webhooks",
			answer: fakeAnswer{status: 201, etag: `"1"`, body: `{"signingSecret":"cbw_x","webhook":{"id":"0193c3a0-0000-7000-8000-000000000001","version":1}}`},
			wantCall: &seen{method: "POST", target: "/v1/orgs/acme/webhooks",
				body: `{"bodyFormat":"text","events":["review.submitted"],"headers":[{"name":"Authorization","value":"Bearer sk-ant-oat01-x"}],"url":"https://api.anthropic.com/v1/claude_code/routines/trig_1/fire"}`},
			wantResult: `{"etag":"\"1\"","signingSecret":"cbw_x","webhook":{"id":"0193c3a0-0000-7000-8000-000000000001","version":1}}`},
		{name: "a change of the version read, keeping the token", tool: "replace_webhook",
			arguments: map[string]any{"org": "acme", "webhookID": "0193c3a0-0000-7000-8000-000000000001", "ifMatch": 1,
				"url": "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire", "events": []any{"review.submitted", "message.posted"},
				"bodyFormat": "text", "branches": []any{"live-3"}, "issues": []any{}, "headers": []any{map[string]any{"name": "Authorization"}}},
			at: "PUT " + webhook, answer: fakeAnswer{status: 200, etag: `"2"`, body: `{"version":2}`},
			wantCall: &seen{method: "PUT", target: webhook, ifMatch: `"1"`,
				body: `{"bodyFormat":"text","branches":["live-3"],"events":["review.submitted","message.posted"],"headers":[{"name":"Authorization"}],"issues":[],` +
					`"url":"https://api.anthropic.com/v1/claude_code/routines/trig_1/fire"}`},
			wantResult: `{"etag":"\"2\"","version":2}`},
		{name: "a webhook of the same routine that copies the token from the first", tool: "create_repository_webhook",
			arguments: map[string]any{"org": "acme", "repo": "website", "url": "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire", "events": []any{"run.ended"},
				"branches": []any{"live-3"}, "headers": []any{map[string]any{"name": "Authorization", "fromWebhookID": "0193c3a0-0000-7000-8000-000000000001"}}},
			at: "POST /v1/orgs/acme/repos/website/webhooks", answer: fakeAnswer{status: 201, etag: `"1"`, body: `{"signingSecret":"cbw_y","webhook":{"version":1}}`},
			wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/website/webhooks",
				body: `{"branches":["live-3"],"events":["run.ended"],"headers":[{"fromWebhookID":"0193c3a0-0000-7000-8000-000000000001","name":"Authorization"}],` +
					`"url":"https://api.anthropic.com/v1/claude_code/routines/trig_1/fire"}`},
			wantResult: `{"etag":"\"1\"","signingSecret":"cbw_y","webhook":{"version":1}}`},
		{name: "a deletion without the version read", tool: "delete_webhook", arguments: map[string]any{"org": "acme", "webhookID": "0193c3a0-0000-7000-8000-000000000001"},
			wantError: "argument ifMatch is required"},
		{name: "how its posts went", tool: "list_webhook_deliveries", arguments: map[string]any{"org": "acme", "webhookID": "0193c3a0-0000-7000-8000-000000000001", "limit": 1},
			at: "GET " + webhook + "/deliveries", answer: fakeAnswer{status: 200, body: `{"deliveries":[{"state":"delivered","statusCode":200}]}`},
			wantCall: &seen{method: "GET", target: webhook + "/deliveries?limit=1"}, wantResult: `{"deliveries":[{"state":"delivered","statusCode":200}]}`},
	})
}
