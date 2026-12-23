package mcpserver

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	contract "cobranch.dev/api"
	"cobranch.dev/internal/services/auth"
)

func TestAdminToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, adminTools, adminListings)
}

// adminListings are how the server lists each Back-office tool.
var adminListings = []listedTool{
	{tool: "admin_get_version", wantReadOnly: true, wantAnswered: "version"},
	{tool: "admin_whoami", wantReadOnly: true, wantAnswered: "permissions"},
	{tool: "admin_list_organizations", wantOptional: []string{"cursor", "limit", "q"}, wantReadOnly: true, wantAnswered: "nextCursor"},
	{tool: "admin_create_organization", wantRequired: []string{"name", "ownerEmail", "slug"}, wantAnswered: "members"},
	{tool: "admin_enter_organization", wantRequired: []string{"org", "reason"}, wantAnswered: "reason"},
	{tool: "admin_get_organization_limits", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "gitData"},
	{tool: "admin_change_organization_limits", wantRequired: []string{"ifMatch", "org"}, wantOptional: []string{"gitData", "repositories"}, wantAnswered: "gitData"},
	{tool: "admin_list_users", wantOptional: []string{"cursor", "limit", "q"}, wantReadOnly: true, wantAnswered: "users"},
	{tool: "admin_list_start_problems", wantOptional: []string{"cursor", "limit"}, wantReadOnly: true, wantAnswered: "startProblems"},
	{tool: "admin_get_settings", wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "locked"},
	{tool: "admin_change_settings", wantRequired: []string{"ifMatch"}, wantOptional: []string{"githubApp", "publicAccess", "signUp"}, wantAnswered: "locked"},
	{tool: "admin_remove_github_app", wantRequired: []string{"ifMatch"}, wantDestructive: true},
	{tool: "admin_list_identity_providers", wantReadOnly: true, wantAnswered: "providers"},
	{tool: "admin_add_identity_provider", wantRequired: []string{"clientID", "clientSecret", "id", "name"}, wantOptional: []string{"issuer", "preset"},
		wantAnswered: "issuer"},
	{tool: "admin_get_identity_provider", wantRequired: []string{"provider"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "issuer"},
	{tool: "admin_change_identity_provider", wantRequired: []string{"ifMatch", "provider"}, wantOptional: []string{"clientID", "clientSecret", "issuer", "name"},
		wantAnswered: "issuer"},
	{tool: "admin_remove_identity_provider", wantRequired: []string{"ifMatch", "provider"}, wantDestructive: true},
	{tool: "admin_list_id_token_keys", wantReadOnly: true, wantAnswered: "keys"},
	{tool: "admin_replace_id_token_keys", wantDestructive: true, wantAnswered: "keys"},
	{tool: "admin_get_model_catalog", wantReadOnly: true, wantAnswered: "providers"},
	{tool: "admin_sync_model_catalog", wantAnswered: "providers"},
}

func TestAdminToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribedIn(t, contract.Admin, adminTools)
}

func TestAdminToolsCallTheAdminAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, adminCalls)
}

// adminCalls are calls of the Back-office tools, each with the Admin API's request it makes, which the test's server
// takes under /admin.
var adminCalls = []toolCall{
	{name: "who the caller is at the installation", tool: "admin_whoami",
		at: "GET /admin/v1/me", answer: fakeAnswer{status: 200, body: `{"permissions":["installation.manage"]}`},
		wantCall: &seen{method: "GET", target: "/admin/v1/me"}, wantResult: `{"permissions":["installation.manage"]}`},
	{name: "a page of organizations found by name", tool: "admin_list_organizations", arguments: map[string]any{"q": "acme", "limit": 20},
		at:         "GET /admin/v1/orgs",
		answer:     fakeAnswer{status: 200, link: `<?cursor=abc&limit=20&q=acme>; rel="next"`, body: `{"organizations":[]}`},
		wantCall:   &seen{method: "GET", target: "/admin/v1/orgs?limit=20&q=acme"},
		wantResult: `{"nextCursor":"` + pageCursor("cursor=abc&limit=20&q=acme") + `","organizations":[]}`},
	{name: "an organization made for its owner", tool: "admin_create_organization",
		arguments: map[string]any{"slug": "acme", "name": "Acme", "ownerEmail": "alice@example.com"},
		at:        "POST /admin/v1/orgs", answer: fakeAnswer{status: 201, body: `{"slug":"acme"}`},
		wantCall:   &seen{method: "POST", target: "/admin/v1/orgs", body: `{"name":"Acme","ownerEmail":"alice@example.com","slug":"acme"}`},
		wantResult: `{"slug":"acme"}`},
	{name: "an organization entered, with the reason", tool: "admin_enter_organization", arguments: map[string]any{"org": "acme", "reason": "A support request."},
		at: "POST /admin/v1/orgs/acme/entries", answer: fakeAnswer{status: 201, body: `{"slug":"acme"}`},
		wantCall: &seen{method: "POST", target: "/admin/v1/orgs/acme/entries", body: `{"reason":"A support request."}`}, wantResult: `{"slug":"acme"}`},
	{name: "an organization's own limit cleared", tool: "admin_change_organization_limits", arguments: map[string]any{"org": "acme", "repositories": nil, "ifMatch": "3"},
		at: "PATCH /admin/v1/orgs/acme/limits", answer: fakeAnswer{status: 200, etag: `"4"`, body: `{"slug":"acme"}`},
		wantCall:   &seen{method: "PATCH", target: "/admin/v1/orgs/acme/limits", body: `{"repositories":null}`, ifMatch: `"3"`},
		wantResult: `{"etag":"\"4\"","slug":"acme"}`},
	{name: "settings unchanged since their etag", tool: "admin_get_settings", arguments: map[string]any{"ifNoneMatch": "7"},
		at: "GET /admin/v1/settings", answer: fakeAnswer{status: 200, etag: `"7"`, body: `{}`, unchanged: 1},
		wantCall: &seen{method: "GET", target: "/admin/v1/settings", ifNoneMatch: `"7"`}, wantResult: `{"etag":"\"7\"","unchanged":true}`},
	{name: "a setting the values lock, refused", tool: "admin_change_settings", arguments: map[string]any{"publicAccess": "on", "ifMatch": "7"},
		at: "PATCH /admin/v1/settings", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"settings.locked"}`},
		wantCall: &seen{method: "PATCH", target: "/admin/v1/settings", body: `{"publicAccess":"on"}`, ifMatch: `"7"`}, wantError: "settings.locked"},
	{name: "an identity provider removed", tool: "admin_remove_identity_provider", arguments: map[string]any{"provider": "okta", "ifMatch": "2"},
		at: "DELETE /admin/v1/providers/okta", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/admin/v1/providers/okta", ifMatch: `"2"`}, wantResult: "Done."},
	{name: "the ID token keys replaced", tool: "admin_replace_id_token_keys",
		at: "POST /admin/v1/id-token-keys", answer: fakeAnswer{status: 201, body: `{"keys":[]}`},
		wantCall: &seen{method: "POST", target: "/admin/v1/id-token-keys"}, wantResult: `{"keys":[]}`},
	{name: "a caller the Admin API refuses", tool: "admin_list_users",
		at: "GET /admin/v1/users", answer: fakeAnswer{status: 403, body: `{"status":403,"code":"forbidden"}`},
		wantCall: &seen{method: "GET", target: "/admin/v1/users"}, wantError: "forbidden"},
}

func TestEveryAdminOperationIsATools(t *testing.T) {
	t.Parallel()
	spec, err := contract.Admin()
	if err != nil {
		t.Fatalf("contract.Admin() = %v", err)
	}
	performed := map[string]string{}
	restTools := map[string]bool{}
	for _, tool := range Tools() {
		restTools[tool.Name] = true
	}
	for _, tool := range adminTools {
		if restTools[tool.Name] {
			t.Errorf("tool %s is both the REST API's and the Admin API's", tool.Name)
		}
		if other, taken := performed[tool.Operation]; taken {
			t.Errorf("tools %s and %s both perform %s", other, tool.Name, tool.Operation)
		}
		performed[tool.Operation] = tool.Name
	}
	operations := map[string]bool{}
	for _, item := range spec.Paths.Map() {
		for _, operation := range item.Operations() {
			operations[operation.OperationID] = true
			if performed[operation.OperationID] == "" {
				t.Errorf("the Admin API's operation %s has no tool", operation.OperationID)
			}
		}
	}
	for operation, tool := range performed {
		if !operations[operation] {
			t.Errorf("tool %s performs %s, and the Admin API has none of that name", tool, operation)
		}
	}
}

func TestNoAdminToolsWithoutTheAdminServer(t *testing.T) {
	t.Parallel()
	restServer := httptest.NewServer(&fakeREST{answers: map[string]fakeAnswer{}})
	t.Cleanup(restServer.Close)
	restURL, err := url.Parse(restServer.URL)
	if err != nil {
		t.Fatalf("Parse(%q) = %v", restServer.URL, err)
	}
	handler, err := NewHandler("test", restURL, nil, nil, OAuth{}, restServer.Client())
	if err != nil {
		t.Fatalf("NewHandler() = %v", err)
	}
	mcpServer := httptest.NewServer(handler)
	t.Cleanup(mcpServer.Close)
	listed, err := connect(t, mcpServer.URL, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	for _, tool := range listed.Tools {
		if strings.HasPrefix(tool.Name, "admin_") {
			t.Errorf("the server lists %s without the Admin server", tool.Name)
		}
	}
	if len(listed.Tools) != len(Tools()) {
		t.Errorf("the server lists %d tools, want the REST API's %d", len(listed.Tools), len(Tools()))
	}
}
