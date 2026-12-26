package mcpclient_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"cobranch.dev/internal/adapters/mcpclient"
	"cobranch.dev/internal/adapters/mcpserver"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/harness"
	"cobranch.dev/internal/services/reviewer"
)

// fixture is the MCP server in front of a REST API that answers as rest does, to the task's token alone, and a Server
// that calls it. between, when set, sees each request to the MCP server first, and answers it when it answers true.
type fixture struct {
	server  *mcpclient.Server
	between func(w http.ResponseWriter, r *http.Request, body string) bool
}

func newFixture(t *testing.T, rest http.HandlerFunc) *fixture {
	t.Helper()
	token := auth.NewSecret(auth.PrefixTaskToken)
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/me" {
			_, _ = io.WriteString(w, `{}`) // the answer goes nowhere else
			return
		}
		rest(w, r)
	}))
	t.Cleanup(restServer.Close)
	restURL, err := url.Parse(restServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := mcpserver.NewHandler("test", restURL, nil, nil, mcpserver.OAuth{}, restServer.Client())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	mcpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading a request: %v", err)
		}
		if f.between != nil && f.between(w, r, string(body)) {
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(mcpServer.Close)
	f.server = mcpclient.New(mcpServer.URL, file, "test", mcpServer.Client())
	return f
}

// tool is the server's tool of name.
func (f *fixture) tool(t *testing.T, name string) harness.ServerTool {
	t.Helper()
	listed, err := f.server.ServerTools(t.Context())
	if err != nil {
		t.Fatalf("ServerTools() = %v", err)
	}
	i := slices.IndexFunc(listed, func(s harness.ServerTool) bool { return s.Name == name })
	if i < 0 {
		t.Fatalf("the server has no tool %s", name)
	}
	return listed[i]
}

func TestServerTools(t *testing.T) {
	t.Parallel()
	listed, err := newFixture(t, nil).server.ServerTools(t.Context())
	if err != nil || len(listed) != len(mcpserver.Tools()) {
		t.Fatalf("ServerTools() = %d tools, %v; want %d", len(listed), err, len(mcpserver.Tools()))
	}
	got := map[string]harness.ServerTool{}
	for _, s := range listed {
		got[s.Name] = s
	}
	for name, want := range map[string]harness.ServerTool{"get_issue": {ReadOnly: true}, "create_issue": {}, "delete_label": {Repeatable: true}} {
		s := got[name]
		if s.ReadOnly != want.ReadOnly || s.Repeatable != want.Repeatable || s.Description == "" || !json.Valid(s.Parameters) {
			t.Errorf("%s = %+v, want read only %t, repeatable %t", name, s, want.ReadOnly, want.Repeatable)
		}
	}
	for _, name := range harness.PromptedTools {
		if _, ok := got[name]; !ok {
			t.Errorf("the system prompt names %s, which the server doesn't offer", name)
		}
	}
	for _, name := range reviewer.Comments {
		if s, ok := got[name]; !ok || s.ReadOnly {
			t.Errorf("a review comments with %s, which the server offers: %t, and which only reads: %t", name, ok, s.ReadOnly)
		}
	}
}

func TestCallTool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, tool, input string
		// lost is how many calls the server answers with a gateway's error.
		lost       int32
		status     int
		body       string
		wantCalls  int32
		want       string
		wantErr    string
		wantDoubts bool
	}{
		{name: "a change", tool: "create_issue", input: `{"org":"acme","title":"Sweep","repositoryID":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}`,
			status: http.StatusCreated, body: `{"number":43}`, wantCalls: 1, want: `{"number":43}`},
		{name: "a refusal", tool: "get_issue", input: `{"org":"acme","number":42}`, status: http.StatusForbidden, body: `{"code":"forbidden"}`,
			wantCalls: 1, wantErr: `{"code":"forbidden"}`},
		{name: "a read the server lost", tool: "get_issue", input: `{"org":"acme","number":42}`, lost: 1, status: http.StatusOK, body: `{"number":42}`,
			wantCalls: 2, want: `{"number":42}`},
		{name: "a change the server lost", tool: "create_issue", input: `{"org":"acme"}`, lost: 1, wantCalls: 1, wantErr: "Bad Gateway", wantDoubts: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body) // the call's result shows it
			})
			called := f.tool(t, tt.tool)
			var callCount atomic.Int32
			f.between = func(w http.ResponseWriter, _ *http.Request, body string) bool {
				if !strings.Contains(body, `"tools/call"`) {
					return false
				}
				if callCount.Add(1) > tt.lost {
					return false
				}
				w.WriteHeader(http.StatusBadGateway)
				return true
			}
			got, err := f.server.CallTool(t.Context(), called, json.RawMessage(tt.input))
			if got != tt.want || (err != nil) != (tt.wantErr != "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("CallTool() = %q, %v; want %q, %q", got, err, tt.want, tt.wantErr)
			}
			if errors.Is(err, harness.ErrNoAnswer) != tt.wantDoubts {
				t.Errorf("CallTool() = %v, want no answer: %t", err, tt.wantDoubts)
			}
			if callCount.Load() != tt.wantCalls {
				t.Errorf("the server took %d calls, want %d", callCount.Load(), tt.wantCalls)
			}
		})
	}
}

func TestCallToolRefusesAnotherToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.between = func(_ http.ResponseWriter, r *http.Request, _ string) bool {
		r.Header.Set("Authorization", "Bearer "+auth.NewSecret(auth.PrefixTaskToken))
		return false
	}
	if _, err := f.server.CallTool(t.Context(), harness.ServerTool{Spec: harness.Spec{Name: "get_me"}}, json.RawMessage(`{}`)); err == nil || errors.Is(err, harness.ErrNoAnswer) {
		t.Errorf("CallTool() = %v, want a refusal", err)
	}
}
