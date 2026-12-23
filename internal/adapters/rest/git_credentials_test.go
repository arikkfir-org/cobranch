package rest

import (
	"cmp"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// gitCredentials is a repos.GitCredentials that makes each Git credential it is asked for, and refuses with err when
// set.
type gitCredentials struct {
	asked []auth.GitAccess
	err   error
}

func (g *gitCredentials) IssueGitCredential(_ context.Context, a auth.Authentication, orgID, repoID uuid.UUID, access auth.GitAccess) (auth.GitCredential,
	string, error) {
	if g.err != nil {
		return auth.GitCredential{}, "", g.err
	}
	g.asked = append(g.asked, access)
	return auth.GitCredential{GitGrant: auth.GitGrant{ID: uuid.New(), OrgID: orgID, RepoID: repoID, Access: access, ExpiresAt: now.Add(auth.GitCredentialLifetime)},
		PrincipalID: a.User.ID}, auth.NewSecret(auth.PrefixGitCredential), nil
}

func TestCreateGitCredentialAPI(t *testing.T) {
	t.Parallel()
	gitURL, err := url.Parse("https://git.example.com/git")
	if err != nil {
		t.Fatal(err)
	}
	readingApp := func(f *orgFixture) *auth.Authentication { return signedInApp(f.olivia, auth.OAuthRead) }
	// Every case asks for website's Git credential, but where it names another path.
	tests := []struct {
		name       string
		viewer     func(f *orgFixture) *auth.Authentication
		path       string
		body       string
		refuse     error
		noGitURL   bool
		wantStatus int
		wantCode   string
		wantAccess auth.GitAccess
	}{
		{name: "to read, by default", viewer: olivia, body: `{}`, wantStatus: 201, wantAccess: auth.GitRead},
		{name: "to write, by an old slug of the organization's", viewer: olivia, path: "/v1/orgs/acme-corp/repos/website/git-credentials", body: `{"access":"write"}`,
			wantStatus: 201, wantAccess: auth.GitWrite},
		{name: "to read, as an app that only reads", viewer: readingApp, body: `{"access":"read"}`, wantStatus: 201, wantAccess: auth.GitRead},
		{name: "to write, as an app that only reads", viewer: readingApp, body: `{"access":"write"}`, wantStatus: 403, wantCode: "app.read_only"},
		{name: "an access that isn't one", viewer: olivia, body: `{"access":"admin"}`, wantStatus: 400, wantCode: "git_credential.access_invalid"},
		{name: "a repository the caller can't see", viewer: nia, body: `{}`, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "a repository that isn't there", viewer: olivia, path: "/v1/orgs/acme/repos/nothing/git-credentials", body: `{}`, wantStatus: 404,
			wantCode: "repository.not_found"},
		{name: "a caller past the limit", viewer: olivia, body: `{}`, refuse: auth.ErrGitCredentialLimit, wantStatus: 429, wantCode: "git_credential.limited"},
		{name: "a credential that makes none", viewer: olivia, body: `{}`, refuse: auth.ErrForbidden, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an installation without a Git server", viewer: olivia, body: `{}`, noGitURL: true, wantStatus: 503, wantCode: "git.unavailable"},
		{name: "nobody", viewer: func(*orgFixture) *auth.Authentication { return nil }, body: `{}`, wantStatus: 401, wantCode: "auth.unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture(t)
			g := &gitCredentials{err: tt.refuse}
			f.repos.WithGitCredentials(g)
			viewer, path, u := tt.viewer(f), cmp.Or(tt.path, "/v1/orgs/acme/repos/website/git-credentials"), gitURL
			if tt.noGitURL {
				u = nil
			}
			rec := postGitCredential(f, viewer, u, path, tt.body)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantCode != "" {
				checkBody(t, rec, "", tt.wantCode)
				return
			}
			checkGitCredential(t, rec, viewer)
			if len(g.asked) != 1 || g.asked[0] != tt.wantAccess {
				t.Errorf("asked for %v, want one credential to %s", g.asked, tt.wantAccess)
			}
		})
	}
}

// checkGitCredential fails t unless rec answers viewer a Git credential for website's Git URL, never to be cached.
func checkGitCredential(t *testing.T, rec *httptest.ResponseRecorder, viewer *auth.Authentication) {
	t.Helper()
	got := decode[GitCredential](t, rec.Body.Bytes())
	if got.Url != "https://git.example.com/git/acme/website.git" || got.Username != viewer.User.ID.String() || !auth.ValidSecret(auth.PrefixGitCredential, got.Password) ||
		!got.ExpiresAt.Equal(now.Add(auth.GitCredentialLifetime)) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("answer = %s, Cache-Control %q; want the credential for website's Git URL, never cached", rec.Body, rec.Header().Get("Cache-Control"))
	}
}

// postGitCredential posts body to path as viewer, to f's REST API on an installation whose Git server is at gitURL.
func postGitCredential(f *orgFixture, viewer *auth.Authentication, gitURL *url.URL, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	as(viewer, NewHandler("v1", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview,
		WithGitURL(gitURL))).ServeHTTP(rec, req)
	return rec
}

func TestGitUsername(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	tests := []struct {
		name string
		v    auth.User
		want string
	}{
		{name: "a person with a username", v: auth.User{Principal: auth.Principal{ID: id, Username: "olivia"}}, want: "olivia"},
		{name: "an API key, which has none", v: auth.User{Principal: auth.Principal{ID: id, Kind: auth.KindAPIKey}}, want: id.String()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := gitUsername(tt.v); got != tt.want {
				t.Errorf("gitUsername() = %q, want %q", got, tt.want)
			}
		})
	}
}
