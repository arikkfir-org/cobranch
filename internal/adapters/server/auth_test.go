package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// fakeAuthenticator signs the token "cbs_alice" in as Alice and "cbk_deploy" as the API key Deploy, fails
// "cbs_down", and refuses the rest.
type fakeAuthenticator struct{}

func (fakeAuthenticator) Authenticate(_ context.Context, token string) (auth.Authentication, error) {
	switch token {
	case "cbs_alice":
		return auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.MustParse("00000000-0000-7000-8000-00000000aaaa"), DisplayName: "Alice"}}}, nil
	case "cbk_deploy":
		return auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.MustParse("00000000-0000-7000-8000-00000000bbbb"), Kind: auth.KindAPIKey, DisplayName: "Deploy"}}}, nil
	case "cbs_down":
		return auth.Authentication{}, errors.New("down")
	default:
		return auth.Authentication{}, auth.ErrUnauthenticated
	}
}

func TestAuthenticate(t *testing.T) {
	const console = "https://cobranch.example.com"
	tests := []struct {
		name        string
		method      string
		token       string
		bearer      string
		origin      string
		contentType string
		body        string
		upload      string
		wantStatus  int
		wantViewer  string
		// wantToken is the credential the request's context carries on for an internal call; none for Anonymous.
		wantToken string
	}{
		{name: "no cookie", method: "GET", wantStatus: 200, wantViewer: "anonymous"},
		{name: "a live session", method: "GET", token: "cbs_alice", wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a dead session", method: "GET", token: "cbs_old", wantStatus: 401},
		{name: "a check that fails", method: "GET", token: "cbs_down", wantStatus: 500},
		{name: "a JSON mutation from the Console", method: "POST", token: "cbs_alice", origin: console, contentType: "application/json", body: "{}", wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a JSON mutation with no Origin", method: "POST", token: "cbs_alice", contentType: "application/json; charset=utf-8", body: "{}", wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a merge patch from the Console", method: "PATCH", token: "cbs_alice", origin: console, contentType: "application/merge-patch+json", body: "{}", wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a merge patch from another origin", method: "PATCH", token: "cbs_alice", origin: "https://evil.example.com", contentType: "application/merge-patch+json", body: "{}", wantStatus: 403},
		{name: "a JSON look-alike", method: "POST", token: "cbs_alice", origin: console, contentType: "application/jsonp", body: "{}", wantStatus: 403},
		{name: "a mutation from another origin", method: "POST", token: "cbs_alice", origin: "https://evil.example.com", contentType: "application/json", body: "{}", wantStatus: 403},
		{name: "a file from the Console", method: "POST", token: "cbs_alice", origin: console, contentType: "application/octet-stream", body: "\x89PNG", wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a file from another origin", method: "POST", token: "cbs_alice", origin: "https://evil.example.com", contentType: "application/octet-stream", body: "\x89PNG", wantStatus: 403},
		{name: "a file whose type isn't said", method: "POST", token: "cbs_alice", origin: console, body: "\x89PNG", wantStatus: 403},
		{name: "a form with a file", method: "POST", token: "cbs_alice", contentType: "multipart/form-data; boundary=a", body: "--a--", wantStatus: 403},
		{name: "a form from the Console", method: "POST", token: "cbs_alice", origin: console, contentType: "application/x-www-form-urlencoded", body: "a=b", wantStatus: 403},
		{name: "a form with no Origin", method: "POST", token: "cbs_alice", contentType: "text/plain", body: "{}", wantStatus: 403},
		{name: "a DELETE with no body from the Console", method: "DELETE", token: "cbs_alice", origin: console, wantStatus: 200, wantViewer: "Alice", wantToken: "cbs_alice"},
		{name: "a mutation without the cookie", method: "POST", origin: "https://evil.example.com", contentType: "text/plain", body: "x", wantStatus: 200, wantViewer: "anonymous"},
		{name: "an API key", method: "GET", bearer: "Bearer cbk_deploy", wantStatus: 200, wantViewer: "Deploy", wantToken: "cbk_deploy"},
		{name: "an API key's mutation from anywhere", method: "POST", bearer: "bearer cbk_deploy", origin: "https://evil.example.com", contentType: "text/plain", body: "x", wantStatus: 200, wantViewer: "Deploy", wantToken: "cbk_deploy"},
		{name: "an API key beside the cookie", method: "GET", token: "cbs_alice", bearer: "Bearer cbk_deploy", wantStatus: 200, wantViewer: "Deploy", wantToken: "cbk_deploy"},
		{name: "a dead API key", method: "GET", bearer: "Bearer cbk_old", wantStatus: 401},
		{name: "an upload password beside a dead API key", method: "POST", bearer: "Bearer cbk_old", contentType: "application/octet-stream", body: "x", upload: "cbu_a", wantStatus: 200, wantViewer: "anonymous"},
		{name: "an upload password beside an API key", method: "POST", bearer: "Bearer cbk_deploy", contentType: "application/octet-stream", body: "x", upload: "cbu_a", wantStatus: 200, wantViewer: "anonymous"},
		{name: "another scheme", method: "GET", bearer: "Basic cbk_deploy", wantStatus: 200, wantViewer: "anonymous"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, token := authenticate(tt.method, tt.body, tt.token, tt.origin, tt.contentType, tt.bearer, tt.upload)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if rec.Code == 401 && rec.Header().Get("WWW-Authenticate") == "" {
				t.Error("a 401 names no WWW-Authenticate scheme")
			}
			if tt.wantViewer != "" && rec.Body.String() != tt.wantViewer {
				t.Errorf("viewer = %q, want %q", rec.Body, tt.wantViewer)
			}
			if token != tt.wantToken {
				t.Errorf("token carried on = %q, want %q", token, tt.wantToken)
			}
		})
	}
}

// authenticate serves a request through Authenticate for the Console's origin, with the session cookie token and the
// Authorization header bearer and the upload password upload when given, and returns the answer, whose body names the
// viewer, and the token the request's context carried on.
func authenticate(method, body, token, origin, contentType, bearer, upload string) (*httptest.ResponseRecorder, string) {
	var carried string
	h := Authenticate(auth.HostCookie, fakeAuthenticator{}, "https://cobranch.example.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		carried, _ = auth.Token(r.Context())
		if v, ok := auth.Viewer(r.Context()); ok {
			_, _ = io.WriteString(w, v.User.DisplayName)
			return
		}
		_, _ = io.WriteString(w, "anonymous")
	}))
	req := cookieRequest(method, body, token, origin, contentType)
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	}
	if upload != "" {
		req.Header.Set(UploadPasswordHeader, upload)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, carried
}

// cookieRequest is a request for /v1/me with body, the session cookie token, and the Origin and Content-Type headers
// that are not empty.
func cookieRequest(method, body, token, origin, contentType string) *http.Request {
	req := httptest.NewRequest(method, "/v1/me", strings.NewReader(body))
	if body == "" {
		req.ContentLength = 0
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: auth.HostCookie, Value: token})
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req
}
