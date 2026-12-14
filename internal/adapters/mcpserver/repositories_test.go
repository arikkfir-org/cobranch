package mcpserver

import (
	"testing"
)

func TestRepositoryToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, repositoryTools, repositoryListings)
}

// repositoryListings are how the server lists each repository tool.
var repositoryListings = []listedTool{
	{tool: "update_repository", wantRequired: []string{"org", "repo"}, wantOptional: []string{"description", "name", "slug"}, wantAnswered: "slug"},
	{tool: "delete_repository", wantRequired: []string{"ifMatch", "org", "repo"}, wantDestructive: true},
	{tool: "set_repository_visibility", wantRequired: []string{"ifMatch", "org", "repo", "visibility"}, wantAnswered: "visibility"},
	{tool: "get_directory_history", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "path", "ref"}, wantReadOnly: true,
		wantAnswered: "latestSHA"},
	{tool: "list_repository_access", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "access"},
	{tool: "list_repository_roles", wantRequired: []string{"org", "repo"}, wantReadOnly: true, wantAnswered: "roles"},
	{tool: "grant_repository_role", wantRequired: []string{"org", "principal", "repo", "roleID"}},
	{tool: "revoke_repository_role", wantRequired: []string{"org", "principal", "repo", "role"}, wantDestructive: true},
	{tool: "list_secrets", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "secrets"},
	{tool: "list_repository_secrets", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "secrets"},
	{tool: "create_secret", wantRequired: []string{"name", "org", "value"}, wantAnswered: "name"},
	{tool: "create_repository_secret", wantRequired: []string{"name", "org", "repo", "value"}, wantAnswered: "repositoryID"},
	{tool: "get_secret", wantRequired: []string{"id", "org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "name"},
	{tool: "replace_secret", wantRequired: []string{"id", "ifMatch", "name", "org"}, wantOptional: []string{"value"}, wantAnswered: "name"},
	{tool: "delete_secret", wantRequired: []string{"id", "ifMatch", "org"}, wantDestructive: true},
	{tool: "list_secret_access", wantRequired: []string{"id", "org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "access"},
	{tool: "grant_secret", wantRequired: []string{"id", "org", "principalID"}},
	{tool: "revoke_secret", wantRequired: []string{"id", "org", "principal"}, wantDestructive: true},
	{tool: "get_mirror_connection", wantRequired: []string{"org", "repo", "url"}, wantOptional: []string{"ifNoneMatch", "state"}, wantReadOnly: true,
		wantAnswered: "connectURL"},
	{tool: "list_mirrors", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "mirrors"},
	{tool: "create_mirror", wantRequired: []string{"org", "repo", "url"},
		wantOptional: []string{"caCertificate", "githubCode", "host", "onDrift", "secretID", "sshHostKey", "username", "visibility"}, wantAnswered: "url"},
	{tool: "get_mirror", wantRequired: []string{"id", "org", "repo"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "url"},
	{tool: "change_mirror", wantRequired: []string{"id", "ifMatch", "org", "repo"}, wantOptional: []string{"secretID", "state", "url"}, wantAnswered: "url"},
	{tool: "delete_mirror", wantRequired: []string{"id", "ifMatch", "org", "repo"}, wantDestructive: true},
	{tool: "get_mirror_plan", wantRequired: []string{"id", "org", "repo"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "changes"},
	{tool: "list_mirror_syncs", wantRequired: []string{"id", "org", "repo"}, wantOptional: []string{"cursor", "ifNoneMatch", "limit"}, wantReadOnly: true,
		wantAnswered: "syncs"},
	{tool: "sync_mirror", wantRequired: []string{"id", "org", "repo"}, wantOptional: []string{"planID"}, wantAnswered: "url"},
	{tool: "list_publication_checks", wantRequired: []string{"org", "repo"}, wantOptional: []string{"cursor", "ifNoneMatch", "limit", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "checks"},
	{tool: "start_publication_check", wantRequired: []string{"org", "repo"}, wantAnswered: "state"},
	{tool: "get_publication_check", wantRequired: []string{"id", "org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "findings"},
	{tool: "decide_publication_finding", wantRequired: []string{"decision", "finding", "id", "ifMatch", "org", "repo"}, wantAnswered: "checkID"},
	{tool: "list_organization_publication_checks", wantRequired: []string{"org"}, wantOptional: []string{"cursor", "ifNoneMatch", "limit", "waitSeconds"},
		wantReadOnly: true, wantAnswered: "checks"},
	{tool: "start_organization_publication_check", wantRequired: []string{"org"}, wantAnswered: "state"},
	{tool: "get_organization_publication_check", wantRequired: []string{"id", "org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "findings"},
	{tool: "decide_organization_publication_finding", wantRequired: []string{"decision", "finding", "id", "ifMatch", "org"}, wantAnswered: "checkID"},
	{tool: "list_log_findings", wantRequired: []string{"org", "repo"}, wantOptional: []string{"cursor", "ifNoneMatch", "limit", "run", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "nextCursor"},
	{tool: "decide_log_finding", wantRequired: []string{"decision", "finding", "ifMatch", "org", "repo"}, wantOptional: []string{"reason"}, wantAnswered: "container"},
}

func TestRepositoryToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribed(t, repositoryTools)
}

// The IDs that the repository tools' calls name.
const (
	secretID      = "0193b1c2-0000-7000-8000-000000000021"
	principalID   = "0193b1c2-0000-7000-8000-000000000022"
	mirrorID      = "0193b1c2-0000-7000-8000-000000000023"
	mirrorPlanID  = "0193b1c2-0000-7000-8000-000000000024"
	checkID       = "0193b1c2-0000-7000-8000-000000000025"
	findingID     = "0193b1c2-0000-7000-8000-000000000026"
	repositoryRID = "0193b1c2-0000-7000-8000-000000000027"
)

func TestRepositoryToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, repositoryCalls)
}

// repositoryCalls are calls of the repository tools, each with the REST request it makes.
var repositoryCalls = []toolCall{
	{name: "a repository renamed", tool: "update_repository", arguments: map[string]any{"org": "acme", "repo": "api", "name": "API"},
		at: "PATCH /v1/orgs/acme/repos/api", answer: fakeAnswer{status: 200, body: `{"name":"API","slug":"api"}`},
		wantCall: &seen{method: "PATCH", target: "/v1/orgs/acme/repos/api", body: `{"name":"API"}`}, wantResult: `{"name":"API","slug":"api"}`},
	{name: "a repository deleted at the etag it was decided on", tool: "delete_repository", arguments: map[string]any{"org": "acme", "repo": "api", "ifMatch": `"5"`},
		at: "DELETE /v1/orgs/acme/repos/api", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/repos/api", ifMatch: `"5"`}, wantResult: "Done."},
	{name: "a repository turned public in a private organization", tool: "set_repository_visibility",
		arguments: map[string]any{"org": "acme", "repo": "api", "visibility": "public", "ifMatch": "5"},
		at:        "PUT /v1/orgs/acme/repos/api/visibility", answer: fakeAnswer{status: 409, body: `{"status":409,"code":"visibility.organization_private"}`},
		wantCall:  &seen{method: "PUT", target: "/v1/orgs/acme/repos/api/visibility", body: `{"visibility":"public"}`, ifMatch: `"5"`},
		wantError: "visibility.organization_private"},
	{name: "what last changed a directory", tool: "get_directory_history", arguments: map[string]any{"org": "acme", "repo": "api", "ref": "main", "path": "cmd"},
		at: "GET /v1/orgs/acme/repos/api/tree/commits", answer: fakeAnswer{status: 200, body: `{"count":3}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/tree/commits?path=cmd&ref=main"}, wantResult: `{"count":3}`},
	{name: "a job made Secret reader on a repository", tool: "grant_repository_role",
		arguments: map[string]any{"org": "acme", "repo": "api", "principal": principalID, "roleID": repositoryRID},
		at:        "POST /v1/orgs/acme/repos/api/access/" + principalID + "/roles", answer: fakeAnswer{status: 204},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/repos/api/access/" + principalID + "/roles", body: `{"roleID":"` + repositoryRID + `"}`},
		wantResult: "Done."},
	{name: "a repository's secret added", tool: "create_repository_secret", arguments: map[string]any{"org": "acme", "repo": "api", "name": "NPM_TOKEN", "value": "s3cr3t"},
		at: "POST /v1/orgs/acme/repos/api/secrets", answer: fakeAnswer{status: 201, body: `{"id":"` + secretID + `","name":"NPM_TOKEN"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/repos/api/secrets", body: `{"name":"NPM_TOKEN","value":"s3cr3t"}`},
		wantResult: `{"id":"` + secretID + `","name":"NPM_TOKEN"}`},
	{name: "a secret renamed, keeping its value", tool: "replace_secret", arguments: map[string]any{"org": "acme", "id": secretID, "name": "NPM_PUBLISH_TOKEN", "ifMatch": "2"},
		at: "PUT /v1/orgs/acme/secrets/" + secretID, answer: fakeAnswer{status: 200, etag: `"3"`, body: `{"name":"NPM_PUBLISH_TOKEN"}`},
		wantCall:   &seen{method: "PUT", target: "/v1/orgs/acme/secrets/" + secretID, body: `{"name":"NPM_PUBLISH_TOKEN"}`, ifMatch: `"2"`},
		wantResult: `{"etag":"\"3\"","name":"NPM_PUBLISH_TOKEN"}`},
	{name: "a secret granted", tool: "grant_secret", arguments: map[string]any{"org": "acme", "id": secretID, "principalID": principalID},
		at: "POST /v1/orgs/acme/secrets/" + secretID + "/access", answer: fakeAnswer{status: 204},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/secrets/" + secretID + "/access", body: `{"principalID":"` + principalID + `"}`},
		wantResult: "Done."},
	{name: "how a GitHub remote would connect", tool: "get_mirror_connection",
		arguments: map[string]any{"org": "acme", "repo": "api", "url": "https://github.com/octocat/api.git", "state": "s1"},
		at:        "GET /v1/orgs/acme/repos/api/mirror-connection", answer: fakeAnswer{status: 200, body: `{"host":"github"}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/mirror-connection?state=s1&url=https%3A%2F%2Fgithub.com%2Foctocat%2Fapi.git"}, wantResult: `{"host":"github"}`},
	{name: "a mirror added", tool: "create_mirror", arguments: map[string]any{"org": "acme", "repo": "api", "url": "https://git.example.com/acme/api.git", "secretID": secretID},
		at: "POST /v1/orgs/acme/repos/api/mirrors", answer: fakeAnswer{status: 201, body: `{"id":"` + mirrorID + `"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/mirrors",
			body: `{"secretID":"` + secretID + `","url":"https://git.example.com/acme/api.git"}`},
		wantResult: `{"id":"` + mirrorID + `"}`},
	{name: "a mirror paused", tool: "change_mirror", arguments: map[string]any{"org": "acme", "repo": "api", "id": mirrorID, "state": "paused", "ifMatch": "4"},
		at: "PATCH /v1/orgs/acme/repos/api/mirrors/" + mirrorID, answer: fakeAnswer{status: 200, etag: `"5"`, body: `{"state":"paused"}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/orgs/acme/repos/api/mirrors/" + mirrorID, body: `{"state":"paused"}`, ifMatch: `"4"`},
		wantResult: `{"etag":"\"5\"","state":"paused"}`},
	{name: "a waiting mirror's plan confirmed", tool: "sync_mirror", arguments: map[string]any{"org": "acme", "repo": "api", "id": mirrorID, "planID": mirrorPlanID},
		at: "POST /v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/syncs", answer: fakeAnswer{status: 202, body: `{"state":"active"}`},
		wantCall:   &seen{method: "POST", target: "/v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/syncs", body: `{"planID":"` + mirrorPlanID + `"}`},
		wantResult: `{"state":"active"}`},
	{name: "a publication check started", tool: "start_publication_check", arguments: map[string]any{"org": "acme", "repo": "api"},
		at: "POST /v1/orgs/acme/repos/api/publication-checks", answer: fakeAnswer{status: 202, body: `{"id":"` + checkID + `","state":"pending"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/publication-checks"}, wantResult: `{"id":"` + checkID + `","state":"pending"}`},
	{name: "a finding dismissed", tool: "decide_publication_finding",
		arguments: map[string]any{"org": "acme", "repo": "api", "id": checkID, "finding": findingID, "decision": "dismissed", "ifMatch": "1"},
		at:        "PATCH /v1/orgs/acme/repos/api/publication-checks/" + checkID + "/findings/" + findingID,
		answer:    fakeAnswer{status: 200, etag: `"2"`, body: `{"decision":"dismissed"}`},
		wantCall: &seen{method: "PATCH", target: "/v1/orgs/acme/repos/api/publication-checks/" + checkID + "/findings/" + findingID,
			body: `{"decision":"dismissed"}`, ifMatch: `"1"`},
		wantResult: `{"decision":"dismissed","etag":"\"2\""}`},
	{name: "a log finding's decision taken back", tool: "decide_log_finding",
		arguments: map[string]any{"org": "acme", "repo": "api", "finding": findingID, "decision": nil, "reason": nil, "ifMatch": "2"},
		at:        "PATCH /v1/orgs/acme/repos/api/log-findings/" + findingID, answer: fakeAnswer{status: 200, etag: `"3"`, body: `{"decision":null}`},
		wantCall: &seen{method: "PATCH", target: "/v1/orgs/acme/repos/api/log-findings/" + findingID,
			body: `{"decision":null,"reason":null}`, ifMatch: `"2"`},
		wantResult: `{"decision":null,"etag":"\"3\""}`}, {name: "a principal's role on a repository taken", tool: "revoke_repository_role",
		arguments: map[string]any{"org": "acme", "repo": "api", "principal": principalID, "role": repositoryRID},
		at:        "DELETE /v1/orgs/acme/repos/api/access/" + principalID + "/roles/" + repositoryRID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/repos/api/access/" + principalID + "/roles/" + repositoryRID}, wantResult: "Done."},
	{name: "the roles a repository grants", tool: "list_repository_roles", arguments: map[string]any{"org": "acme", "repo": "api"},
		at: "GET /v1/orgs/acme/repos/api/roles", answer: fakeAnswer{status: 200, body: `{"roles":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/roles"}, wantResult: `{"roles":[]}`},
	{name: "who may read a secret", tool: "list_secret_access", arguments: map[string]any{"org": "acme", "id": secretID},
		at: "GET /v1/orgs/acme/secrets/" + secretID + "/access", answer: fakeAnswer{status: 200, body: `{"access":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/secrets/" + secretID + "/access"}, wantResult: `{"access":[]}`},
	{name: "a secret's grant taken", tool: "revoke_secret", arguments: map[string]any{"org": "acme", "id": secretID, "principal": principalID},
		at: "DELETE /v1/orgs/acme/secrets/" + secretID + "/access/" + principalID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/secrets/" + secretID + "/access/" + principalID}, wantResult: "Done."},
	{name: "a secret deleted after it changed", tool: "delete_secret", arguments: map[string]any{"org": "acme", "id": secretID, "ifMatch": "2"},
		at: "DELETE /v1/orgs/acme/secrets/" + secretID, answer: fakeAnswer{status: 412, body: `{"status":412,"code":"precondition.failed"}`},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/secrets/" + secretID, ifMatch: `"2"`}, wantError: "precondition.failed"},
	{name: "a mirror deleted", tool: "delete_mirror", arguments: map[string]any{"org": "acme", "repo": "api", "id": mirrorID, "ifMatch": "4"},
		at: "DELETE /v1/orgs/acme/repos/api/mirrors/" + mirrorID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/repos/api/mirrors/" + mirrorID, ifMatch: `"4"`}, wantResult: "Done."},
	{name: "what a mirror's next sync would change", tool: "get_mirror_plan", arguments: map[string]any{"org": "acme", "repo": "api", "id": mirrorID},
		at: "GET /v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/plan", answer: fakeAnswer{status: 200, body: `{"id":"` + mirrorPlanID + `","changes":[]}`},
		wantCall:   &seen{method: "GET", target: "/v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/plan"},
		wantResult: `{"changes":[],"id":"` + mirrorPlanID + `"}`},
	{name: "a page of a mirror's syncs", tool: "list_mirror_syncs", arguments: map[string]any{"org": "acme", "repo": "api", "id": mirrorID, "limit": 10},
		at: "GET /v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/syncs", answer: fakeAnswer{status: 200, body: `{"syncs":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/mirrors/" + mirrorID + "/syncs?limit=10"}, wantResult: `{"syncs":[]}`},
	{name: "an organization's publication check started", tool: "start_organization_publication_check", arguments: map[string]any{"org": "acme"},
		at: "POST /v1/orgs/acme/publication-checks", answer: fakeAnswer{status: 202, body: `{"id":"` + checkID + `","state":"running"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/publication-checks"}, wantResult: `{"id":"` + checkID + `","state":"running"}`},
	{name: "an organization's finding decided", tool: "decide_organization_publication_finding",
		arguments: map[string]any{"org": "acme", "id": checkID, "finding": findingID, "decision": "dismissed", "ifMatch": "1"},
		at:        "PATCH /v1/orgs/acme/publication-checks/" + checkID + "/findings/" + findingID, answer: fakeAnswer{status: 200, body: `{"decision":"dismissed"}`},
		wantCall: &seen{method: "PATCH", target: "/v1/orgs/acme/publication-checks/" + checkID + "/findings/" + findingID, body: `{"decision":"dismissed"}`,
			ifMatch: `"1"`},
		wantResult: `{"decision":"dismissed"}`},
	{name: "a run's log findings", tool: "list_log_findings", arguments: map[string]any{"org": "acme", "repo": "api", "run": 12},
		at: "GET /v1/orgs/acme/repos/api/log-findings", answer: fakeAnswer{status: 200, body: `{"findings":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/api/log-findings?run=12"}, wantResult: `{"findings":[]}`},
}
