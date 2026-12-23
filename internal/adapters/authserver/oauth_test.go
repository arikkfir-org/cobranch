package authserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// The app the tests sign in, the Auth server's public URL, which is its issuer, and the MCP server's.
const (
	appID    = "https://app.example.com/client.json"
	callback = "https://app.example.com/callback"
	issuer   = console + "/auth"
	resource = console + "/mcp"
	verifier = "a-verifier-of-forty-three-characters-or-more-0123"
)

// documents is an auth.ClientDocuments that answers the app's document alone.
type documents struct{}

func (documents) Fetch(_ context.Context, clientID string) ([]byte, error) {
	if clientID != appID {
		return nil, errors.New("unreachable")
	}
	return []byte(`{"client_id": "` + appID + `", "client_name": "Claude", "redirect_uris": ["` + callback + `"]}`), nil
}

// newOAuthHandler serves the Auth server, authorizing apps, with a signed-in person whose session token it returns.
func newOAuthHandler(t *testing.T) (http.Handler, *authtest.Store, string) {
	t.Helper()
	consoleURL, _ := url.Parse(console) // a constant
	store := authtest.NewStore()
	service := auth.NewService(store, nil, auth.Settings{})
	service.OfferOAuth(documents{}, auth.NewAuthorizer(orgstest.NewStore()), auth.OAuthSettings{Issuer: issuer, Resources: []string{resource}})
	person := auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: "Alice"}}
	store.Users[person.ID] = person
	token := auth.NewSecret(auth.PrefixSession)
	store.ByToken[string(auth.Hash(token))] = auth.Session{ID: uuid.New(), UserID: person.ID, LastSeenAt: time.Now(),
		IdleExpiresAt: time.Now().Add(time.Hour), ExpiresAt: time.Now().Add(time.Hour)}
	return Handler(service, auth.Cookie{Name: auth.HostCookie}, consoleURL, nil), store, token
}

// serve answers req through h.
func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOAuthMetadata(t *testing.T) {
	h, _, _ := newOAuthHandler(t)
	rec := serve(h, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("metadata: %d, %v", rec.Code, err)
	}
	want := map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token",
		"client_id_metadata_document_supported": true, "authorization_response_iss_parameter_supported": true}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("metadata[%s] = %v, want %v", k, got[k], v)
		}
	}
	for k, v := range map[string]string{"token_endpoint_auth_methods_supported": "none", "code_challenge_methods_supported": "S256"} {
		if list, _ := got[k].([]any); len(list) != 1 || list[0] != v {
			t.Errorf("metadata[%s] = %v, want [%s]", k, got[k], v)
		}
	}
	consoleURL, _ := url.Parse(console) // a constant
	plain := Handler(auth.NewService(authtest.NewStore(), nil, auth.Settings{}), auth.Cookie{Name: auth.HostCookie}, consoleURL, nil)
	if rec := serve(plain, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)); rec.Code != http.StatusNotFound {
		t.Errorf("without OAuth, metadata: %d, want 404", rec.Code)
	}
}

func TestAuthorizeRedirects(t *testing.T) {
	challenge := auth.PKCEChallenge(verifier)
	tests := []struct {
		name      string
		query     string
		wantStart string
		wantQuery url.Values
	}{
		{name: "to the consent page", query: "client_id=" + appID + "&redirect_uri=" + callback + "&code_challenge=" + challenge,
			wantStart: console + "/authorize/"},
		{name: "back to the app, with the error", query: "client_id=" + appID + "&redirect_uri=" + callback + "&code_challenge_method=plain",
			wantStart: callback + "?", wantQuery: url.Values{"error": {"invalid_request"}, "iss": {issuer}, "state": {"s"}}},
		{name: "to the Console, for an app it can't ask about", query: "client_id=https://gone.example.com/c.json&redirect_uri=" + callback,
			wantStart: console + "/authorize?", wantQuery: url.Values{"error": {auth.ClientReasonDocument}, "client": {"https://gone.example.com/c.json"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, _ := newOAuthHandler(t)
			target := "/authorize?response_type=code&state=s&code_challenge_method=S256&resource=" + url.QueryEscape(resource) + "&" + tt.query
			rec := serve(h, httptest.NewRequest(http.MethodGet, target, nil))
			location := rec.Header().Get("Location")
			if rec.Code != http.StatusFound || !strings.HasPrefix(location, tt.wantStart) {
				t.Fatalf("authorize: %d to %s, want 302 to %s…", rec.Code, location, tt.wantStart)
			}
			u, _ := url.Parse(location) // the handler's own
			for k, v := range tt.wantQuery {
				if u.Query().Get(k) != v[0] {
					t.Errorf("%s = %q, want %q", k, u.Query().Get(k), v[0])
				}
			}
		})
	}
}

// consentRequest is a request of the consent page: with the session cookie and the Origin when given.
func consentRequest(method, target, sessionToken, origin, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: auth.HostCookie, Value: sessionToken})
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestConsentToTokens(t *testing.T) {
	h, _, session := newOAuthHandler(t)
	start := "/authorize?response_type=code&state=s&code_challenge_method=S256&client_id=" + appID + "&code_challenge=" + auth.PKCEChallenge(verifier)
	requestToken := strings.TrimPrefix(serve(h, httptest.NewRequest(http.MethodGet, start, nil)).Header().Get("Location"), console+"/authorize/")
	page := "/authorizations/" + requestToken
	if rec := serve(h, consentRequest(http.MethodGet, page, "", "", "")); rec.Code != http.StatusUnauthorized {
		t.Errorf("the request, signed out: %d, want 401", rec.Code)
	}
	if rec := serve(h, consentRequest(http.MethodGet, page, session, console, "")); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Claude"`) {
		t.Errorf("the request: %d %s, want the app", rec.Code, rec.Body)
	}
	answer := `{"allow": true, "access": "write", "organizations": null}`
	for _, origin := range []string{"", "https://evil.example.com"} {
		if rec := serve(h, consentRequest(http.MethodPost, page, session, origin, answer)); rec.Code != http.StatusForbidden {
			t.Errorf("an answer from origin %q: %d, want 403", origin, rec.Code)
		}
	}
	rec := serve(h, consentRequest(http.MethodPost, page, session, console, answer))
	var answered struct{ RedirectURL string }
	if err := json.Unmarshal(rec.Body.Bytes(), &answered); err != nil || !strings.HasPrefix(answered.RedirectURL, callback+"?") {
		t.Fatalf("the answer: %d %s, want the app's callback", rec.Code, rec.Body)
	}
	u, _ := url.Parse(answered.RedirectURL) // the handler's own
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {appID}, "code": {u.Query().Get("code")}, "code_verifier": {verifier}}
	tokens := tokenRequest(t, h, "/token", form, http.StatusOK)
	if !strings.HasPrefix(tokens["access_token"], auth.PrefixOAuthAccess) || !strings.HasPrefix(tokens["refresh_token"], auth.PrefixOAuthRefresh) || tokens["token_type"] != "Bearer" {
		t.Errorf("tokens = %v", tokens)
	}
	if again := tokenRequest(t, h, "/token", form, http.StatusBadRequest); again["error"] != "invalid_grant" {
		t.Errorf("the code again = %v, want invalid_grant", again)
	}
	tokenRequest(t, h, "/revoke", url.Values{"token": {tokens["refresh_token"]}, "client_id": {appID}}, http.StatusOK)
}

// tokenRequest posts form to the endpoint at target and reads its JSON answer, which must have status want.
func tokenRequest(t *testing.T, h http.Handler, target string, form url.Values, want int) map[string]string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := serve(h, req)
	if rec.Code != want {
		t.Fatalf("POST %s: %d %s, want %d", target, rec.Code, rec.Body, want)
	}
	if target == "/token" && rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("POST %s: Cache-Control %q, want no-store", target, rec.Header().Get("Cache-Control"))
	}
	got := map[string]string{}
	if rec.Body.Len() > 0 {
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("POST %s: %v", target, err)
		}
		for k, v := range raw {
			if s, ok := v.(string); ok {
				got[k] = s
			}
		}
	}
	return got
}
