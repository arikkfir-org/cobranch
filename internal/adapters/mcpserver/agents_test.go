package mcpserver

import (
	"testing"
)

func TestAgentToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, agentTools, agentListings)
}

// agentListings are how the server lists each tool of agents, their tasks and models.
var agentListings = []listedTool{
	{tool: "list_agents", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "agents"},
	{tool: "create_agent", wantRequired: []string{"name", "org"}, wantOptional: []string{"description", "grants", "instructions"}, wantAnswered: "instructions"},
	{tool: "get_agent", wantRequired: []string{"agent", "org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "instructions"},
	{tool: "update_agent", wantRequired: []string{"agent", "ifMatch", "org"}, wantOptional: []string{"cap", "description", "instructions", "name"},
		wantAnswered: "instructions"},
	{tool: "delete_agent", wantRequired: []string{"agent", "ifMatch", "org"}, wantDestructive: true},
	{tool: "grant_agent_role", wantRequired: []string{"agent", "org", "roleID"}},
	{tool: "revoke_agent_role", wantRequired: []string{"agent", "org", "role"}, wantDestructive: true},
	{tool: "set_agent_image", wantRequired: []string{"agent", "ifMatch", "image", "org"}, wantAnswered: "image"},
	{tool: "set_agent_model", wantRequired: []string{"agent", "ifMatch", "org"}, wantOptional: []string{"model", "provider"}, wantAnswered: "image"},
	{tool: "set_agent_secrets", wantRequired: []string{"agent", "ifMatch", "org", "secrets"}, wantAnswered: "image"},
	{tool: "list_tasks", wantRequired: []string{"org"},
		wantOptional: []string{"agent", "branchID", "cursor", "ifNoneMatch", "limit", "repositoryID", "state", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "nextCursor"},
	{tool: "assign_task", wantRequired: []string{"agentID", "org", "title"}, wantOptional: []string{"branch", "branchID", "instructions", "repositoryID", "threadID"},
		wantAnswered: "assignedBy"},
	{tool: "get_task", wantRequired: []string{"number", "org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "assignedBy"},
	{tool: "cancel_task", wantRequired: []string{"number", "org"}, wantOptional: []string{"ifMatch"}, wantAnswered: "cancelledBy"},
	{tool: "list_task_transcript", wantRequired: []string{"number", "org"}, wantOptional: []string{"after", "limit"}, wantReadOnly: true, wantAnswered: "entries"},
	{tool: "get_task_transcript_entry", wantRequired: []string{"number", "org", "seq"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true,
		wantAnswered: "body"},
	{tool: "list_model_providers", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "availableProviders"},
	{tool: "get_model_provider", wantRequired: []string{"org", "provider"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "secretID"},
	{tool: "set_model_provider", wantRequired: []string{"org", "provider", "secretID"}, wantOptional: []string{"ifMatch", "ifNoneMatch"}, wantAnswered: "secretID"},
	{tool: "remove_model_provider", wantRequired: []string{"ifMatch", "org", "provider"}, wantDestructive: true},
	{tool: "list_models", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "models"},
	{tool: "get_model", wantRequired: []string{"model", "org", "provider"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "inputPrice"},
	{tool: "set_model", wantRequired: []string{"ifMatch", "model", "org", "provider"}, wantOptional: []string{"default"}, wantAnswered: "inputPrice"},
}

func TestAgentToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribed(t, agentTools)
}

// The IDs that the agent tools' calls name, beside the agent's.
const (
	agentSecretID = "0193b1c2-0000-7000-8000-000000000032"
	repositoryID  = "0193b1c2-0000-7000-8000-000000000033"
)

func TestAgentToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, agentCalls)
}

// agentCalls are calls of the tools of agents, their tasks and models, each with the REST request it makes.
var agentCalls = []toolCall{
	{name: "an agent made", tool: "create_agent", arguments: map[string]any{"org": "acme", "name": "triage", "instructions": "Label new issues."},
		at: "POST /v1/orgs/acme/agents", answer: fakeAnswer{status: 201, body: `{"id":"` + agentID + `","name":"triage"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/agents", body: `{"instructions":"Label new issues.","name":"triage"}`},
		wantResult: `{"id":"` + agentID + `","name":"triage"}`},
	{name: "an agent's cap removed", tool: "update_agent", arguments: map[string]any{"org": "acme", "agent": agentID, "cap": nil, "ifMatch": "3"},
		at: "PATCH /v1/orgs/acme/agents/" + agentID, answer: fakeAnswer{status: 200, etag: `"4"`, body: `{"cap":null}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/orgs/acme/agents/" + agentID, body: `{"cap":null}`, ifMatch: `"3"`},
		wantResult: `{"cap":null,"etag":"\"4\""}`},
	{name: "an agent deleted while it has tasks", tool: "delete_agent", arguments: map[string]any{"org": "acme", "agent": agentID, "ifMatch": "4"},
		at: "DELETE /v1/orgs/acme/agents/" + agentID, answer: fakeAnswer{status: 409, body: `{"status":409,"code":"agent.busy"}`},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/agents/" + agentID, ifMatch: `"4"`}, wantError: "agent.busy"},
	{name: "an agent given a role", tool: "grant_agent_role", arguments: map[string]any{"org": "acme", "agent": agentID, "roleID": roleID},
		at: "POST /v1/orgs/acme/agents/" + agentID + "/roles", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/agents/" + agentID + "/roles", body: `{"roleID":"` + roleID + `"}`}, wantResult: "Done."},
	{name: "an agent's last role that reads its organization kept", tool: "revoke_agent_role", arguments: map[string]any{"org": "acme", "agent": agentID, "role": roleID},
		at: "DELETE /v1/orgs/acme/agents/" + agentID + "/roles/" + roleID, answer: fakeAnswer{status: 409, body: `{"status":409,"code":"agent.sees_organization"}`},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/agents/" + agentID + "/roles/" + roleID}, wantError: "agent.sees_organization"},
	{name: "an agent's image set", tool: "set_agent_image", arguments: map[string]any{"org": "acme", "agent": agentID, "image": "node-22", "ifMatch": "4"},
		at: "PUT /v1/orgs/acme/agents/" + agentID + "/image", answer: fakeAnswer{status: 200, body: `{"image":"node-22"}`},
		wantCall:   &seen{method: "PUT", target: "/v1/orgs/acme/agents/" + agentID + "/image", body: `{"image":"node-22"}`, ifMatch: `"4"`},
		wantResult: `{"image":"node-22"}`},
	{name: "an agent taken off its model", tool: "set_agent_model", arguments: map[string]any{"org": "acme", "agent": agentID, "ifMatch": "5"},
		at: "PUT /v1/orgs/acme/agents/" + agentID + "/model", answer: fakeAnswer{status: 200, body: `{"model":null}`},
		wantCall:   &seen{method: "PUT", target: "/v1/orgs/acme/agents/" + agentID + "/model", body: `{}`, ifMatch: `"5"`},
		wantResult: `{"model":null}`},
	{name: "an agent's secrets set", tool: "set_agent_secrets",
		arguments: map[string]any{"org": "acme", "agent": agentID, "secrets": map[string]any{"NPM_TOKEN": agentSecretID}, "ifMatch": "6"},
		at:        "PUT /v1/orgs/acme/agents/" + agentID + "/secrets", answer: fakeAnswer{status: 200, body: `{"id":"` + agentID + `"}`},
		wantCall: &seen{method: "PUT", target: "/v1/orgs/acme/agents/" + agentID + "/secrets", body: `{"secrets":{"NPM_TOKEN":"` + agentSecretID + `"}}`,
			ifMatch: `"6"`},
		wantResult: `{"id":"` + agentID + `"}`},
	{name: "a task assigned in a repository", tool: "assign_task",
		arguments: map[string]any{"org": "acme", "agentID": agentID, "title": "Triage new issues", "repositoryID": repositoryID},
		at:        "POST /v1/orgs/acme/tasks", answer: fakeAnswer{status: 201, body: `{"number":7,"state":"queued"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/tasks",
			body: `{"agentID":"` + agentID + `","repositoryID":"` + repositoryID + `","title":"Triage new issues"}`},
		wantResult: `{"number":7,"state":"queued"}`},
	{name: "the running tasks of an agent", tool: "list_tasks", arguments: map[string]any{"org": "acme", "agent": agentID, "state": []any{"running", "waiting"}},
		at: "GET /v1/orgs/acme/tasks", answer: fakeAnswer{status: 200, body: `{"tasks":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/tasks?agent=" + agentID + "&state=running&state=waiting"}, wantResult: `{"tasks":[]}`},
	{name: "a task cancelled", tool: "cancel_task", arguments: map[string]any{"org": "acme", "number": 7},
		at: "POST /v1/orgs/acme/tasks/7/cancel", answer: fakeAnswer{status: 200, body: `{"number":7,"state":"cancelled"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/tasks/7/cancel"}, wantResult: `{"number":7,"state":"cancelled"}`},
	{name: "a task's transcript after an entry", tool: "list_task_transcript", arguments: map[string]any{"org": "acme", "number": 7, "after": 12, "limit": 50},
		at: "GET /v1/orgs/acme/tasks/7/transcript", answer: fakeAnswer{status: 200, body: `{"entries":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/tasks/7/transcript?after=12&limit=50"}, wantResult: `{"entries":[]}`},
	{name: "a model provider added", tool: "set_model_provider",
		arguments: map[string]any{"org": "acme", "provider": "anthropic", "secretID": agentSecretID, "ifNoneMatch": "*"},
		at:        "PUT /v1/orgs/acme/model-providers/anthropic", answer: fakeAnswer{status: 201, etag: `"1"`, body: `{"name":"anthropic"}`},
		wantCall: &seen{method: "PUT", target: "/v1/orgs/acme/model-providers/anthropic", body: `{"secretID":"` + agentSecretID + `"}`,
			ifNoneMatch: "*"},
		wantResult: `{"etag":"\"1\"","name":"anthropic"}`},
	{name: "a model made the default", tool: "set_model",
		arguments: map[string]any{"org": "acme", "provider": "anthropic", "model": "claude-opus-5-5", "default": true, "ifMatch": "2"},
		at:        "PUT /v1/orgs/acme/models/anthropic/claude-opus-5-5", answer: fakeAnswer{status: 200, body: `{"default":true,"name":"claude-opus-5-5"}`},
		wantCall:   &seen{method: "PUT", target: "/v1/orgs/acme/models/anthropic/claude-opus-5-5", body: `{"default":true}`, ifMatch: `"2"`},
		wantResult: `{"default":true,"name":"claude-opus-5-5"}`},
}
