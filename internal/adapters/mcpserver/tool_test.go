package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	contract "cobranch.dev/api"
)

func TestToolsBuildTheirOperationsRequests(t *testing.T) {
	t.Parallel()
	spec, err := contract.REST()
	if err != nil {
		t.Fatalf("contract.REST() = %v", err)
	}
	tests := []struct {
		name        string
		operation   string
		arguments   map[string]any
		wantMethod  string
		wantPath    string
		wantQuery   string
		wantBody    string
		wantType    string
		wantRefusal string
	}{
		{name: "a merge patch keeps a null, which removes its field", operation: "updateIssue",
			arguments:  map[string]any{"org": "acme", "number": 42, "status": "delivered", "estimate": "m", "assigneeID": nil, "ifMatch": "3"},
			wantMethod: http.MethodPatch, wantPath: "/orgs/acme/issues/42", wantBody: `{"assigneeID":null,"estimate":"m","status":"delivered"}`, wantType: mergePatch},
		{name: "a merge patch leaves out what the call leaves out", operation: "updateLabel",
			arguments:  map[string]any{"org": "acme", "label": "6f1c0f5e-3d6a-4c47-9d1e-2b8f6a1d9c00", "name": "bug", "ifMatch": "*"},
			wantMethod: http.MethodPatch, wantPath: "/orgs/acme/labels/6f1c0f5e-3d6a-4c47-9d1e-2b8f6a1d9c00", wantBody: `{"name":"bug"}`, wantType: mergePatch},
		{name: "a JSON body drops a null, as left out", operation: "createIssue",
			arguments:  map[string]any{"org": "acme", "title": "Crash on start", "repositoryID": "r1", "assigneeID": nil},
			wantMethod: http.MethodPost, wantPath: "/orgs/acme/issues", wantBody: `{"repositoryID":"r1","title":"Crash on start"}`, wantType: "application/json"},
		{name: "a null in a merge patch still fills no path", operation: "updateIssue", arguments: map[string]any{"org": "acme", "number": nil, "title": "x"},
			wantRefusal: "argument number is required"},
		{name: "an array in the query, one parameter per item", operation: "listRuns",
			arguments:  map[string]any{"org": "acme", "repo": "api", "state": []string{"queued", "running"}, "q": "crash"},
			wantMethod: http.MethodGet, wantPath: "/orgs/acme/repos/api/runs", wantQuery: "q=crash&state=queued&state=running"},
		{name: "one value for an array parameter", operation: "listRuns", arguments: map[string]any{"org": "acme", "repo": "api", "state": "failed"},
			wantMethod: http.MethodGet, wantPath: "/orgs/acme/repos/api/runs", wantQuery: "state=failed"},
		{name: "a next page keeps every value of an array parameter", operation: "listRuns",
			arguments:  map[string]any{"org": "acme", "repo": "api", "cursor": pageCursor("cursor=abc&state=queued&state=running")},
			wantMethod: http.MethodGet, wantPath: "/orgs/acme/repos/api/runs", wantQuery: "cursor=abc&state=queued&state=running"},
		{name: "a parameter of JSON, encoded", operation: "listIssues",
			arguments: map[string]any{"org": "acme", "filter": map[string]any{"conditions": []any{map[string]any{"property": "assignee", "operator": "is", "values": []string{"me"}}}},
				"groupBy": "status"},
			wantMethod: http.MethodGet, wantPath: "/orgs/acme/issues",
			wantQuery: url.Values{"filter": {`{"conditions":[{"operator":"is","property":"assignee","values":["me"]}]}`}, "groupBy": {"status"}}.Encode()},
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
			if got.method != tt.wantMethod || got.path != tt.wantPath || got.query.Encode() != tt.wantQuery || string(got.body) != tt.wantBody || got.contentType != tt.wantType {
				t.Errorf("request() = %s %s?%s %q as %q; want %s %s?%s %q as %q", got.method, got.path, got.query.Encode(), got.body, got.contentType,
					tt.wantMethod, tt.wantPath, tt.wantQuery, tt.wantBody, tt.wantType)
			}
		})
	}
}

// requestOf is the REST request a tool of operation makes of arguments, or why it refuses them.
func requestOf(t *testing.T, spec *openapi3.T, operation string, arguments map[string]any) (request, error) {
	t.Helper()
	bound, err := bind(spec, Tool{Name: operation, Operation: operation})
	if err != nil {
		t.Fatalf("bind(%s) = %v", operation, err)
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatalf("Marshal(%v) = %v", arguments, err)
	}
	return bound.request(encoded)
}

func TestCallerSendsItsBodysMediaType(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		r    request
		want string
	}{
		{name: "a merge patch", r: request{method: http.MethodPatch, path: "/orgs/acme/issues/1", body: []byte(`{"title":"x"}`), contentType: mergePatch}, want: mergePatch},
		{name: "JSON", r: request{method: http.MethodPost, path: "/orgs/acme/issues", body: []byte(`{"title":"x"}`), contentType: "application/json"}, want: "application/json"},
		{name: "no body", r: request{method: http.MethodGet, path: "/orgs/acme/issues"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := make(chan string, 1)
			restServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got <- r.Header.Get("Content-Type")
				w.WriteHeader(http.StatusNoContent)
			}))
			defer restServer.Close()
			restURL, _ := url.Parse(restServer.URL) // httptest's own URL
			api := caller{baseURL: restURL.JoinPath("v1"), client: restServer.Client()}
			tt.r.query = url.Values{}
			if _, err := api.call(context.Background(), "Bearer key", tt.r); err != nil {
				t.Fatalf("call() = %v", err)
			}
			if sent := <-got; sent != tt.want {
				t.Errorf("Content-Type = %q, want %q", sent, tt.want)
			}
		})
	}
}
