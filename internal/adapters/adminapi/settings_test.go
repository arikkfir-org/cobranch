package adminapi

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// read GETs the settings as Ada and returns their ETag.
func (f *fixture) read(t *testing.T) string {
	t.Helper()
	rec := f.call(&f.ada, "GET", "/v1/settings", "")
	if rec.Code != 200 || rec.Header().Get("ETag") == "" {
		t.Fatalf("GET /v1/settings = %d with ETag %q: %s", rec.Code, rec.Header().Get("ETag"), rec.Body)
	}
	return rec.Header().Get("ETag")
}

func TestGetSettings(t *testing.T) {
	tests := []struct {
		name       string
		values     auth.Settings
		viewer     func(*fixture) *auth.Authentication
		noneMatch  func(etag string) string
		wantStatus int
		wantCode   string
		wantSignUp SignUpPolicy
		wantLocked []SettingsLocked
	}{
		{name: "the defaults", viewer: ada, wantStatus: 200, wantSignUp: "anyone", wantLocked: []SettingsLocked{}},
		{name: "locked by the values", values: auth.Settings{SignUp: auth.PolicyInvited}, viewer: ada, wantStatus: 200, wantSignUp: "invited",
			wantLocked: []SettingsLocked{SignUp}},
		{name: "unchanged since the caller's ETag", viewer: ada, noneMatch: func(e string) string { return e }, wantStatus: 304},
		{name: "unchanged, the ETag weak and among others", viewer: ada, noneMatch: func(e string) string { return `"x", W/` + e }, wantStatus: 304},
		{name: "changed since another ETag", viewer: ada, noneMatch: func(string) string { return `"x"` }, wantStatus: 200, wantSignUp: "anyone",
			wantLocked: []SettingsLocked{}},
		{name: "not without installation.manage", viewer: olivia, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "Anonymous", wantStatus: 401, wantCode: "auth.unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixtureWith(t, tt.values)
			header := map[string]string{}
			if tt.noneMatch != nil {
				header["If-None-Match"] = tt.noneMatch(f.read(t))
			}
			var viewer *auth.Authentication
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			rec := f.callWith(viewer, "GET", "/v1/settings", "", header)
			check(t, rec, tt.wantStatus, tt.wantCode)
			if rec.Header().Get("Cache-Control") != "private, no-cache" {
				t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
			}
			if tt.wantStatus != 200 {
				return
			}
			got := decode[Settings](t, rec.Body.Bytes())
			if got.SignUp != tt.wantSignUp || !got.SelfServe || !slices.Equal(got.Locked, tt.wantLocked) || got.SignUpDomains == nil ||
				got.PublicAccess != PublicAccessForbidden || rec.Header().Get("ETag") == "" {
				t.Errorf("settings = %+v with ETag %q", got, rec.Header().Get("ETag"))
			}
		})
	}
}

func TestChangeSettings(t *testing.T) {
	off := false
	tests := []struct {
		name       string
		values     auth.Settings
		viewer     func(*fixture) *auth.Authentication
		ifMatch    func(etag string) string
		body       string
		wantStatus int
		wantCode   string
		check      func(t *testing.T, f *fixture, got Settings)
	}{
		{name: "the policy and its domains", viewer: ada, ifMatch: same, body: `{"signUp":"domains","signUpDomains":["Example.com"]}`, wantStatus: 200,
			check: func(t *testing.T, f *fixture, got Settings) {
				if got.SignUp != "domains" || !slices.Equal(got.SignUpDomains, []string{"example.com"}) || !got.SelfServe ||
					got.UpdatedBy == nil || *got.UpdatedBy != f.ada.User.ID || f.store.Installation.Version != 2 {
					t.Errorf("settings = %+v, stored %+v", got, f.store.Installation)
				}
			}},
		{name: "self-serve off", viewer: ada, ifMatch: same, body: `{"selfServe":false}`, wantStatus: 200,
			check: func(t *testing.T, _ *fixture, got Settings) {
				if got.SelfServe || got.SignUp != "anyone" {
					t.Errorf("settings = %+v", got)
				}
			}},
		{name: "public access allowed", viewer: ada, ifMatch: same, body: `{"publicAccess":"allowed"}`, wantStatus: 200, check: allowsPublicAccess},
		{name: "not a public access policy", viewer: ada, ifMatch: same, body: `{"publicAccess":"sometimes"}`, wantStatus: 400, wantCode: "public_access.invalid"},
		{name: "no If-Match", viewer: ada, body: `{"selfServe":false}`, wantStatus: 428, wantCode: "precondition.required"},
		{name: "an old ETag", viewer: ada, ifMatch: func(string) string { return `"0123"` }, body: `{"selfServe":false}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a weak ETag", viewer: ada, ifMatch: func(e string) string { return "W/" + e }, body: `{"selfServe":false}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a setting the values lock", values: auth.Settings{SelfServe: &off}, viewer: ada, ifMatch: same, body: `{"selfServe":true}`, wantStatus: 409, wantCode: "setting.locked"},
		{name: "not a policy", viewer: ada, ifMatch: same, body: `{"signUp":"everyone"}`, wantStatus: 400, wantCode: "sign_up.invalid"},
		{name: "the domains policy without a domain", viewer: ada, ifMatch: same, body: `{"signUp":"domains"}`, wantStatus: 400, wantCode: "sign_up_domains.required"},
		{name: "a body that isn't JSON", viewer: ada, ifMatch: same, body: `selfServe=false`, wantStatus: 400, wantCode: "request.invalid"},
		{name: "not without installation.manage", viewer: olivia, ifMatch: same, body: `{"selfServe":false}`, wantStatus: 403, wantCode: "auth.forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixtureWith(t, tt.values)
			header := map[string]string{"Content-Type": "application/merge-patch+json"}
			if tt.ifMatch != nil {
				header["If-Match"] = tt.ifMatch(f.read(t))
			}
			rec := f.callWith(tt.viewer(f), "PATCH", "/v1/settings", tt.body, header)
			check(t, rec, tt.wantStatus, tt.wantCode)
			if tt.check == nil {
				if f.store.Installation.Version != 1 {
					t.Errorf("a refused change was written: %+v", f.store.Installation)
				}
				return
			}
			tt.check(t, f, decode[Settings](t, rec.Body.Bytes()))
			if now := f.read(t); rec.Header().Get("ETag") != now {
				t.Errorf("the change's ETag %s isn't the settings' %s", rec.Header().Get("ETag"), now)
			}
		})
	}
}

// allowsPublicAccess checks that the change allowed public access, and nothing else.
func allowsPublicAccess(t *testing.T, f *fixture, got Settings) {
	t.Helper()
	if got.PublicAccess != PublicAccessAllowed || f.store.Installation.PublicAccess != orgs.PublicAccessAllowed || !got.SelfServe || got.SignUp != "anyone" {
		t.Errorf("settings = %+v, stored %+v", got, f.store.Installation)
	}
}

// same is the ETag the caller read.
func same(etag string) string { return etag }

// check checks rec's status and, for a problem, its code.
func check(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d: %s", rec.Code, wantStatus, rec.Body)
	}
	if wantCode != "" {
		if p := decode[Problem](t, rec.Body.Bytes()); p.Code != wantCode {
			t.Errorf("problem = %+v, want code %s", p, wantCode)
		}
	}
}

// wantMirrorDefaults fails a test whose settings aren't a new installation's for mirrors.
func wantMirrorDefaults(t *testing.T, _ *fixture, body []byte) {
	t.Helper()
	if got := decode[Settings](t, body); got.Mirrors != MirrorsAllowed || len(got.MirrorHosts) != 0 || got.MirrorsPerRepository != 5 || got.GithubApp != nil {
		t.Errorf("settings = %+v, want mirrors allowed on any host, 5 a repository, and no App", got)
	}
}

// wantMirrorsForbidden fails a test whose settings don't forbid mirrors, admit github.com alone and keep 2 a repository.
func wantMirrorsForbidden(t *testing.T, _ *fixture, body []byte) {
	t.Helper()
	if got := decode[Settings](t, body); got.Mirrors != MirrorsForbidden || !slices.Equal(got.MirrorHosts, []string{"github.com"}) || got.MirrorsPerRepository != 2 {
		t.Errorf("settings = %+v", got)
	}
}

// wantGitHubAppWithoutKey fails a test whose settings don't show App 42 with its client ID, whose store holds no sealed key or client
// secret, or whose answer carries either.
func wantGitHubAppWithoutKey(t *testing.T, f *fixture, body []byte) {
	t.Helper()
	got := decode[Settings](t, body)
	stored := f.store.Installation.GitHubApp
	shown := got.GithubApp != nil && got.GithubApp.Id == 42 && got.GithubApp.Slug == "cobranch-mirrors" && got.GithubApp.ClientID != nil &&
		*got.GithubApp.ClientID == "Iv23liTest"
	sealed := stored != nil && len(stored.SealedKey) != 0 && len(stored.SealedClientSecret) != 0
	if !shown || !sealed || strings.Contains(string(body), "PRIVATE KEY") || strings.Contains(string(body), "client-secret") {
		t.Errorf("settings = %s, stored %+v, want the App without its key and client secret", body, stored)
	}
}

// wantNoGitHubApp fails a test whose store still holds a GitHub App.
func wantNoGitHubApp(t *testing.T, f *fixture, _ []byte) {
	t.Helper()
	if f.store.Installation.GitHubApp != nil {
		t.Errorf("the App is still stored: %+v", f.store.Installation.GitHubApp)
	}
}

func TestMirrorSettings(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	app, err := json.Marshal(map[string]any{"githubApp": map[string]any{"id": 42, "slug": "cobranch-mirrors", "clientID": "Iv23liTest", "clientSecret": "client-secret",
		"privateKey": privateKey}})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		viewer     func(*fixture) *auth.Authentication
		method     string
		path       string
		ifMatch    func(etag string) string
		body       string
		wantStatus int
		wantCode   string
		check      func(t *testing.T, f *fixture, body []byte)
	}{
		{name: "the defaults", viewer: ada, method: "GET", path: "/v1/settings", wantStatus: 200, check: wantMirrorDefaults},
		{name: "mirrors forbidden, their hosts and their number", viewer: ada, method: "PATCH", path: "/v1/settings", ifMatch: same,
			body: `{"mirrors":"forbidden","mirrorHosts":["GitHub.com"],"mirrorsPerRepository":2}`, wantStatus: 200, check: wantMirrorsForbidden},
		{name: "the GitHub App, its key never shown", viewer: ada, method: "PATCH", path: "/v1/settings", ifMatch: same, body: string(app), wantStatus: 200,
			check: wantGitHubAppWithoutKey},
		{name: "not a host", viewer: ada, method: "PATCH", path: "/v1/settings", ifMatch: same, body: `{"mirrorHosts":["https://github.com"]}`,
			wantStatus: 400, wantCode: "mirror_host.invalid"},
		{name: "an App without its key", viewer: ada, method: "PATCH", path: "/v1/settings", ifMatch: same, body: `{"githubApp":{"id":42,"slug":"cobranch","clientID":"Iv23liTest","clientSecret":"client-secret"}}`,
			wantStatus: 400, wantCode: "github_app.private_key_required"},
		{name: "an App without its client", viewer: ada, method: "PATCH", path: "/v1/settings", ifMatch: same, body: `{"githubApp":{"id":42,"slug":"cobranch"}}`,
			wantStatus: 400, wantCode: "github_app.client_id_invalid"},
		{name: "the App removed", viewer: ada, method: "DELETE", path: "/v1/settings/github-app", ifMatch: same, wantStatus: 204, check: wantNoGitHubApp},
		{name: "the App removed with no If-Match", viewer: ada, method: "DELETE", path: "/v1/settings/github-app", wantStatus: 428, wantCode: "precondition.required"},
		{name: "the App removed from an old ETag", viewer: ada, method: "DELETE", path: "/v1/settings/github-app", ifMatch: func(string) string { return `"0123"` },
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "the App removed without installation.manage", viewer: olivia, method: "DELETE", path: "/v1/settings/github-app", ifMatch: same,
			wantStatus: 403, wantCode: "auth.forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixtureWith(t, auth.Settings{})
			if tt.method == "DELETE" {
				f.store.Installation.GitHubApp = &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "cobranch"}, SealedKey: []byte("sealed")}
			}
			header := map[string]string{"Content-Type": "application/merge-patch+json"}
			if tt.ifMatch != nil {
				header["If-Match"] = tt.ifMatch(f.read(t))
			}
			rec := f.callWith(tt.viewer(f), tt.method, tt.path, tt.body, header)
			check(t, rec, tt.wantStatus, tt.wantCode)
			if tt.check == nil {
				return
			}
			tt.check(t, f, rec.Body.Bytes())
			if rec.Header().Get("ETag") != f.read(t) {
				t.Errorf("the answer's ETag %s isn't the settings'", rec.Header().Get("ETag"))
			}
		})
	}
}
