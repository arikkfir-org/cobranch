package mcpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
)

// TestOAuthPointsTheWay holds the server to the protocol's authorization: with OAuth, its 401 names its protected
// resource metadata, which names it as the resource and the Auth server as its authorization server; without, the 401
// names no metadata and there is none to read.
func TestOAuthPointsTheWay(t *testing.T) {
	t.Parallel()
	resource, _ := url.Parse("https://cobranch.example.com/mcp")    // a constant
	authServer, _ := url.Parse("https://cobranch.example.com/auth") // a constant
	ownHost, _ := url.Parse("https://mcp.cobranch.example.com")     // a constant
	tests := []struct {
		name          string
		oauth         OAuth
		wantChallenge string
		wantMetadata  bool
	}{
		{name: "with OAuth, under a path", oauth: OAuth{Resource: resource, AuthServer: authServer},
			wantChallenge: `Bearer realm="cobranch", resource_metadata="https://cobranch.example.com/.well-known/oauth-protected-resource/mcp"`,
			wantMetadata:  true},
		{name: "with OAuth, on its own host", oauth: OAuth{Resource: ownHost, AuthServer: authServer},
			wantChallenge: `Bearer realm="cobranch", resource_metadata="https://mcp.cobranch.example.com/.well-known/oauth-protected-resource"`,
			wantMetadata:  true},
		{name: "without", wantChallenge: `Bearer realm="cobranch"`},
		{name: "with a resource but no Auth server", oauth: OAuth{Resource: resource}, wantChallenge: `Bearer realm="cobranch"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			restURL, _ := url.Parse("http://rest.invalid") // never called: no request here carries a credential
			handler, err := NewHandler("test", restURL, nil, nil, tt.oauth, http.DefaultClient)
			if err != nil {
				t.Fatalf("NewHandler() = %v", err)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", nil))
			if recorder.Code != http.StatusUnauthorized || recorder.Header().Get("WWW-Authenticate") != tt.wantChallenge {
				t.Errorf("no credential: %d, WWW-Authenticate %q; want 401, %q", recorder.Code, recorder.Header().Get("WWW-Authenticate"), tt.wantChallenge)
			}
			checkMetadata(t, handler, tt.wantMetadata, tt.oauth.Resource, authServer)
		})
	}
}

// checkMetadata checks the handler's protected resource metadata: none, or resource's with authServer as its
// authorization server.
func checkMetadata(t *testing.T, handler http.Handler, want bool, resource, authServer *url.URL) {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, metadataPath, nil))
	if !want {
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("metadata: %d, want 401: there is none", recorder.Code)
		}
		return
	}
	var got struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil || recorder.Code != http.StatusOK {
		t.Fatalf("metadata: %d, %v", recorder.Code, err)
	}
	if got.Resource != resource.String() || !slices.Equal(got.AuthorizationServers, []string{authServer.String()}) {
		t.Errorf("metadata = %+v, want resource %s and authorization server %s", got, resource, authServer)
	}
}
