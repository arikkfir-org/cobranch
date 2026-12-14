package mcpserver

import (
	"testing"
)

func TestReviewerToolsTakeTheirOperationsArguments(t *testing.T) {
	t.Parallel()
	checkListedTools(t, reviewerTools, reviewerListings)
}

// reviewerListings are how the server lists each tool of reviewers.
var reviewerListings = []listedTool{
	{tool: "list_reviewers", wantRequired: []string{"org"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true, wantAnswered: "reviewers"},
	{tool: "create_reviewer", wantRequired: []string{"agent", "org"},
		wantOptional: []string{"branches", "include", "instructions", "maxDiffLines", "paths", "repositories", "required"}, wantAnswered: "takes"},
	{tool: "get_reviewer", wantRequired: []string{"org", "reviewerID"}, wantOptional: []string{"ifNoneMatch"}, wantReadOnly: true, wantAnswered: "takes"},
	{tool: "update_reviewer", wantRequired: []string{"ifMatch", "org", "reviewerID"},
		wantOptional: []string{"agent", "branches", "include", "instructions", "maxDiffLines", "paths", "repositories", "required"}, wantAnswered: "takes"},
	{tool: "delete_reviewer", wantRequired: []string{"ifMatch", "org", "reviewerID"}, wantDestructive: true},
	{tool: "list_repository_reviewers", wantRequired: []string{"org", "repo"}, wantOptional: []string{"ifNoneMatch", "waitSeconds"}, wantReadOnly: true,
		wantAnswered: "reviewers"},
}

func TestReviewerToolsDescribeEveryArgument(t *testing.T) {
	t.Parallel()
	checkArgumentsDescribed(t, reviewerTools)
}

// reviewerID is the reviewer the reviewer tools' calls name.
const reviewerID = "0193b1c2-0000-7000-8000-000000000041"

func TestReviewerToolsCallTheRESTAPI(t *testing.T) {
	t.Parallel()
	checkCalls(t, reviewerCalls)
}

// reviewerCalls are calls of the tools of reviewers, each with the REST request it makes.
var reviewerCalls = []toolCall{
	{name: "the reviewers, as they change", tool: "list_reviewers", arguments: map[string]any{"org": "acme", "ifNoneMatch": "3", "waitSeconds": 10},
		at: "GET /v1/orgs/acme/reviewers", answer: fakeAnswer{status: 200, etag: `"4"`, body: `{"reviewers":[]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/reviewers?waitSeconds=10", ifNoneMatch: `"3"`}, wantResult: `{"etag":"\"4\"","reviewers":[]}`},
	{name: "a required reviewer of some branches", tool: "create_reviewer",
		arguments: map[string]any{"org": "acme", "agent": "security", "required": true, "branches": []any{"release/*", "!release/old"}},
		at:        "POST /v1/orgs/acme/reviewers", answer: fakeAnswer{status: 201, etag: `"1"`, body: `{"id":"` + reviewerID + `","required":true}`},
		wantCall: &seen{method: "POST", target: "/v1/orgs/acme/reviewers",
			body: `{"agent":"security","branches":["release/*","!release/old"],"required":true}`},
		wantResult: `{"etag":"\"1\"","id":"` + reviewerID + `","required":true}`},
	{name: "a reviewer read", tool: "get_reviewer", arguments: map[string]any{"org": "acme", "reviewerID": reviewerID},
		at: "GET /v1/orgs/acme/reviewers/" + reviewerID, answer: fakeAnswer{status: 200, etag: `"1"`, body: `{"id":"` + reviewerID + `"}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/reviewers/" + reviewerID}, wantResult: `{"etag":"\"1\"","id":"` + reviewerID + `"}`},
	{name: "a reviewer's branches taken back to everything", tool: "update_reviewer",
		arguments: map[string]any{"org": "acme", "reviewerID": reviewerID, "branches": nil, "ifMatch": "1"},
		at:        "PATCH /v1/orgs/acme/reviewers/" + reviewerID, answer: fakeAnswer{status: 200, etag: `"2"`, body: `{"branches":[]}`},
		wantCall:   &seen{method: "PATCH", target: "/v1/orgs/acme/reviewers/" + reviewerID, body: `{"branches":null}`, ifMatch: `"1"`},
		wantResult: `{"branches":[],"etag":"\"2\""}`},
	{name: "a change without the version read", tool: "update_reviewer", arguments: map[string]any{"org": "acme", "reviewerID": reviewerID, "required": false},
		wantError: "argument ifMatch is required"},
	{name: "a reviewer removed", tool: "delete_reviewer", arguments: map[string]any{"org": "acme", "reviewerID": reviewerID, "ifMatch": "*"},
		at: "DELETE /v1/orgs/acme/reviewers/" + reviewerID, answer: fakeAnswer{status: 204},
		wantCall: &seen{method: "DELETE", target: "/v1/orgs/acme/reviewers/" + reviewerID, ifMatch: "*"}, wantResult: "Done."},
	{name: "a removal without the version read", tool: "delete_reviewer", arguments: map[string]any{"org": "acme", "reviewerID": reviewerID},
		wantError: "argument ifMatch is required"},
	{name: "a repository's reviewers", tool: "list_repository_reviewers", arguments: map[string]any{"org": "acme", "repo": "website"},
		at: "GET /v1/orgs/acme/repos/website/reviewers", answer: fakeAnswer{status: 200, body: `{"reviewers":[{"level":"repository","line":4}]}`},
		wantCall: &seen{method: "GET", target: "/v1/orgs/acme/repos/website/reviewers"}, wantResult: `{"reviewers":[{"level":"repository","line":4}]}`},
}
