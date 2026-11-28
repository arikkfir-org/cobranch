package graphql

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
)

// withGitHub adds withMirror's mirror to the fixture and has its mirrors reach a GitHub in memory as the
// installation's App, on which octocat installed it, as installation 7, on acme/site, which it administers and numbers
// 1001, and gave code-1; and answers that GitHub.
func (f *orgFixture) withGitHub() *mirrorstest.GitHub {
	f.withMirror()
	f.mirrorStore.App = mirrorstest.SealedApp("Iv23liTest", "client-secret")
	github := mirrorstest.NewGitHub("code-1", "octocat", "acme", "site", 7, 1001)
	f.mirrors.WithGitHub(f.mirrorStore, authtest.Sealer{}, github)
	return github
}

// connecting reads how the fixture's repository website would mirror to remote, with GitHub.
func connecting(remote string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		f.withGitHub()
		return `{ organization(slug: "acme") { repository(slug: "website") { mirrorConnection(url: "` + remote + `", state: "settings") { host repository installed connectURL } } } }`
	}
}

// onGitHub is mirroring with GitHub, the input taking args.
func onGitHub(args string, change func(*orgFixture, *mirrorstest.GitHub)) func(*orgFixture) string {
	return func(f *orgFixture) string {
		github := f.withGitHub()
		if change != nil {
			change(f, github)
		}
		return `mutation { createMirror(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `", input: {` + args + `}) { url host username secretID credentialGranted } }`
	}
}

// TestMirrorsConnect says how a repository would mirror to remotes, GitHub's among them.
func TestMirrorsConnect(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a GitHub repository the App is installed on", viewer: olivia, document: connecting("https://github.com/acme/site"),
			want: []string{`"host":"GITHUB"`, `"repository":"acme/site"`, `"installed":true`,
				`"connectURL":"https://github.com/login/oauth/authorize?client_id=Iv23liTest`, `state=settings"`}},
		{name: "a GitHub repository the App isn't installed on", viewer: olivia, document: connecting("https://github.com/acme/docs"),
			want: []string{`"host":"GITHUB"`, `"installed":false`, `"connectURL":"https://github.com/apps/cobranch-test/installations/new?state=settings"`}},
		{name: "another host's remote", viewer: olivia, document: connecting("https://code.example.com/w.git"),
			want: []string{`"host":"GIT"`, `"repository":null`, `"installed":false`, `"connectURL":null`}},
		{name: "as a Reader", viewer: maxim, document: connecting("https://github.com/acme/site"), wantCode: forbidden},
		{name: "a remote that is none", viewer: olivia, document: connecting("http://github.com/acme/site"), wantCode: badUserInput, wantReason: "mirror.url_invalid"},
	})
}

// TestMirrorsAddOnGitHub adds mirrors on GitHub repositories, with the code GitHub sent their adder back with.
func TestMirrorsAddOnGitHub(t *testing.T) {
	onSite := `host: GITHUB, url: "https://github.com/acme/site", githubCode: "code-1"`
	runOrgCases(t, []orgCase{
		{name: "add one", viewer: olivia, document: onGitHub(onSite, nil),
			want: []string{`"url":"https://github.com/acme/site.git"`, `"host":"GITHUB"`, `"username":"x-access-token"`, `"secretID":null`, `"credentialGranted":true`}},
		{name: "add one without a code", viewer: olivia, document: onGitHub(`host: GITHUB, url: "https://github.com/acme/site"`, nil),
			wantCode: forbidden, wantReason: "mirror.github_unauthorized"},
		{name: "add one by an account that only writes there", viewer: olivia, document: onGitHub(onSite, func(_ *orgFixture, g *mirrorstest.GitHub) {
			g.Permissions["acme/site"]["octocat"] = "write"
		}), wantCode: forbidden, wantReason: "mirror.github_not_admin"},
		{name: "add one where the App isn't installed", viewer: olivia,
			document: onGitHub(`host: GITHUB, url: "https://github.com/acme/docs", githubCode: "code-1"`, nil), wantCode: badUserInput,
			wantReason: "mirror.github_not_installed"},
		{name: "add one through another organization's installation", viewer: olivia, document: onGitHub(onSite, func(f *orgFixture, _ *mirrorstest.GitHub) {
			f.mirrorStore.Linked = map[int64]uuid.UUID{7: uuid.New()}
		}), wantCode: conflict, wantReason: "mirror.github_installation_taken"},
		{name: "add one on a GitHub repository another mirrors to", viewer: olivia, document: onGitHub(onSite, func(f *orgFixture, _ *mirrorstest.GitHub) {
			f.mirrorStore.Add(mirrors.Mirror{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), Host: mirrors.HostGitHub, GitHubInstallationID: 7, GitHubRepositoryID: 1001})
		}), wantCode: conflict, wantReason: "mirror.github_repository_taken"},
		{name: "add one while the installation has no App", viewer: olivia, document: onGitHub(onSite, func(f *orgFixture, _ *mirrorstest.GitHub) {
			f.mirrorStore.App = nil
		}), wantCode: badUserInput, wantReason: "mirror.github_unavailable"},
		{name: "add one GitHub refuses the App for", viewer: olivia, document: onGitHub(onSite, func(_ *orgFixture, g *mirrorstest.GitHub) {
			g.Fail = &mirrors.GitHubError{Message: "GitHub refused the installation's GitHub App."}
		}), wantCode: unavailable, wantReason: "mirror.github_refused"},
		{name: "add one with a secret that is no ID", viewer: olivia, document: onGitHub(onSite+`, secretID: "npm"`, nil),
			wantCode: badUserInput, wantReason: "mirror.secret_invalid"},
		{name: "add one on any Git host without a secret", viewer: olivia, document: onGitHub(`url: "https://code.example.com/w.git"`, nil),
			wantCode: badUserInput, wantReason: "mirror.secret_required"},
	})
}
