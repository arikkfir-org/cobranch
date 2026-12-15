package auth_test

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
)

// The app the OAuth tests sign in: its document's URL, the MCP server it asks tokens for, and the Auth server.
const (
	appID    = "https://app.example.com/oauth/client.json"
	resource = "https://cobranch.example.com/mcp"
	issuer   = "https://cobranch.example.com/auth"
	callback = "https://app.example.com/callback"
	verifier = "a-verifier-of-forty-three-characters-or-more-0123"
)

// documents is an auth.ClientDocuments that answers the documents it holds by URL, and fails for any other.
type documents map[string]string

func (d documents) Fetch(_ context.Context, clientID string) ([]byte, error) {
	doc, ok := d[clientID]
	if !ok {
		return nil, errors.New("unreachable")
	}
	return []byte(doc), nil
}

// appDocument is the app's client document: a name, its callback and a loopback one, and no secret.
const appDocument = `{"client_id": "` + appID + `", "client_name": "Claude", "redirect_uris": ["` + callback + `", "http://localhost/callback"],
	"grant_types": ["authorization_code", "refresh_token"], "response_types": ["code"], "token_endpoint_auth_method": "none"}`

// newOAuthService returns a service that authorizes apps whose documents docs holds, over a fake store with one person,
// who holds the permissions held, at now.
func newOAuthService(docs documents, held ...string) (*auth.Service, *authtest.Store, auth.Authentication) {
	s, store, _ := newService(auth.Settings{}, alice)
	s.OfferOAuth(docs, auth.NewAuthorizer(grants{held: held}), auth.OAuthSettings{Issuer: issuer, Resources: []string{resource}})
	person := auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: "Alice"}}
	store.Users[person.ID] = person
	return s, store, auth.Authentication{User: person, Session: auth.Session{ID: uuid.New(), UserID: person.ID}}
}

// appRequest is the app's authorization request, as the tests change it.
func appRequest() auth.AuthorizeRequest {
	return auth.AuthorizeRequest{ResponseType: "code", ClientID: appID, RedirectURI: callback, State: "xyz",
		CodeChallenge: auth.PKCEChallenge(verifier), CodeChallengeMethod: "S256", Resource: resource}
}

type authorizeCase struct {
	name         string
	change       func(*auth.AuthorizeRequest)
	docs         documents
	wantReason   string
	wantCode     string
	wantRedirect string
	wantResource string
	wantName     string
}

func authorizeCases() []authorizeCase {
	other := func(doc string) documents { return documents{appID: doc} }
	return []authorizeCase{
		{name: "Claude", wantRedirect: callback, wantResource: resource, wantName: "Claude"},
		{name: "a loopback redirect on any port", change: func(r *auth.AuthorizeRequest) { r.RedirectURI = "http://localhost:53682/callback" },
			wantRedirect: "http://localhost:53682/callback", wantResource: resource, wantName: "Claude"},
		{name: "no resource: the MCP server's", change: func(r *auth.AuthorizeRequest) { r.Resource = "" }, wantRedirect: callback, wantResource: resource, wantName: "Claude"},
		{name: "no name: the document's host", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `"]}`),
			wantRedirect: callback, wantResource: resource, wantName: "app.example.com"},
		{name: "an ID that isn't https", change: func(r *auth.AuthorizeRequest) { r.ClientID = "http://app.example.com/client.json" }, wantReason: auth.ClientReasonID},
		{name: "an ID without a path", change: func(r *auth.AuthorizeRequest) { r.ClientID = "https://app.example.com" }, wantReason: auth.ClientReasonID},
		{name: "an ID with dot segments", change: func(r *auth.AuthorizeRequest) { r.ClientID = "https://app.example.com/a/../client.json" }, wantReason: auth.ClientReasonID},
		{name: "a document that can't be fetched", change: func(r *auth.AuthorizeRequest) { r.ClientID = "https://gone.example.com/client.json" }, wantReason: auth.ClientReasonDocument},
		{name: "a document of another ID", docs: other(`{"client_id": "https://other.example.com/c.json", "redirect_uris": ["` + callback + `"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a secret", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `"], "token_endpoint_auth_method": "client_secret_basic"}`), wantReason: auth.ClientReasonDocument},
		{name: "a document that isn't JSON", docs: other(`<html>`), wantReason: auth.ClientReasonDocument},
		{name: "a document with an http redirect elsewhere", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "http://app.example.com/callback"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a script redirect", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "javascript:alert(1)"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a data redirect", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "data:text/html,hi"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a redirect's fragment", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "https://app.example.com/callback#x"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a redirect's user", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "https://user@app.example.com/callback"]}`), wantReason: auth.ClientReasonDocument},
		{name: "a document with a loopback IP redirect", docs: other(`{"client_id": "` + appID + `", "redirect_uris": ["` + callback + `", "http://127.0.0.1/callback"]}`),
			wantRedirect: callback, wantResource: resource, wantName: "app.example.com"},
		{name: "a redirect it doesn't list", change: func(r *auth.AuthorizeRequest) { r.RedirectURI = "https://evil.example.com/callback" }, wantReason: auth.ClientReasonRedirect},
		{name: "a loopback redirect on another path", change: func(r *auth.AuthorizeRequest) { r.RedirectURI = "http://localhost:53682/other" }, wantReason: auth.ClientReasonRedirect},
		{name: "a token, not a code", change: func(r *auth.AuthorizeRequest) { r.ResponseType = "token" }, wantCode: "unsupported_response_type"},
		{name: "no PKCE", change: func(r *auth.AuthorizeRequest) { r.CodeChallenge, r.CodeChallengeMethod = "", "" }, wantCode: "invalid_request"},
		{name: "plain PKCE", change: func(r *auth.AuthorizeRequest) { r.CodeChallengeMethod = "plain" }, wantCode: "invalid_request"},
		{name: "another resource", change: func(r *auth.AuthorizeRequest) { r.Resource = "https://elsewhere.example.com/mcp" }, wantCode: "invalid_target"},
	}
}

func TestAuthorize(t *testing.T) {
	for _, tt := range authorizeCases() {
		t.Run(tt.name, func(t *testing.T) {
			docs := tt.docs
			if docs == nil {
				docs = documents{appID: appDocument}
			}
			s, store, _ := newOAuthService(docs)
			in := appRequest()
			if tt.change != nil {
				tt.change(&in)
			}
			token, err := s.Authorize(context.Background(), in)
			checkAuthorizeError(t, err, tt)
			if tt.wantReason != "" || tt.wantCode != "" {
				return
			}
			got, ok := store.OAuthRows.Requests[string(auth.Hash(token))]
			if !ok || got.RedirectURI != tt.wantRedirect || got.Resource != tt.wantResource || got.Client.Name != tt.wantName ||
				got.State != "xyz" || !got.ExpiresAt.Equal(now.Add(10*time.Minute)) {
				t.Errorf("recorded %+v (%t), want redirect %s, resource %s, name %s", got, ok, tt.wantRedirect, tt.wantResource, tt.wantName)
			}
		})
	}
}

// checkAuthorizeError checks that err is the case's: a *ClientError of its reason, an *OAuthError of its code that goes
// back to the app's callback with the state, or none.
func checkAuthorizeError(t *testing.T, err error, tt authorizeCase) {
	t.Helper()
	var (
		clientErr *auth.ClientError
		oauthErr  *auth.OAuthError
	)
	switch {
	case tt.wantReason != "":
		if !errors.As(err, &clientErr) || clientErr.Reason != tt.wantReason {
			t.Fatalf("Authorize() = %v, want a ClientError of %s", err, tt.wantReason)
		}
	case tt.wantCode != "":
		if !errors.As(err, &oauthErr) || oauthErr.Code != tt.wantCode || oauthErr.RedirectURI != callback || oauthErr.State != "xyz" {
			t.Fatalf("Authorize() = %v, want an OAuthError of %s back to the app", err, tt.wantCode)
		}
	case err != nil:
		t.Fatalf("Authorize() = %v", err)
	}
}

// authorized is an app's request that the test's person answers: its token.
func authorized(t *testing.T, s *auth.Service) string {
	t.Helper()
	token, err := s.Authorize(context.Background(), appRequest())
	if err != nil {
		t.Fatalf("Authorize() = %v", err)
	}
	return token
}

// queryOf reads the query of the address an answer sends the browser to.
func queryOf(t *testing.T, address string) url.Values {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatalf("Parse(%q) = %v", address, err)
	}
	return u.Query()
}

func TestAnswerOAuth(t *testing.T) {
	orgID := uuid.New()
	administrator := []string{"installation.manage", "installation.users.manage", "orgs.create"}
	tests := []struct {
		name      string
		held      []string
		answer    auth.OAuthAnswer
		viaToken  bool
		wantErr   error
		wantField string
		wantQuery url.Values
	}{
		{name: "allowed, everywhere", answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthRead}, wantQuery: url.Values{"state": {"xyz"}, "iss": {issuer}}},
		{name: "allowed, in one organization", answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthWrite, OrgIDs: []uuid.UUID{orgID, orgID}},
			wantQuery: url.Values{"state": {"xyz"}, "iss": {issuer}}},
		{name: "an administrator lets it run the installation", held: administrator, answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthAdminister},
			wantQuery: url.Values{"state": {"xyz"}, "iss": {issuer}}},
		{name: "a person who doesn't manage the installation lets it run it", held: []string{"orgs.create"},
			answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthAdminister}, wantField: "access"},
		{name: "running the installation in one organization", held: administrator,
			answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthAdminister, OrgIDs: []uuid.UUID{orgID}}, wantField: "organizations"},
		{name: "denied", answer: auth.OAuthAnswer{}, wantQuery: url.Values{"error": {"access_denied"}, "error_description": {"the person refused the app"}, "state": {"xyz"}, "iss": {issuer}}},
		{name: "an access that isn't one", answer: auth.OAuthAnswer{Allow: true, Access: "admin"}, wantField: "access"},
		{name: "no organization picked", answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthRead, OrgIDs: []uuid.UUID{}}, wantField: "organizations"},
		{name: "through a token, not a session", answer: auth.OAuthAnswer{Allow: true, Access: auth.OAuthRead}, viaToken: true, wantErr: auth.ErrForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, store, person := newOAuthService(documents{appID: appDocument}, tt.held...)
			token := authorized(t, s)
			if tt.viaToken {
				person.Session = auth.Session{}
			}
			next, err := s.AnswerOAuth(context.Background(), person, token, tt.answer)
			if !answerErrorIs(err, tt.wantErr, tt.wantField) {
				t.Fatalf("AnswerOAuth() = %v, want %v or a ValidationError of %q", err, tt.wantErr, tt.wantField)
			}
			if err != nil {
				return
			}
			code := checkRedirect(t, next, tt.wantQuery, tt.answer.Allow)
			if _, err := s.AnswerOAuth(context.Background(), person, token, tt.answer); !errors.Is(err, auth.ErrNotFound) {
				t.Errorf("answering again = %v, want ErrNotFound", err)
			}
			if c, ok := store.OAuthRows.Codes[string(auth.Hash(code))]; tt.answer.Allow && (!ok || len(c.Approval.OrgIDs) != len(slices.Compact(slices.Clone(tt.answer.OrgIDs)))) {
				t.Errorf("code recorded %+v (%t)", c, ok)
			}
		})
	}
}

// checkRedirect checks where an answer sends the browser: back to the app with want in its query, and a code when
// allowed, which it answers.
func checkRedirect(t *testing.T, next string, want url.Values, allowed bool) string {
	t.Helper()
	q := queryOf(t, next)
	code := q.Get("code")
	q.Del("code")
	if !maps(q, want) || allowed != (code != "") {
		t.Errorf("answer sends the browser to %s, want %v with a code %t", next, want, allowed)
	}
	return code
}

// answerErrorIs reports whether err is a ValidationError of field, given one, or else want.
func answerErrorIs(err, want error, field string) bool {
	if field == "" {
		return errors.Is(err, want)
	}
	var validationErr *auth.ValidationError
	return errors.As(err, &validationErr) && validationErr.Field == field
}

// maps reports whether a and b hold the same values.
func maps(a, b url.Values) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}
