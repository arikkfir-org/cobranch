package mcpserver

import (
	"testing"
)

func TestArtifactToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, artifactTools, artifactListings)
}

// artifactListings are how the server lists each artifact tool.
var artifactListings = []listedTool{
	{tool: "list_organization_artifacts", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "kind", "mine", "repositoryID", "waitSeconds"},
		wantReadOnly: true, wantAnswered: "artifacts"},
	{tool: "list_repository_artifacts", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "kind", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "artifacts"},
	{tool: "create_organization_artifact", wantRequired: []string{"body", "kind", "mediaType", "org", "title"},
		wantOptional: []string{"branch", "id", "note", "organizationAccess", "repositoryAccess", "summary"}, wantAnswered: "head"},
	{tool: "create_repository_artifact", wantRequired: []string{"body", "kind", "mediaType", "org", "repo", "title"},
		wantOptional: []string{"branch", "id", "note", "organizationAccess", "repositoryAccess", "summary"}, wantAnswered: "head"},
	{tool: "get_artifact", wantRequired: []string{"artifactID", "org"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "head"},
	{tool: "update_artifact", wantRequired: []string{"artifactID", "ifMatch", "org"},
		wantOptional: []string{"organizationAccess", "publicAccess", "repositoryAccess", "summary", "title"}, wantAnswered: "head"},
	{tool: "delete_artifact", wantRequired: []string{"artifactID", "ifMatch", "org"}, wantDestructive: true},
	{tool: "get_artifact_access", wantRequired: []string{"artifactID", "org"}, wantReadOnly: true, wantAnswered: "grants"},
	{tool: "share_artifact", wantRequired: []string{"artifactID", "org", "principalID", "role"}},
	{tool: "unshare_artifact", wantRequired: []string{"artifactID", "org", "principal"}, wantDestructive: true},
	{tool: "list_artifact_versions", wantRequired: []string{"artifactID", "org"}, wantReadOnly: true, wantAnswered: "versions"},
	{tool: "get_artifact_version", wantRequired: []string{"artifactID", "org", "version"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true,
		wantAnswered: "body"},
	{tool: "get_raw_artifact_version", wantRequired: []string{"artifactID", "org", "version"}, wantOptional: []string{"download", "ifNoneMatch"},
		wantReadOnly: true, wantAnswered: "data"},
	{tool: "add_artifact_version", wantRequired: []string{"artifactID", "body", "ifMatch", "mediaType", "org"}, wantOptional: []string{"id", "note"},
		wantAnswered: "number"},
	{tool: "list_my_artifact_access", wantReadOnly: true, wantAnswered: "grants"},
}

func TestArtifactToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribed(t, artifactTools)
}

// The IDs that the artifact tools' calls name.
const (
	artifactID          = "0193b1c2-0000-7000-8000-000000000041"
	artifactPrincipalID = "0193b1c2-0000-7000-8000-000000000042"
)

func TestArtifactToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, artifactCalls)
}

// artifactCalls are calls of the artifact tools, each with the REST request it makes.
var artifactCalls = []toolCall{
	{name: "a repository's diagram made", tool: "create_repository_artifact",
		arguments: map[string]any{"org": "acme", "repo": "api", "title": "Login flow", "kind": "diagram", "mediaType": "text/markdown", "body": "# Login"},
		at:        "POST /v1/orgs/acme/repos/api/artifacts", answer: fakeAnswer{status: 201, body: `{"id":"` + artifactID + `","title":"Login flow"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/repos/api/artifacts",
			body: `{"body":"# Login","kind":"diagram","mediaType":"text/markdown","title":"Login flow"}`},
		wantResult: `{"id":"` + artifactID + `","title":"Login flow"}`},
	{name: "the caller's reports in an organization", tool: "list_organization_artifacts", arguments: map[string]any{"org": "acme", "kind": "report", "mine": true},
		at: "GET /v1/orgs/acme/artifacts", answer: fakeAnswer{status: 200, body: `{"artifacts":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/artifacts?kind=report&mine=true"}, wantResult: `{"artifacts":[]}`},
	{name: "an artifact retitled at its etag", tool: "update_artifact", arguments: map[string]any{"org": "acme", "artifactID": artifactID, "title": "Sign-in flow", "ifMatch": "2"},
		at: "PATCH /v1/orgs/acme/artifacts/" + artifactID, answer: fakeAnswer{status: 200, etag: `"3"`, body: `{"title":"Sign-in flow"}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/orgs/acme/artifacts/" + artifactID, body: `{"title":"Sign-in flow"}`, ifMatch: `"2"`},
		wantResult: `{"etag":"\"3\"","title":"Sign-in flow"}`},
	{name: "an artifact deleted", tool: "delete_artifact", arguments: map[string]any{"org": "acme", "artifactID": artifactID, "ifMatch": "3"},
		at: "DELETE /v1/orgs/acme/artifacts/" + artifactID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/artifacts/" + artifactID, ifMatch: `"3"`}, wantResult: "Done."},
	{name: "an artifact shared with an agent", tool: "share_artifact",
		arguments: map[string]any{"org": "acme", "artifactID": artifactID, "principalID": artifactPrincipalID, "role": "editor"},
		at:        "POST /v1/orgs/acme/artifacts/" + artifactID + "/access", answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/artifacts/" + artifactID + "/access",
			body: `{"principalID":"` + artifactPrincipalID + `","role":"editor"}`},
		wantResult: "Done."},
	{name: "an artifact's share taken", tool: "unshare_artifact", arguments: map[string]any{"org": "acme", "artifactID": artifactID, "principal": artifactPrincipalID},
		at: "DELETE /v1/orgs/acme/artifacts/" + artifactID + "/access/" + artifactPrincipalID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/artifacts/" + artifactID + "/access/" + artifactPrincipalID}, wantResult: "Done."},
	{name: "a version added after another", tool: "add_artifact_version",
		arguments: map[string]any{"org": "acme", "artifactID": artifactID, "mediaType": "text/markdown", "body": "# Sign-in", "ifMatch": "3"},
		at:        "POST /v1/orgs/acme/artifacts/" + artifactID + "/versions", answer: fakeAnswer{status: 412, body: `{"status":412,"code":"precondition.failed"}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/artifacts/" + artifactID + "/versions", body: `{"body":"# Sign-in","mediaType":"text/markdown"}`,
			ifMatch: `"3"`},
		wantError: "precondition.failed"},
	{name: "an artifact's second version", tool: "get_artifact_version", arguments: map[string]any{"org": "acme", "artifactID": artifactID, "version": 2},
		at: "GET /v1/orgs/acme/artifacts/" + artifactID + "/versions/2", answer: fakeAnswer{status: 200, body: `{"body":"# Login","number":2}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/artifacts/" + artifactID + "/versions/2"}, wantResult: `{"body":"# Login","number":2}`},
	{name: "what the caller may reach of others' artifacts", tool: "list_my_artifact_access",
		at: "GET /v1/me/artifact-access", answer: fakeAnswer{status: 200, body: `{"grants":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/me/artifact-access"}, wantResult: `{"grants":[]}`},
}
