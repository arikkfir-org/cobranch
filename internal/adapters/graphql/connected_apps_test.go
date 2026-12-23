package graphql

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/orgs"
)

// claudeApp is the app the tests' people let in.
var claudeApp = auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"}

func TestMyConnectedApps(t *testing.T) {
	tests := []struct {
		name     string
		viewer   func(session, app auth.Authentication) *auth.Authentication
		query    func(grantID uuid.UUID) string
		wantBody []string
	}{
		{name: "list as anonymous", query: fixedQuery(`{ viewer { connectedApps { id } } }`), wantBody: []string{`{"data":{"viewer":null}}`}},
		{name: "list as Alice", viewer: sessionViewer, query: fixedQuery(`{ viewer { connectedApps { app { name } access organizationIDs person { id } } } }`),
			wantBody: []string{`"connectedApps":[{"app":{"name":"Claude"},"access":"READ","organizationIDs":["`, `"person":null}]`}},
		{name: "end one", viewer: sessionViewer, query: func(grantID uuid.UUID) string { return `mutation { endConnectedApp(id: "` + grantID.String() + `") }` },
			wantBody: []string{`{"data":{"endConnectedApp":true}}`}},
		{name: "end one as the app", viewer: appViewer, query: func(grantID uuid.UUID) string { return `mutation { endConnectedApp(id: "` + grantID.String() + `") }` },
			wantBody: []string{`"code":"FORBIDDEN"`, `"reason":"app.forbidden"`}},
		{name: "end one she never gave", viewer: sessionViewer, query: fixedQuery(`mutation { endConnectedApp(id: "` + uuid.NewString() + `") }`),
			wantBody: []string{`{"data":{"endConnectedApp":false}}`}},
		{name: "end nonsense", viewer: sessionViewer, query: fixedQuery(`mutation { endConnectedApp(id: "nope") }`),
			wantBody: []string{`{"data":{"endConnectedApp":false}}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			alice := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: "Alice"}},
				Session: auth.Session{ID: uuid.New()}}
			grant := auth.OAuthGrant{ID: uuid.New(), PrincipalID: alice.User.ID, Client: claudeApp, Access: auth.OAuthRead, OrgIDs: []uuid.UUID{uuid.New()}}
			store := authtest.NewStore()
			store.Users[alice.User.ID] = alice.User
			store.AddOAuthGrant(grant)
			service := auth.NewService(store, nil, auth.Settings{})
			app := auth.Authentication{User: alice.User, Credential: auth.Credential{ID: grant.ID, Kind: auth.CredentialOAuth, PrincipalID: alice.User.ID, OAuth: grant}}
			// The app's token writes, so only the rule that apps never manage their person's access refuses it.
			app.Credential.OAuth.Access = auth.OAuthWrite
			var viewer *auth.Authentication
			if tt.viewer != nil {
				viewer = tt.viewer(alice, app)
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":`+jsonString(tt.query(grant.ID))+`}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			as(viewer, NewHandler("v1", "", service, emptyOrgs(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, req)
			for _, want := range tt.wantBody {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body = %s, want %s in it", rec.Body, want)
				}
			}
		})
	}
}

func sessionViewer(session, _ auth.Authentication) *auth.Authentication { return &session }

func appViewer(_, app auth.Authentication) *auth.Authentication { return &app }

func TestOrganizationConnectedApps(t *testing.T) {
	withApp := func(f *orgFixture) {
		person := f.max.User.Principal
		person.Username = "max"
		f.store.Apps = map[uuid.UUID][]orgs.ConnectedApp{f.acme.ID: {{
			Grant:  auth.OAuthGrant{ID: uuid.New(), PrincipalID: f.max.User.ID, Client: claudeApp, Access: auth.OAuthWrite},
			Person: person,
		}}}
	}
	document := func(*orgFixture) string {
		return `{ organization(slug: "acme") { connectedApps { app { name } access organizationIDs person { displayName username } } } }`
	}
	runOrgCases(t, []orgCase{
		{name: "the Owner", viewer: olivia, before: withApp, document: document,
			want: []string{`"connectedApps":[{"app":{"name":"Claude"},"access":"WRITE","organizationIDs":null,"person":{"displayName":"Max","username":"max"}}]`}},
		{name: "a Member", viewer: maxim, before: withApp, document: document, wantCode: forbidden},
	})
}

// TestConnectedAppAccess shows every access a person may give an app as one of the schema's values.
func TestConnectedAppAccess(t *testing.T) {
	tests := []struct {
		access auth.OAuthAccess
		want   ConnectedAppAccess
	}{
		{auth.OAuthRead, ConnectedAppAccessRead},
		{auth.OAuthWrite, ConnectedAppAccessWrite},
		{auth.OAuthAdminister, ConnectedAppAccessAdminister},
	}
	for _, tt := range tests {
		t.Run(string(tt.access), func(t *testing.T) {
			got := connectedApp(auth.OAuthGrant{Access: tt.access}).Access
			if got != tt.want || !got.IsValid() {
				t.Errorf("connectedApp(%s).Access = %q (valid %t), want %q", tt.access, got, got.IsValid(), tt.want)
			}
		})
	}
}
