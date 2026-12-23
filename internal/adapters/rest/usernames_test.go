package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
)

// usernameCase is a request about usernames, by a viewer of kind as (none for anonymous), and what it answers.
type usernameCase struct {
	name   string
	as     auth.Kind
	method string
	path   string
	header http.Header
	body   string
	// wantStatus, and wantCode for a refusal; want the body's username and taken, and wantVersion its version, for an
	// answer.
	wantStatus  int
	wantCode    string
	want        string
	wantTaken   bool
	wantVersion int64
}

func TestUsernames(t *testing.T) {
	t.Parallel()
	patch := func(tag string) http.Header {
		h := http.Header{"Content-Type": {"application/merge-patch+json"}}
		if tag != "" {
			h.Set("If-Match", tag)
		}
		return h
	}
	tests := []usernameCase{
		{name: "change as anonymous", method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"alice-a"}`, wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "a free one, from the version read", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch(`"1"`), body: `{"username":"Alice-A"}`,
			wantStatus: 200, want: "alice-a", wantVersion: 2},
		{name: "from whichever version is there", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"alice-a"}`,
			wantStatus: 200, want: "alice-a", wantVersion: 2},
		{name: "a change that names nothing keeps it", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch(`"1"`), body: `{}`,
			wantStatus: 200, want: "alice", wantVersion: 1},
		{name: "another's", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"bob"}`, wantStatus: 409, wantCode: "username.taken"},
		{name: "from a version gone by", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch(`"7"`), body: `{"username":"alice-a"}`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "nothing from a version gone by", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch(`"7"`), body: `{}`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "without If-Match", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch(""), body: `{"username":"alice-a"}`,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "of the wrong shape", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"alice_a"}`,
			wantStatus: 400, wantCode: "username.invalid"},
		{name: "a reserved one", as: auth.KindUser, method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"root"}`,
			wantStatus: 400, wantCode: "username.reserved"},
		{name: "change as an API key", as: auth.KindAPIKey, method: "PATCH", path: "/v1/me", header: patch("*"), body: `{"username":"alice-a"}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "check as anonymous", method: "GET", path: "/v1/usernames/bob", wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "check one taken, in capitals", as: auth.KindUser, method: "GET", path: "/v1/usernames/Bob", wantStatus: 200, want: "bob", wantTaken: true},
		{name: "check one free", as: auth.KindAPIKey, method: "GET", path: "/v1/usernames/carol", wantStatus: 200, want: "carol"},
		{name: "check a reserved one", as: auth.KindUser, method: "GET", path: "/v1/usernames/root", wantStatus: 400, wantCode: "username.reserved"},
		{name: "me unchanged since its tag", as: auth.KindUser, method: "GET", path: "/v1/me", header: http.Header{"If-None-Match": {meTag(t)}}, wantStatus: 304},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { runUsernameCase(t, tt) })
	}
}

// usernameService is sign-in's service over Alice, a person holding alice at version 1, and Bob, holding bob, by fixed
// IDs, so that Alice's ETag is the same in each.
func usernameService() (*auth.Service, auth.User) {
	store := authtest.NewStore()
	alice, bob := uuid.MustParse("00000000-0000-7000-8000-0000000a11ce"), uuid.MustParse("00000000-0000-7000-8000-000000000b0b")
	store.Users[alice] = auth.User{Principal: auth.Principal{ID: alice, Kind: auth.KindUser, DisplayName: "Alice", Username: "alice"}, Version: 1}
	store.Users[bob] = auth.User{Principal: auth.Principal{ID: bob, Kind: auth.KindUser, DisplayName: "Bob", Username: "bob"}, Version: 1}
	return auth.NewService(store, nil, auth.Settings{}), store.Users[alice]
}

// meTag is Alice's ETag, as GET /v1/me answers it.
func meTag(t *testing.T) string {
	t.Helper()
	service, alice := usernameService()
	rec := httptest.NewRecorder()
	viewer := auth.Authentication{User: alice}
	as(&viewer, NewHandler("v1", service, emptyOrgs(t), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, httptest.NewRequest("GET", "/v1/me", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") == "" {
		t.Fatalf("GET /v1/me = %d, ETag %q", rec.Code, rec.Header().Get("ETag"))
	}
	return rec.Header().Get("ETag")
}

// runUsernameCase serves tt's request, as Alice under the kind tt names, and checks its answer.
func runUsernameCase(t *testing.T, tt usernameCase) {
	t.Helper()
	service, alice := usernameService()
	var viewer *auth.Authentication
	if tt.as != "" {
		alice.Kind = tt.as
		viewer = &auth.Authentication{User: alice}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
	for k, v := range tt.header {
		req.Header[k] = v
	}
	as(viewer, NewHandler("v1", service, emptyOrgs(t), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, req)
	if rec.Code != tt.wantStatus {
		t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
	}
	switch {
	case tt.wantCode != "":
		checkBody(t, rec, "", tt.wantCode)
		return
	case tt.wantStatus == http.StatusNotModified:
		return
	}
	var body struct {
		Username string `json:"username"`
		Taken    bool   `json:"taken"`
		Version  int64  `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Username != tt.want || body.Taken != tt.wantTaken || body.Version != tt.wantVersion {
		t.Errorf("body = %+v, want %s, taken %t, version %d", body, tt.want, tt.wantTaken, tt.wantVersion)
	}
	if tt.method == "PATCH" && !strings.HasPrefix(rec.Header().Get("ETag"), `"`+strconv.FormatInt(tt.wantVersion, 10)+"-") {
		t.Errorf("ETag = %q, want one of version %d", rec.Header().Get("ETag"), tt.wantVersion)
	}
}
