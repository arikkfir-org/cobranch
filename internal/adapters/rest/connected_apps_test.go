package rest

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// claudeApp is the app the tests' people let in.
var claudeApp = auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"}

// connectedAlice is Alice, signed in with a session, who let Claude read as her in one organization: the sign-in
// service over a store that holds her grant, her session and the app's own view of her.
func connectedAlice(t *testing.T) (*auth.Service, *authtest.Store, auth.Authentication, auth.Authentication) {
	t.Helper()
	store := authtest.NewStore()
	id := uuid.New()
	up := auth.SignUp{Principal: auth.Principal{ID: id, Kind: auth.KindUser, DisplayName: "Alice"},
		Identity: auth.Identity{Issuer: "https://idp.example.com", Subject: "1", UserID: id, Email: "alice@example.com", EmailVerified: true, LastSignInAt: now}}
	if err := store.SignUp(context.Background(), up); err != nil {
		t.Fatal(err)
	}
	grant := auth.OAuthGrant{ID: uuid.New(), PrincipalID: id, Client: claudeApp, RedirectURI: "http://127.0.0.1:53682/callback", Access: auth.OAuthRead,
		OrgIDs: []uuid.UUID{uuid.New()}, Resource: "https://cobranch.example.com/mcp", CreatedAt: now, LastUsedAt: now.Add(time.Minute)}
	store.AddOAuthGrant(grant)
	service := auth.NewService(store, nil, auth.Settings{})
	session := auth.Authentication{User: store.Users[id], Session: auth.Session{ID: uuid.New(), UserID: id}}
	app := auth.Authentication{User: store.Users[id], Credential: auth.Credential{ID: grant.ID, Kind: auth.CredentialOAuth, PrincipalID: id, OAuth: grant}}
	// The app's token writes, so only the rule that apps never manage their person's access refuses it.
	app.Credential.OAuth.Access = auth.OAuthWrite
	return service, store, session, app
}

func TestMyConnectedApps(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		viewer     func(session, app auth.Authentication) *auth.Authentication
		method     string
		path       func(grantID uuid.UUID) string
		wantStatus int
		wantCode   string
		check      func(t *testing.T, store *authtest.Store, body []byte)
	}{
		{name: "list as anonymous", method: "GET", path: fixedPath("/v1/me/connected-apps"), wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "list as Alice", viewer: sessionViewer, method: "GET", path: fixedPath("/v1/me/connected-apps"), wantStatus: 200,
			check: func(t *testing.T, _ *authtest.Store, body []byte) {
				got := decode[struct{ ConnectedApps []ConnectedApp }](t, body)
				if len(got.ConnectedApps) != 1 || got.ConnectedApps[0].App.Name != "Claude" || got.ConnectedApps[0].Access != ConnectedAppRead ||
					got.ConnectedApps[0].OrganizationIDs == nil || len(*got.ConnectedApps[0].OrganizationIDs) != 1 || got.ConnectedApps[0].LastUsedAt == nil ||
					got.ConnectedApps[0].Person != nil {
					t.Errorf("connected apps = %s", body)
				}
			}},
		{name: "end one", viewer: sessionViewer, method: "DELETE", path: connectedAppPath, wantStatus: 204,
			check: func(t *testing.T, store *authtest.Store, _ []byte) {
				if len(store.OAuthRows.Grants) != 0 {
					t.Errorf("%d grants left, want none", len(store.OAuthRows.Grants))
				}
			}},
		{name: "end one as the app", viewer: appViewer, method: "DELETE", path: connectedAppPath, wantStatus: 403, wantCode: "app.forbidden"},
		{name: "end one she never gave", viewer: sessionViewer, method: "DELETE", path: fixedPath("/v1/me/connected-apps/" + uuid.NewString()), wantStatus: 404,
			wantCode: "connected_app.not_found"},
		{name: "end one as anonymous", method: "DELETE", path: connectedAppPath, wantStatus: 401, wantCode: "auth.unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, store, session, app := connectedAlice(t)
			var viewer *auth.Authentication
			if tt.viewer != nil {
				viewer = tt.viewer(session, app)
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path(app.Credential.OAuth.ID), strings.NewReader(""))
			as(viewer, NewHandler("v1", service, emptyOrgs(t), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)).ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantCode != "" {
				checkBody(t, rec, "", tt.wantCode)
			}
			if tt.check != nil {
				tt.check(t, store, rec.Body.Bytes())
			}
		})
	}
}

func sessionViewer(session, _ auth.Authentication) *auth.Authentication { return &session }

func appViewer(_, app auth.Authentication) *auth.Authentication { return &app }

// connectedAppPath is the path of the grant the case starts with.
func connectedAppPath(grantID uuid.UUID) string { return "/v1/me/connected-apps/" + grantID.String() }

func TestOrganizationConnectedApps(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	person := f.max.User.Principal
	person.Username = "max"
	f.store.Apps = map[uuid.UUID][]orgs.ConnectedApp{f.acme.ID: {{
		Grant:  auth.OAuthGrant{ID: uuid.New(), PrincipalID: f.max.User.ID, Client: claudeApp, Access: auth.OAuthWrite, CreatedAt: now},
		Person: person,
	}}}
	tests := []struct {
		name       string
		viewer     *auth.Authentication
		wantStatus int
		wantCode   string
	}{
		{name: "the Owner", viewer: &f.olivia, wantStatus: 200},
		{name: "a Member", viewer: &f.max, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "someone outside", viewer: &f.nia, wantStatus: 404, wantCode: "organization.not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.call(tt.viewer, "GET", "/v1/orgs/acme/connected-apps", "")
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantCode != "" {
				checkBody(t, rec, "", tt.wantCode)
				return
			}
			got := decode[struct{ ConnectedApps []ConnectedApp }](t, rec.Body.Bytes())
			if len(got.ConnectedApps) != 1 || got.ConnectedApps[0].Person == nil || got.ConnectedApps[0].Person.DisplayName != "Max" ||
				orEmpty(got.ConnectedApps[0].Person.Username) != "max" || got.ConnectedApps[0].Access != ConnectedAppWrite ||
				got.ConnectedApps[0].OrganizationIDs != nil || rec.Header().Get("ETag") == "" {
				t.Errorf("connected apps = %s", rec.Body)
			}
		})
	}
}

// TestAppBesideTheActor checks that the activity and an issue's events show the app their actor acted through, and
// none for an actor who acted without one.
func TestAppBesideTheActor(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		app  auth.OAuthClient
		want *App
	}{
		{name: "through Claude", app: claudeApp, want: &App{Id: claudeApp.ID, Name: "Claude"}},
		{name: "without an app"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := activity(code.Activity{ID: uuid.New(), At: now, Kind: code.ActivityCreated, Actor: code.Actor{ID: uuid.New(), DisplayName: "Alice", Kind: "user", App: tt.app}})
			e := issueEvent(issues.Event{ID: uuid.New(), Kind: "issue.created", At: now, App: tt.app})
			for what, got := range map[string]*App{"the activity": a.App, "the issue's event": e.App} {
				if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
					t.Errorf("%s shows app %+v, want %+v", what, got, tt.want)
				}
			}
		})
	}
}

// TestConnectedAppAccess shows every access a person may give an app as one of the contract's values.
func TestConnectedAppAccess(t *testing.T) {
	t.Parallel()
	tests := []struct {
		access auth.OAuthAccess
		want   ConnectedAppAccess
	}{
		{auth.OAuthRead, ConnectedAppRead},
		{auth.OAuthWrite, ConnectedAppWrite},
		{auth.OAuthAdminister, ConnectedAppAdminister},
	}
	for _, tt := range tests {
		t.Run(string(tt.access), func(t *testing.T) {
			got := connectedApp(auth.OAuthGrant{Access: tt.access}).Access
			if got != tt.want || !got.Valid() {
				t.Errorf("connectedApp(%s).Access = %q (valid %t), want %q", tt.access, got, got.Valid(), tt.want)
			}
		})
	}
}
