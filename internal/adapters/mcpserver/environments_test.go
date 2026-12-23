package mcpserver

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

// The environments and deliveries of api as the REST API answers them: production, of branch main, and release, which
// delivers tags and so names its tag v1.2.0 and no branch, each with its newest delivery; a teardown of release names
// its tag too.
const (
	releaseID          = "0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a90"
	productionDelivery = `{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a91","number":33,"environmentID":"` + environmentID + `","target":"production",` +
		`"branch":"main","kind":"deliver","sha":"78ea54c212d0ec51e9a6fea7d71c905bc6b6d88e","subject":"Merge branch 'login'","trigger":"push",` +
		`"state":"succeeded","reason":"","dryRun":false,"queuedAt":"2026-12-22T22:55:32Z","version":3}`
	releaseDelivery = `{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a92","number":34,"environmentID":"` + releaseID + `","target":"release",` +
		`"tag":"v1.2.0","kind":"deliver","sha":"78ea54c212d0ec51e9a6fea7d71c905bc6b6d88e","subject":"Merge branch 'login'","trigger":"push",` +
		`"state":"succeeded","reason":"","dryRun":false,"queuedAt":"2026-12-22T23:14:58Z","version":3}`
	releaseTeardown = `{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a93","number":35,"environmentID":"` + releaseID + `","target":"release",` +
		`"tag":"v1.2.0","kind":"teardown","subject":"","trigger":"schedule","state":"queued","reason":"","dryRun":false,"queuedAt":"2026-12-23T08:00:00Z","version":1}`
	production = `{"id":"` + environmentID + `","target":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a94","displayName":"production"},"branch":"main",` +
		`"namespace":"api","renders":[],"sync":"synced","state":"sync","health":"healthy","paused":false,"dryRun":false,` +
		`"latestDelivery":` + productionDelivery + `,"createdAt":"2026-12-22T16:44:07Z","version":96}`
	release = `{"id":"` + releaseID + `","target":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a95","displayName":"release"},"tag":"v1.2.0",` +
		`"namespace":"api-release","renders":[],"sync":"synced","state":"sync","health":"healthy","paused":false,"dryRun":false,` +
		`"latestDelivery":` + releaseDelivery + `,"createdAt":"2026-12-22T23:14:58Z","version":4}`
	releaseDeliveredEvent = `{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a96","kind":"delivery.ended","at":"2026-12-22T23:15:06Z",` +
		`"actor":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a95","name":"release","kind":"target"},` +
		`"organization":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a97","slug":"acme"},"repository":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a98","slug":"api"},` +
		`"delivery":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a92","number":34,"kind":"deliver","state":"succeeded",` +
		`"sha":"78ea54c212d0ec51e9a6fea7d71c905bc6b6d88e","tag":"v1.2.0","environment":{"id":"` + releaseID + `"}}}`
	releaseDeliveredActivity = `{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a99","at":"2026-12-22T23:15:06Z","kind":"delivered",` +
		`"actor":{"id":"0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a95","displayName":"release","kind":"target"},"repository":"api",` +
		`"sha":"78ea54c212d0ec51e9a6fea7d71c905bc6b6d88e","delivery":{"number":34,"kind":"deliver","tag":"v1.2.0","state":"succeeded"}}`
)

// TestEnvironmentToolsAnswerTagsWithinTheirOutputSchemas checks that what each tool answers of an environment of tags
// and its deliveries, which name a tag and no branch, holds to the output schema the server lists for it, as a client
// checks it.
func TestEnvironmentToolsAnswerTagsWithinTheirOutputSchemas(t *testing.T) {
	t.Parallel()
	repo := map[string]any{"org": "acme", "repo": "api"}
	of := joined(repo, map[string]any{"environment": releaseID})
	tests := []struct {
		name      string
		tool      string
		arguments map[string]any
		at        string
		answer    fakeAnswer
	}{
		{name: "the environments, of a branch and of tags", tool: "list_environments", arguments: repo,
			at: "GET /v1/orgs/acme/repos/api/environments", answer: fakeAnswer{status: 200, etag: `"e-1"`, body: `{"environments":[` + production + `,` + release + `]}`}},
		{name: "the environment of tags", tool: "get_environment", arguments: of,
			at: "GET /v1/orgs/acme/repos/api/environments/" + releaseID, answer: fakeAnswer{status: 200, etag: `"4-a"`, body: release}},
		{name: "its deliveries, a teardown among them", tool: "list_deliveries", arguments: of,
			at:     "GET /v1/orgs/acme/repos/api/environments/" + releaseID + "/deliveries",
			answer: fakeAnswer{status: 200, etag: `"d-1"`, body: `{"deliveries":[` + releaseTeardown + `,` + releaseDelivery + `]}`}},
		{name: "a delivery of a tag", tool: "get_delivery", arguments: joined(repo, map[string]any{"number": 34}),
			at: "GET /v1/orgs/acme/repos/api/deliveries/34", answer: fakeAnswer{status: 200, etag: `"3-a"`, body: releaseDelivery}},
		{name: "an archived branch's deliveries", tool: "list_archived_branch_deliveries",
			arguments: joined(repo, map[string]any{"archivedBranchID": "0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a9a"}),
			at:        "GET /v1/orgs/acme/repos/api/archived-branches/0193b2a4-7c1e-7d3f-9a2b-3c4d5e6f7a9a/deliveries",
			answer:    fakeAnswer{status: 200, etag: `"d-2"`, body: `{"deliveries":[` + productionDelivery + `]}`}},
		{name: "a redelivery of the tag", tool: "redeliver_environment", arguments: of,
			at: "POST /v1/orgs/acme/repos/api/environments/" + releaseID + "/redeliver", answer: fakeAnswer{status: 202, etag: `"1-a"`, body: releaseDelivery}},
		{name: "the environment of tags paused", tool: "pause_environment", arguments: of,
			at: "POST /v1/orgs/acme/repos/api/environments/" + releaseID + "/pause", answer: fakeAnswer{status: 200, etag: `"5-a"`, body: release}},
		{name: "the environment of tags resumed", tool: "resume_environment", arguments: of,
			at: "POST /v1/orgs/acme/repos/api/environments/" + releaseID + "/resume", answer: fakeAnswer{status: 200, etag: `"6-a"`, body: release}},
		{name: "a waiting delivery of a tag started", tool: "start_delivery", arguments: joined(repo, map[string]any{"number": 34}),
			at: "POST /v1/orgs/acme/repos/api/deliveries/34/start", answer: fakeAnswer{status: 202, etag: `"4-a"`, body: releaseDelivery}},
		{name: "the organization's activity, a tag's delivery among it", tool: "list_organization_activity", arguments: map[string]any{"org": "acme"},
			at: "GET /v1/orgs/acme/activity", answer: fakeAnswer{status: 200, etag: `"a-1"`, body: `{"activity":[` + releaseDeliveredActivity + `]}`}},
		{name: "a delivery's event of a tag", tool: "list_repository_webhook_events", arguments: joined(repo, map[string]any{"kind": []string{"delivery.ended"}}),
			at:     "GET /v1/orgs/acme/repos/api/webhook-events",
			answer: fakeAnswer{status: 200, body: `{"events":[` + releaseDeliveredEvent + `],"cursor":"c-2","truncated":false}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, endpoint := serve(t, "")
			fake.answers[tt.at] = tt.answer
			session := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey))
			got, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tt.tool, Arguments: tt.arguments})
			if err != nil {
				t.Fatalf("CallTool(%s) = %v", tt.tool, err)
			}
			if got.IsError || len(fake.calls()) != 1 {
				t.Fatalf("CallTool(%s) = %+v after %d requests, want the answer of %s", tt.tool, got.Content, len(fake.calls()), tt.at)
			}
			checkAgainstOutputSchema(t, session, tt.tool, got)
		})
	}
}
