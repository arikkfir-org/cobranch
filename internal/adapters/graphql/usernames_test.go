package graphql

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
)

func TestUsernames(t *testing.T) {
	tests := []struct {
		name     string
		as       auth.Kind
		query    string
		wantBody []string
	}{
		{name: "a free one", as: auth.KindUser, query: `mutation { changeUsername(username: "Alice-A", expectedVersion: 1) { username version } }`,
			wantBody: []string{`{"data":{"changeUsername":{"username":"alice-a","version":2}}}`}},
		{name: "from any version", as: auth.KindUser, query: `mutation { changeUsername(username: "alice-a") { username } }`,
			wantBody: []string{`{"data":{"changeUsername":{"username":"alice-a"}}}`}},
		{name: "another's", as: auth.KindUser, query: `mutation { changeUsername(username: "bob") { username } }`,
			wantBody: []string{`"code":"CONFLICT"`, `"reason":"username.taken"`}},
		{name: "from a version gone by", as: auth.KindUser, query: `mutation { changeUsername(username: "alice-a", expectedVersion: 7) { username } }`,
			wantBody: []string{`"code":"CONFLICT"`, `"reason":"precondition.failed"`}},
		{name: "from a version below 1", as: auth.KindUser, query: `mutation { changeUsername(username: "alice-a", expectedVersion: -1) { username } }`,
			wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"version.invalid"`}},
		{name: "a reserved one", as: auth.KindUser, query: `mutation { changeUsername(username: "root") { username } }`,
			wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"username.reserved"`}},
		{name: "as an API key", as: auth.KindAPIKey, query: `mutation { changeUsername(username: "alice-a") { username } }`,
			wantBody: []string{`"code":"FORBIDDEN"`}},
		{name: "as anonymous", query: `mutation { changeUsername(username: "alice-a") { username } }`, wantBody: []string{`"code":"UNAUTHENTICATED"`}},
		{name: "check one taken", as: auth.KindUser, query: `{ usernameCheck(username: "Bob") { username taken } }`,
			wantBody: []string{`{"data":{"usernameCheck":{"username":"bob","taken":true}}}`}},
		{name: "check one free", as: auth.KindAgent, query: `{ usernameCheck(username: "carol") { username taken } }`,
			wantBody: []string{`{"data":{"usernameCheck":{"username":"carol","taken":false}}}`}},
		{name: "check one of the wrong shape", as: auth.KindUser, query: `{ usernameCheck(username: "-bob") { taken } }`,
			wantBody: []string{`"code":"BAD_USER_INPUT"`, `"reason":"username.invalid"`}},
		{name: "check as anonymous", query: `{ usernameCheck(username: "bob") { taken } }`, wantBody: []string{`"code":"UNAUTHENTICATED"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := authtest.NewStore()
			alice, bob := uuid.New(), uuid.New()
			store.Users[alice] = auth.User{Principal: auth.Principal{ID: alice, Kind: auth.KindUser, DisplayName: "Alice", Username: "alice"}, Version: 1}
			store.Users[bob] = auth.User{Principal: auth.Principal{ID: bob, Kind: auth.KindUser, DisplayName: "Bob", Username: "bob"}, Version: 1}
			var viewer *auth.Authentication
			if tt.as != "" {
				u := store.Users[alice]
				u.Kind = tt.as
				viewer = &auth.Authentication{User: u}
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":`+jsonString(tt.query)+`}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			as(viewer, NewHandler("v1", "", auth.NewService(store, nil, auth.Settings{}), emptyOrgs(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, req)
			for _, want := range tt.wantBody {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body = %s, want %s in it", rec.Body, want)
				}
			}
		})
	}
}
