package mcpserver

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestOrganizationToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	tests := []listedTool{
		{tool: "create_organization", wantRequired: []string{"name", "slug"}, wantAnswered: "slug"},
		{tool: "get_organization", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "slug"},
		{tool: "update_organization", wantRequired: []string{"ifMatch", "org"}, wantOptional: []string{"acceptsJoinRequests", "issueKey", "membershipRoleID", "name", "providers", "slug"},
			wantAnswered: "slug"},
		{tool: "delete_organization", wantRequired: []string{"ifMatch", "org"}, wantDestructive: true},
		{tool: "set_organization_visibility", wantRequired: []string{"ifMatch", "org", "visibility"}, wantAnswered: "visibility"},
		{tool: "leave_organization", wantRequired: []string{"org"}},
		{tool: "get_organization_overview", wantRequired: []string{"org"}, wantOptional: []string{"from", "ifNoneMatch", "to", "waitSeconds", "zone"}, wantReadOnly: true,
			wantAnswered: "agents"},
		{tool: "list_organization_activity", wantRequired: []string{"org"}, wantOptional: []string{"cursor", "limit", "waitSeconds"}, wantReadOnly: true,
			wantAnswered: "nextCursor"},
		{tool: "list_branches_needing_attention", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
			wantAnswered: "branches"},
		{tool: "list_members", wantRequired: []string{"org"}, wantReadOnly: true, wantAnswered: "members"},
		{tool: "remove_member", wantRequired: []string{"org", "user"}, wantDestructive: true},
		{tool: "grant_member_role", wantRequired: []string{"org", "roleID", "user"}},
		{tool: "revoke_member_role", wantRequired: []string{"org", "role", "user"}, wantDestructive: true},
		{tool: "create_role", wantRequired: []string{"name", "org", "permissions"}, wantOptional: []string{"description"}, wantAnswered: "permissions"},
		{tool: "list_permissions", wantRequired: []string{"scope"}, wantReadOnly: true, wantAnswered: "labels"},
		{tool: "invite_member", wantRequired: []string{"email", "org"}, wantOptional: []string{"roleID"}, wantAnswered: "email"},
		{tool: "accept_invitation", wantRequired: []string{"id"}, wantAnswered: "slug"},
		{tool: "request_to_join", wantRequired: []string{"org"}, wantOptional: []string{"note"}, wantAnswered: "note"},
		{tool: "approve_join_request", wantRequired: []string{"id", "org"}, wantOptional: []string{"roleID"}},
		{tool: "create_api_key", wantRequired: []string{"name", "org", "roleIDs"}, wantOptional: []string{"expiresAt", "neverExpires"}, wantAnswered: "secret"},
		{tool: "rotate_api_key", wantRequired: []string{"key", "org"}, wantOptional: []string{"expiresAt", "neverExpires"}, wantAnswered: "secret"},
		{tool: "revoke_api_key_secret", wantRequired: []string{"key", "org", "secret"}, wantDestructive: true},
		{tool: "update_my_preferences", wantRequired: []string{"ifMatch"}, wantOptional: []string{"theme"}, wantAnswered: "theme"},
		{tool: "revoke_my_token", wantRequired: []string{"id"}, wantDestructive: true},
		{tool: "get_home", wantOptional: []string{"publicAfter", "yoursAfter"}, wantReadOnly: true, wantAnswered: "yours"},
		{tool: "get_version", wantReadOnly: true, wantAnswered: "version"},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			t.Parallel()
			at := slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == tt.tool })
			if at < 0 {
				t.Fatalf("the server lists no tool %s", tt.tool)
			}
			checkListedTool(t, listed.Tools[at], tt)
		})
	}
}

func TestOrganizationToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribed(t, organizationTools)
}

// checkArgumentsDescribed fails t for each argument of tools that says nothing of itself, which leaves a client's
// model to guess what to pass: the REST API's contract describes it, and the tool reads it from there.
func checkArgumentsDescribed(t *testing.T, tools []Tool) {
	t.Helper()
	spec, err := contract()
	if err != nil {
		t.Fatalf("contract() = %v", err)
	}
	for _, tool := range tools {
		bound, err := bind(spec, tool)
		if err != nil {
			t.Errorf("bind(%s) = %v", tool.Name, err)
			continue
		}
		for _, a := range bound.arguments {
			if schema, _ := a.schema.(map[string]any); schema["description"] == nil || schema["description"] == "" {
				t.Errorf("tool %s: argument %s has no description; describe it in the contract", tool.Name, a.name)
			}
		}
	}
}

// The IDs that the organization tools' calls name.
const (
	memberID     = "0193b1c2-0000-7000-8000-000000000011"
	roleID       = "0193b1c2-0000-7000-8000-000000000012"
	apiKeyID     = "0193b1c2-0000-7000-8000-000000000013"
	invitationID = "0193b1c2-0000-7000-8000-000000000014"
)

func TestOrganizationToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, organizationCalls)
}

// organizationCalls are calls of the organization tools, each with the REST request it makes.
var organizationCalls = []toolCall{
	{name: "an organization created", tool: "create_organization", arguments: map[string]any{"slug": "acme", "name": "Acme"},
		at: "POST /v1/orgs", answer: fakeAnswer{status: 201, body: `{"slug":"acme"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs", body: `{"name":"Acme","slug":"acme"}`}, wantResult: `{"slug":"acme"}`},
	{name: "an organization's issue key changed at its etag", tool: "update_organization",
		arguments: map[string]any{"org": "acme", "issueKey": "ACME", "ifMatch": `"7"`},
		at:        "PATCH /v1/orgs/acme", answer: fakeAnswer{status: 200, etag: `"8"`, body: `{"slug":"acme"}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/orgs/acme", body: `{"issueKey":"ACME"}`, ifMatch: `"7"`},
		wantResult: `{"etag":"\"8\"","slug":"acme"}`},
	{name: "an organization deleted without the etag it was decided on", tool: "delete_organization", arguments: map[string]any{"org": "acme"},
		wantError: "argument ifMatch is required"},
	{name: "an organization turned public before its check", tool: "set_organization_visibility",
		arguments: map[string]any{"org": "acme", "visibility": "public", "ifMatch": "7"},
		at:        "PUT /v1/orgs/acme/visibility", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"visibility.check_required"}`},
		wantCall: &seen{method: "PUT", target: "/v1/orgs/acme/visibility", body: `{"visibility":"public"}`, ifMatch: `"7"`}, wantError: "visibility.check_required"},
	{name: "a page of activity", tool: "list_organization_activity", arguments: map[string]any{"org": "acme", "limit": 20},
		at: "GET /v1/orgs/acme/activity", answer: fakeAnswer{status: 200, body: `{"events":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/activity?limit=20"}, wantResult: `{"events":[]}`},
	{name: "a member given a role", tool: "grant_member_role", arguments: map[string]any{"org": "acme", "user": memberID, "roleID": roleID},
		at: "POST /v1/orgs/acme/members/" + memberID + "/roles", answer: fakeAnswer{status: 204},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/members/" + memberID + "/roles", body: `{"roleID":"` + roleID + `"}`},
		wantResult: "Done."},
	{name: "a member's role taken", tool: "revoke_member_role", arguments: map[string]any{"org": "acme", "user": memberID, "role": roleID},
		at: "DELETE /v1/orgs/acme/members/" + memberID + "/roles/" + roleID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/members/" + memberID + "/roles/" + roleID}, wantResult: "Done."},
	{name: "a custom role defined", tool: "create_role",
		arguments: map[string]any{"org": "acme", "name": "Triager", "permissions": []any{"issues.read", "issues.write"}},
		at:        "POST /v1/orgs/acme/roles", answer: fakeAnswer{status: 201, body: `{"id":"` + roleID + `"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/roles", body: `{"name":"Triager","permissions":["issues.read","issues.write"]}`},
		wantResult: `{"id":"` + roleID + `"}`},
	{name: "the permissions of a scope", tool: "list_permissions", arguments: map[string]any{"scope": "organization"},
		at: "GET /v1/permissions", answer: fakeAnswer{status: 200, body: `{"permissions":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/permissions?scope=organization"}, wantResult: `{"permissions":[]}`},
	{name: "an email invited", tool: "invite_member", arguments: map[string]any{"org": "acme", "email": "alice@example.com"},
		at: "POST /v1/orgs/acme/invitations", answer: fakeAnswer{status: 201, body: `{"id":"` + invitationID + `"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/invitations", body: `{"email":"alice@example.com"}`},
		wantResult: `{"id":"` + invitationID + `"}`},
	{name: "an invitation accepted", tool: "accept_invitation", arguments: map[string]any{"id": invitationID},
		at: "POST /v1/me/invitations/" + invitationID + "/accept", answer: fakeAnswer{status: 200, body: `{"slug":"acme"}`},
		wantCall: &seen{method: "POST", target: "/v1/me/invitations/" + invitationID + "/accept"}, wantResult: `{"slug":"acme"}`},
	{name: "a request to join with a note", tool: "request_to_join", arguments: map[string]any{"org": "acme", "note": "I work on the API."},
		at: "POST /v1/orgs/acme/join-requests", answer: fakeAnswer{status: 201, body: `{"id":"r1"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/join-requests", body: `{"note":"I work on the API."}`}, wantResult: `{"id":"r1"}`},
	{name: "an API key made", tool: "create_api_key", arguments: map[string]any{"org": "acme", "name": "ci", "roleIDs": []any{roleID}, "neverExpires": true},
		at: "POST /v1/orgs/acme/api-keys", answer: fakeAnswer{status: 201, body: `{"id":"` + apiKeyID + `","secret":"cbk_1"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/api-keys", body: `{"name":"ci","neverExpires":true,"roleIDs":["` + roleID + `"]}`},
		wantResult: `{"id":"` + apiKeyID + `","secret":"cbk_1"}`},
	{name: "an API key's role changed by a key, refused", tool: "grant_api_key_role", arguments: map[string]any{"org": "acme", "key": apiKeyID, "roleID": roleID},
		at: "POST /v1/orgs/acme/api-keys/" + apiKeyID + "/roles", answer: fakeAnswer{status: 403, body: `{"status":403,"code":"api_key.person_only"}`},
		wantCall:  &seen{method: "POST", target: "/v1/orgs/acme/api-keys/" + apiKeyID + "/roles", body: `{"roleID":"` + roleID + `"}`},
		wantError: "api_key.person_only"},
	{name: "the theme changed", tool: "update_my_preferences", arguments: map[string]any{"theme": "dark", "ifMatch": "0"},
		at: "PATCH /v1/me/preferences", answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"theme":"dark","version":1}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/me/preferences", body: `{"theme":"dark"}`, ifMatch: `"0"`},
		wantResult: `{"etag":"\"1\"","theme":"dark","version":1}`},
	{name: "the home's next page of public repositories", tool: "get_home", arguments: map[string]any{"publicAfter": "p12"},
		at: "GET /v1/home", answer: fakeAnswer{status: 200, body: `{"public":[],"yours":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/home?publicAfter=p12"}, wantResult: `{"public":[],"yours":[]}`},
}
