package mcpserver

import (
	"context"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/services/auth"
)

func TestOrganizationToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, organizationTools, organizationListings)
}

// organizationListings are how the server lists each organization tool.
var organizationListings = []listedTool{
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
	{tool: "get_organization_usage", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "repositories"},
	{tool: "get_organization_spend", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "month", "zone"}, wantReadOnly: true,
		wantAnswered: "models"},
	{tool: "list_members", wantRequired: []string{"org"}, wantReadOnly: true, wantAnswered: "members"},
	{tool: "remove_member", wantRequired: []string{"org", "user"}, wantDestructive: true},
	{tool: "grant_member_role", wantRequired: []string{"org", "roleID", "user"}},
	{tool: "revoke_member_role", wantRequired: []string{"org", "role", "user"}, wantDestructive: true},
	{tool: "create_role", wantRequired: []string{"name", "org", "permissions"}, wantOptional: []string{"description"}, wantAnswered: "permissions"},
	{tool: "list_roles", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "roles"},
	{tool: "update_role", wantRequired: []string{"org", "role"}, wantOptional: []string{"description", "name", "permissions"}, wantAnswered: "permissions"},
	{tool: "delete_role", wantRequired: []string{"org", "role"}, wantDestructive: true},
	{tool: "list_permissions", wantRequired: []string{"scope"}, wantReadOnly: true, wantAnswered: "labels"},
	{tool: "invite_member", wantRequired: []string{"email", "org"}, wantOptional: []string{"roleID"}, wantAnswered: "email"},
	{tool: "list_invitations", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "invitations"},
	{tool: "cancel_invitation", wantRequired: []string{"id", "org"}, wantDestructive: true},
	{tool: "list_my_invitations", wantReadOnly: true, wantAnswered: "invitations"},
	{tool: "accept_invitation", wantRequired: []string{"id"}, wantAnswered: "slug"},
	{tool: "decline_invitation", wantRequired: []string{"id"}},
	{tool: "request_to_join", wantRequired: []string{"org"}, wantOptional: []string{"note"}, wantAnswered: "note"},
	{tool: "list_join_requests", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "joinRequests"},
	{tool: "approve_join_request", wantRequired: []string{"id", "org"}, wantOptional: []string{"roleID"}},
	{tool: "decline_join_request", wantRequired: []string{"id", "org"}},
	{tool: "list_my_join_requests", wantReadOnly: true, wantAnswered: "joinRequests"},
	{tool: "list_organization_connected_apps", wantRequired: []string{"org"}, wantReadOnly: true, wantAnswered: "connectedApps"},
	{tool: "list_api_keys", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "apiKeys"},
	{tool: "create_api_key", wantRequired: []string{"name", "org", "roleIDs"}, wantOptional: []string{"expiresAt", "neverExpires"}, wantAnswered: "secret"},
	{tool: "delete_api_key", wantRequired: []string{"key", "org"}, wantDestructive: true},
	{tool: "grant_api_key_role", wantRequired: []string{"key", "org", "roleID"}},
	{tool: "revoke_api_key_role", wantRequired: []string{"key", "org", "role"}, wantDestructive: true},
	{tool: "rotate_api_key", wantRequired: []string{"key", "org"}, wantOptional: []string{"expiresAt", "neverExpires"}, wantAnswered: "secret"},
	{tool: "revoke_api_key_secret", wantRequired: []string{"key", "org", "secret"}, wantDestructive: true},
	{tool: "update_me", wantRequired: []string{"ifMatch"}, wantOptional: []string{"username"}, wantAnswered: "username"},
	{tool: "check_username", wantRequired: []string{"username"}, wantReadOnly: true, wantAnswered: "taken"},
	{tool: "get_principal", wantRequired: []string{"username"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "organizations"},
	{tool: "get_my_preferences", wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "theme"},
	{tool: "update_my_preferences", wantRequired: []string{"ifMatch"}, wantOptional: []string{"theme"}, wantAnswered: "theme"},
	{tool: "get_my_usage", wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "organizations"},
	{tool: "list_my_sessions", wantReadOnly: true, wantAnswered: "sessions"},
	{tool: "revoke_my_session", wantRequired: []string{"id"}, wantDestructive: true},
	{tool: "list_my_tokens", wantReadOnly: true, wantAnswered: "tokens"},
	{tool: "revoke_my_token", wantRequired: []string{"id"}, wantDestructive: true},
	{tool: "list_my_ssh_keys", wantReadOnly: true, wantAnswered: "sshKeys"},
	{tool: "list_my_connected_apps", wantReadOnly: true, wantAnswered: "connectedApps"},
	{tool: "end_my_connected_app", wantRequired: []string{"id"}, wantDestructive: true},
	{tool: "get_home", wantOptional: []string{"ifNoneMatch", "publicAfter", "yoursAfter"}, wantReadOnly: true, wantAnswered: "yours"},
	{tool: "get_installation", wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "publicAccess"},
	{tool: "get_version", wantReadOnly: true, wantAnswered: "version"},
}

// checkListedTools fails t unless the server lists each of tools as listings say, and listings say how it lists each.
func checkListedTools(t *testing.T, tools []Tool, listings []listedTool) {
	t.Helper()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	for _, tool := range tools {
		if !slices.ContainsFunc(listings, func(listing listedTool) bool { return listing.tool == tool.Name }) {
			t.Errorf("tool %s has no listing to check", tool.Name)
		}
	}
	for _, tt := range listings {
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
	checkArgumentsDescribedIn(t, contract, tools)
}

// checkArgumentsDescribedIn is checkArgumentsDescribed for tools of the API whose contract spec reads.
func checkArgumentsDescribedIn(t *testing.T, spec func() (*openapi3.T, error), tools []Tool) {
	t.Helper()
	read, err := spec()
	if err != nil {
		t.Fatalf("reading the contract: %v", err)
	}
	for _, tool := range tools {
		bound, err := bind(read, tool)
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
	{name: "the username changed", tool: "update_me", arguments: map[string]any{"username": "dana-ops", "ifMatch": "3"},
		at: "PATCH /v1/me", answer: fakeAnswer{status: 200, etag: `"4"`, body: `{"username":"dana-ops","version":4}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/me", body: `{"username":"dana-ops"}`, ifMatch: `"3"`},
		wantResult: `{"etag":"\"4\"","username":"dana-ops","version":4}`},
	{name: "a username another holds, refused", tool: "update_me", arguments: map[string]any{"username": "scout", "ifMatch": "*"},
		at: "PATCH /v1/me", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"username.taken"}`},
		wantCall: &seen{method: "PATCH", target: "/v1/me", body: `{"username":"scout"}`, ifMatch: "*"}, wantError: "username.taken"},
	{name: "a username checked", tool: "check_username", arguments: map[string]any{"username": "dana-ops"},
		at: "GET /v1/usernames/dana-ops", answer: fakeAnswer{status: 200, body: `{"taken":false,"username":"dana-ops"}`},
		wantCall: &seen{method: "GET", target: "/v1/usernames/dana-ops"}, wantResult: `{"taken":false,"username":"dana-ops"}`},
	{name: "a username's holder", tool: "get_principal", arguments: map[string]any{"username": "dana"},
		at: "GET /v1/principals/dana", answer: fakeAnswer{status: 200, etag: `"p1"`, body: `{"kind":"user","username":"dana"}`},
		wantCall: &seen{method: "GET", target: "/v1/principals/dana"}, wantResult: `{"etag":"\"p1\"","kind":"user","username":"dana"}`},
	{name: "a username outside the caller's organizations", tool: "get_principal", arguments: map[string]any{"username": "eve"},
		at: "GET /v1/principals/eve", answer: fakeAnswer{status: 404, body: `{"status":404,"code":"principal.not_found"}`},
		wantCall: &seen{method: "GET", target: "/v1/principals/eve"}, wantError: "principal.not_found"},
	{name: "the theme changed", tool: "update_my_preferences", arguments: map[string]any{"theme": "dark", "ifMatch": "0"},
		at: "PATCH /v1/me/preferences", answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"theme":"dark","version":1}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/me/preferences", body: `{"theme":"dark"}`, ifMatch: `"0"`},
		wantResult: `{"etag":"\"1\"","theme":"dark","version":1}`},
	{name: "an organization's spend in a month, in a zone", tool: "get_organization_spend",
		arguments: map[string]any{"org": "acme", "month": "2026-11", "zone": "Asia/Jerusalem"},
		at:        "GET /v1/orgs/acme/spend", answer: fakeAnswer{status: 200, body: `{"month":"2026-11"}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/spend?month=2026-11&zone=Asia%2FJerusalem"}, wantResult: `{"month":"2026-11"}`},
	{name: "an organization's usage unchanged since its etag", tool: "get_organization_usage", arguments: map[string]any{"org": "acme", "ifNoneMatch": "4"},
		at: "GET /v1/orgs/acme/usage", answer: fakeAnswer{status: 200, etag: `"4"`, body: `{}`, unchanged: 1},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/usage", ifNoneMatch: `"4"`}, wantResult: `{"etag":"\"4\"","unchanged":true}`},
	{name: "a custom role renamed", tool: "update_role", arguments: map[string]any{"org": "acme", "role": roleID, "name": "Triage"},
		at: "PATCH /v1/orgs/acme/roles/" + roleID, answer: fakeAnswer{status: 200, body: `{"name":"Triage"}`},
		wantCall: &seen{method: "PATCH", target: "/v1/orgs/acme/roles/" + roleID, body: `{"name":"Triage"}`}, wantResult: `{"name":"Triage"}`},
	{name: "a role still held, not deleted", tool: "delete_role", arguments: map[string]any{"org": "acme", "role": roleID},
		at: "DELETE /v1/orgs/acme/roles/" + roleID, answer: fakeAnswer{status: 409, body: `{"status":409,"code":"role.held"}`},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/roles/" + roleID}, wantError: "role.held"},
	{name: "an invitation cancelled", tool: "cancel_invitation", arguments: map[string]any{"org": "acme", "id": invitationID},
		at: "DELETE /v1/orgs/acme/invitations/" + invitationID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/invitations/" + invitationID}, wantResult: "Done."},
	{name: "an invitation declined", tool: "decline_invitation", arguments: map[string]any{"id": invitationID},
		at: "POST /v1/me/invitations/" + invitationID + "/decline", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "POST", target: "/v1/me/invitations/" + invitationID + "/decline"}, wantResult: "Done."},
	{name: "a request to join declined", tool: "decline_join_request", arguments: map[string]any{"org": "acme", "id": "r1"},
		at: "POST /v1/orgs/acme/join-requests/r1/decline", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/join-requests/r1/decline"}, wantResult: "Done."},
	{name: "the caller's requests to join", tool: "list_my_join_requests",
		at: "GET /v1/me/join-requests", answer: fakeAnswer{status: 200, body: `{"joinRequests":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/me/join-requests"}, wantResult: `{"joinRequests":[]}`},
	{name: "an API key deleted", tool: "delete_api_key", arguments: map[string]any{"org": "acme", "key": apiKeyID},
		at: "DELETE /v1/orgs/acme/api-keys/" + apiKeyID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/api-keys/" + apiKeyID}, wantResult: "Done."},
	{name: "an API key's last role kept", tool: "revoke_api_key_role", arguments: map[string]any{"org": "acme", "key": apiKeyID, "role": roleID},
		at: "DELETE /v1/orgs/acme/api-keys/" + apiKeyID + "/roles/" + roleID, answer: fakeAnswer{status: 409, body: `{"status":409,"code":"api_key.last_role"}`},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/api-keys/" + apiKeyID + "/roles/" + roleID}, wantError: "api_key.last_role"},
	{name: "the caller's preferences", tool: "get_my_preferences",
		at: "GET /v1/me/preferences", answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"theme":"dark","version":1}`},
		wantCall: &seen{method: "GET", target: "/v1/me/preferences"}, wantResult: `{"etag":"\"1\"","theme":"dark","version":1}`},
	{name: "a session of the caller's ended", tool: "revoke_my_session", arguments: map[string]any{"id": "s1"},
		at: "DELETE /v1/me/sessions/s1", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/me/sessions/s1"}, wantResult: "Done."},
	{name: "the caller's personal tokens", tool: "list_my_tokens",
		at: "GET /v1/me/tokens", answer: fakeAnswer{status: 200, body: `{"tokens":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/me/tokens"}, wantResult: `{"tokens":[]}`},
	{name: "the installation's public access", tool: "get_installation",
		at: "GET /v1/installation", answer: fakeAnswer{status: 200, body: `{"publicAccess":true}`},
		wantCall: &seen{method: "GET", target: "/v1/installation"}, wantResult: `{"publicAccess":true}`},
	{name: "the home's next page of public repositories", tool: "get_home", arguments: map[string]any{"publicAfter": "p12"},
		at: "GET /v1/home", answer: fakeAnswer{status: 200, body: `{"public":[],"yours":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/home?publicAfter=p12"}, wantResult: `{"public":[],"yours":[]}`},
}
