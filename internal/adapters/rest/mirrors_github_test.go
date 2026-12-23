package rest

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
)

// withGitHub adds withMirror's mirror to the fixture and has its mirrors reach a GitHub in memory as the
// installation's App, on which octocat installed it, as installation 7, on acme/site, which it administers and numbers
// 1001, and gave code-1; and answers that GitHub.
func withGitHub(f *orgFixture) *mirrorstest.GitHub {
	withMirror(f)
	f.mirrorStore.App = mirrorstest.SealedApp("Iv23liTest", "client-secret")
	github := mirrorstest.NewGitHub("code-1", "octocat", "acme", "site", 7, 1001)
	f.mirrors.WithGitHub(f.mirrorStore, authtest.Sealer{}, github)
	return github
}

// connectionPath is where the fixture's repository says how it would mirror to remote, carrying state.
func connectionPath(remote string) func(*orgFixture) string {
	return fixed("/v1/orgs/acme/repos/website/mirror-connection?" + url.Values{"url": {remote}, "state": {"settings"}}.Encode())
}

// TestMirrorsAPIConnect says how a repository would mirror to remotes, GitHub's among them.
func TestMirrorsAPIConnect(t *testing.T) {
	t.Parallel()
	authorize := "https://github.com/login/oauth/authorize?" + url.Values{"client_id": {"Iv23liTest"}, "state": {"settings"}}.Encode()
	wantConnection := func(want MirrorConnection) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, _ *orgFixture, body []byte) {
			t.Helper()
			got := decode[MirrorConnection](t, body)
			if got.Host != want.Host || got.Installed != want.Installed || orEmpty(got.Repository) != orEmpty(want.Repository) ||
				orEmpty(got.ConnectURL) != orEmpty(want.ConnectURL) {
				t.Errorf("connection = %s, want %+v", body, want)
			}
		}
	}
	before := func(f *orgFixture) { withGitHub(f) }
	runOrgCases(t, []orgCase{
		{name: "a GitHub repository the App is installed on", viewer: olivia, before: before, method: "GET", path: connectionPath("https://github.com/acme/site"),
			wantStatus: 200, check: wantConnection(MirrorConnection{Host: MirrorConnectionHostGitHub, Installed: true, Repository: optional("acme/site"),
				ConnectURL: optional(authorize)})},
		{name: "a GitHub repository the App isn't installed on", viewer: olivia, before: before, method: "GET", path: connectionPath("https://github.com/acme/docs"),
			wantStatus: 200, check: wantConnection(MirrorConnection{Host: MirrorConnectionHostGitHub, Repository: optional("acme/docs"),
				ConnectURL: optional("https://github.com/apps/cobranch-test/installations/new?state=settings")})},
		{name: "another host's remote", viewer: olivia, before: before, method: "GET", path: connectionPath("https://code.example.com/w.git"),
			wantStatus: 200, check: wantConnection(MirrorConnection{Host: MirrorConnectionHostGit})},
		{name: "a GitHub repository while the installation has no App", viewer: olivia, before: withMirror, method: "GET",
			path: connectionPath("https://github.com/acme/site"), wantStatus: 200, check: wantConnection(MirrorConnection{Host: MirrorConnectionHostGit})},
		{name: "a remote that is none", viewer: olivia, before: before, method: "GET", path: connectionPath("http://github.com/acme/site"),
			wantStatus: 400, wantCode: "mirror.url_invalid"},
		{name: "as a Reader", viewer: maxim, before: before, method: "GET", path: connectionPath("https://github.com/acme/site"),
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "from outside", viewer: nia, before: before, method: "GET", path: connectionPath("https://github.com/acme/site"),
			wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// TestMirrorsAPIConnectTag answers a connection the caller holds with 304.
func TestMirrorsAPIConnectTag(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	withGitHub(f)
	path := connectionPath("https://github.com/acme/site")(f)
	read := f.callWith(olivia(f), "GET", path, "", nil)
	etag := read.Header().Get("ETag")
	if read.Code != http.StatusOK || etag == "" {
		t.Fatalf("status = %d, ETag %q", read.Code, etag)
	}
	if again := f.callWith(olivia(f), "GET", path, "", http.Header{"If-None-Match": {etag}}); again.Code != http.StatusNotModified || again.Header().Get("ETag") != etag {
		t.Errorf("status = %d, ETag %q, want 304 with %s", again.Code, again.Header().Get("ETag"), etag)
	}
}

// TestMirrorsAPIAddOnGitHub adds mirrors on GitHub repositories, with the code GitHub sent their adder back with.
func TestMirrorsAPIAddOnGitHub(t *testing.T) {
	t.Parallel()
	onSite := `{"host":"github","url":"https://github.com/acme/site","githubCode":"code-1"}`
	before := func(f *orgFixture) { withGitHub(f) }
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, before: before, method: "POST", path: fixed(mirrorsPath), body: onSite, wantStatus: 201,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[Mirror](t, body)
				if got.Host != MirrorHostGitHub || got.Url != "https://github.com/acme/site.git" || got.Username != mirrors.GitHubUsername || got.SecretID != nil ||
					!got.CredentialGranted || got.Visibility != MirrorVisibilityPrivate {
					t.Errorf("created %s", body)
				}
			}},
		{name: "add one without a code", viewer: olivia, before: before, method: "POST", path: fixed(mirrorsPath),
			body: `{"host":"github","url":"https://github.com/acme/site"}`, wantStatus: 403, wantCode: "mirror.github_unauthorized"},
		{name: "add one with a secret", viewer: olivia, before: before, method: "POST", path: fixed(mirrorsPath),
			body:       `{"host":"github","url":"https://github.com/acme/site","githubCode":"code-1","secretID":"` + mirrorToken.String() + `"}`,
			wantStatus: 400, wantCode: "mirror.github_credential"},
		{name: "add one by an account that only writes there", viewer: olivia, method: "POST", path: fixed(mirrorsPath), body: onSite,
			before: func(f *orgFixture) { withGitHub(f).Permissions["acme/site"]["octocat"] = "write" }, wantStatus: 403, wantCode: "mirror.github_not_admin"},
		{name: "add one where the App isn't installed", viewer: olivia, before: before, method: "POST", path: fixed(mirrorsPath),
			body: `{"host":"github","url":"https://github.com/acme/docs","githubCode":"code-1"}`, wantStatus: 400, wantCode: "mirror.github_not_installed"},
		{name: "add one through another organization's installation", viewer: olivia, method: "POST", path: fixed(mirrorsPath), body: onSite,
			before: func(f *orgFixture) {
				withGitHub(f)
				f.mirrorStore.Linked = map[int64]uuid.UUID{7: uuid.New()}
			}, wantStatus: 409, wantCode: "mirror.github_installation_taken"},
		{name: "add one on a GitHub repository another mirrors to", viewer: olivia, method: "POST", path: fixed(mirrorsPath), body: onSite,
			before: func(f *orgFixture) {
				withGitHub(f)
				f.mirrorStore.Add(mirrors.Mirror{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), Host: mirrors.HostGitHub, GitHubInstallationID: 7,
					GitHubRepositoryID: 1001})
			}, wantStatus: 409, wantCode: "mirror.github_repository_taken"},
		{name: "add one while the installation has no App", viewer: olivia, before: withMirror, method: "POST", path: fixed(mirrorsPath), body: onSite,
			wantStatus: 400, wantCode: "mirror.github_unavailable"},
		{name: "add one GitHub refuses the App for", viewer: olivia, method: "POST", path: fixed(mirrorsPath), body: onSite,
			before: func(f *orgFixture) {
				withGitHub(f).Fail = &mirrors.GitHubError{Message: "GitHub refused the installation's GitHub App."}
			}, wantStatus: 502, wantCode: "mirror.github_refused"},
		{name: "add one on a host that is none", viewer: olivia, before: before, method: "POST", path: fixed(mirrorsPath),
			body: `{"host":"gitlab","url":"https://github.com/acme/site"}`, wantStatus: 400},
	})
}

// TestMirrorsAPIChangeOnGitHub refuses to aim a GitHub mirror anew.
func TestMirrorsAPIChangeOnGitHub(t *testing.T) {
	t.Parallel()
	sitePath := "/v1/orgs/acme/repos/website/mirrors/00000000-0000-7000-8000-00000000aa03"
	before := func(f *orgFixture) {
		withGitHub(f)
		f.mirrorStore.Add(mirrors.Mirror{ID: uuid.MustParse("00000000-0000-7000-8000-00000000aa03"), OrgID: f.acme.ID, RepoID: f.website.ID, PrincipalID: uuid.New(),
			URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub, Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate,
			OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive, Sync: mirrors.SyncInSync, Protection: mirrors.ProtectionUnverified,
			GitHubInstallationID: 7, GitHubRepositoryID: 1001, Version: 2})
	}
	runOrgCases(t, []orgCase{
		{name: "pause it", viewer: olivia, before: before, method: "PATCH", path: fixed(sitePath), body: `{"state":"paused"}`, header: mergePatchAt(`"2"`),
			wantStatus: 200},
		{name: "aim it elsewhere", viewer: olivia, before: before, method: "PATCH", path: fixed(sitePath), body: `{"url":"https://github.com/acme/docs"}`,
			header: mergePatchAt(`"2"`), wantStatus: 400, wantCode: "mirror.github_fixed"},
	})
}
