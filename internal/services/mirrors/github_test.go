package mirrors_test

import (
	"errors"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
)

// The GitHub every GitHub test starts with: octocat installed the App, as installation 7, on acme/site, which it
// administers and numbers 1001, and gave code-1.
const (
	gitHubCode         = "code-1"
	gitHubInstallation = 7
	gitHubRepository   = 1001
)

// withGitHub has the fixture's service reach a GitHub in memory as the installation's App, and answers that GitHub.
func withGitHub(f *fixture) *mirrorstest.GitHub {
	f.store.App = mirrorstest.SealedApp("Iv23liTest", "client-secret")
	github := mirrorstest.NewGitHub(gitHubCode, "octocat", "acme", "site", gitHubInstallation, gitHubRepository)
	f.service.WithGitHub(f.store, authtest.Sealer{}, github)
	return github
}

func TestGitHubRemote(t *testing.T) {
	for _, tt := range []struct {
		remote      string
		owner, name string
		ok          bool
	}{
		{remote: "https://github.com/acme/site.git", owner: "acme", name: "site", ok: true},
		{remote: "https://github.com/acme/site", owner: "acme", name: "site", ok: true},
		{remote: "ssh://github.com/acme/site.git", owner: "acme", name: "site", ok: true},
		{remote: "https://github.com:443/acme/my.site", owner: "acme", name: "my.site", ok: true},
		{remote: "https://github.com/acme/site/tree/main"},
		{remote: "https://github.com/acme"},
		{remote: "https://github.com/acme/.."},
		{remote: "https://github.com/-acme/site"},
		{remote: "https://github.com:8443/acme/site"},
		{remote: "https://gist.github.com/acme/site"},
		{remote: "https://git.example.com/acme/site.git"},
		{remote: "http://github.com/acme/site"},
	} {
		t.Run(tt.remote, func(t *testing.T) {
			owner, name, ok := mirrors.GitHubRemote(tt.remote)
			if owner != tt.owner || name != tt.name || ok != tt.ok {
				t.Errorf("GitHubRemote() = %q, %q, %v; want %q, %q, %v", owner, name, ok, tt.owner, tt.name, tt.ok)
			}
		})
	}
}

// The pages of GitHub's that authorize the App and install it, sending the person back with state "back".
var (
	authorize = "https://github.com/login/oauth/authorize?" + url.Values{"client_id": {"Iv23liTest"}, "state": {"back"}}.Encode()
	install   = "https://github.com/apps/cobranch-test/installations/new?state=back"
)

func TestHostLimits(t *testing.T) {
	for _, tt := range []struct {
		host mirrors.Host
		want mirrors.Limits
	}{
		{host: mirrors.HostGit},
		{host: mirrors.HostGitHub, want: mirrors.Limits{MaxFileBytes: 100 << 20, MaxPushBytes: 2 << 30}},
	} {
		if got := tt.host.Limits(); got != tt.want {
			t.Errorf("%s's Limits() = %+v, want %+v", tt.host, got, tt.want)
		}
	}
}

func TestConnectMirror(t *testing.T) {
	for _, tt := range []struct {
		name    string
		viewer  func(*fixture) mirrors.Viewer
		url     string
		state   string
		before  func(*fixture, *mirrorstest.GitHub)
		want    mirrors.Connection
		wantErr error
	}{
		{name: "a GitHub repository the App is installed on is authorized", url: "https://github.com/acme/site", state: "back",
			want: mirrors.Connection{Host: mirrors.HostGitHub, Repository: "acme/site", Installed: true, ConnectURL: authorize}},
		{name: "one over SSH", url: "git@github.com:acme/site.git", state: "back",
			want: mirrors.Connection{Host: mirrors.HostGitHub, Repository: "acme/site", Installed: true, ConnectURL: authorize}},
		{name: "a GitHub repository the App isn't installed on installs it", url: "https://github.com/acme/docs", state: "back",
			want: mirrors.Connection{Host: mirrors.HostGitHub, Repository: "acme/docs", ConnectURL: install}},
		{name: "without a state", url: "https://github.com/acme/docs",
			want: mirrors.Connection{Host: mirrors.HostGitHub, Repository: "acme/docs", ConnectURL: "https://github.com/apps/cobranch-test/installations/new"}},
		{name: "another host's remote", url: "https://git.example.com/acme/site.git", want: mirrors.Connection{Host: mirrors.HostGit}},
		{name: "a GitHub repository while the installation has no App", url: "https://github.com/acme/site",
			before: func(f *fixture, _ *mirrorstest.GitHub) { f.store.App = nil }, want: mirrors.Connection{Host: mirrors.HostGit}},
		{name: "a GitHub repository while the App has no OAuth client", url: "https://github.com/acme/site",
			before: func(f *fixture, _ *mirrorstest.GitHub) {
				f.store.App.ClientID, f.store.App.SealedClientSecret = "", nil
			},
			want: mirrors.Connection{Host: mirrors.HostGit}},
		{name: "one who only manages mirrors connects one", viewer: func(f *fixture) mirrors.Viewer { return f.rita }, url: "https://github.com/acme/site",
			state: "back", want: mirrors.Connection{Host: mirrors.HostGitHub, Repository: "acme/site", Installed: true, ConnectURL: authorize}},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, url: "https://github.com/acme/site", wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, url: "https://github.com/acme/site",
			wantErr: mirrors.ErrNotFound},
		{name: "with a state too long", url: "https://github.com/acme/site", state: string(make([]byte, mirrors.MaxStateLength+1)),
			wantErr: refused("mirror.state_too_long")},
		{name: "with a remote that is none", url: "http://github.com/acme/site", wantErr: refused("mirror.url_invalid")},
		{name: "while the installation forbids mirrors", url: "https://github.com/acme/site",
			before: func(f *fixture, _ *mirrorstest.GitHub) { f.store.Allowed = mirrors.Policy{Forbidden: true} }, wantErr: mirrors.ErrForbidden},
		{name: "on a host the installation doesn't allow", url: "https://github.com/acme/site",
			before: func(f *fixture, _ *mirrorstest.GitHub) {
				f.store.Allowed = mirrors.Policy{Hosts: []string{"git.example.com"}}
			},
			wantErr: mirrors.ErrHostRefused},
		{name: "while GitHub is down", url: "https://github.com/acme/site",
			before: func(_ *fixture, g *mirrorstest.GitHub) { g.Fail = errors.New("GitHub is down") }, wantErr: errAny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			github := withGitHub(f)
			if tt.before != nil {
				tt.before(f, github)
			}
			viewer := f.olivia
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			got, err := f.service.Connect(t.Context(), viewer, f.acme, f.website, tt.url, tt.state)
			assertGitHubErr(t, err, tt.wantErr)
			if got != tt.want {
				t.Errorf("Connect() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// errAny stands for any error that is none of the service's refusals in a case's want.
var errAny = errors.New("any error")

// assertGitHubErr is assertErr, where errAny wants an error, whichever.
func assertGitHubErr(t *testing.T, err, want error) {
	t.Helper()
	if want == errAny {
		if err == nil {
			t.Fatal("got no error")
		}
		return
	}
	assertErr(t, err, want)
}

// onSite is the input of a mirror on acme/site, with the code octocat gave.
func onSite(*fixture) mirrors.Input {
	return mirrors.Input{Host: mirrors.HostGitHub, URL: "https://github.com/acme/site", GitHubCode: gitHubCode}
}

// onSiteBut is onSite's input, changed.
func onSiteBut(change func(*fixture, *mirrors.Input)) func(*fixture) mirrors.Input {
	return func(f *fixture) mirrors.Input {
		in := onSite(f)
		change(f, &in)
		return in
	}
}

// publicSite makes acme/site public on GitHub.
func publicSite(_ *fixture, g *mirrorstest.GitHub) {
	g.Repositories["acme/site"] = public(g.Repositories["acme/site"])
}

// gitHubCreateCase is a mirror TestCreateMirrorOnGitHub adds by viewer, Olivia unless it says, from in, once before has
// changed the fixture and its GitHub.
type gitHubCreateCase struct {
	name           string
	viewer         func(*fixture) mirrors.Viewer
	in             func(*fixture) mirrors.Input
	before         func(*fixture, *mirrorstest.GitHub)
	wantVisibility mirrors.Visibility
	wantErr        error
}

// gitHubAddedCases are the mirrors on GitHub that who may add, and whether they publish.
func gitHubAddedCases() []gitHubCreateCase {
	return []gitHubCreateCase{
		{name: "an Owner adds one on a private repository they administer", in: onSite, wantVisibility: mirrors.VisibilityPrivate},
		{name: "a Maintainer adds one on a public repository, which publishes", viewer: func(f *fixture) mirrors.Viewer { return f.max }, in: onSite,
			before: publicSite, wantVisibility: mirrors.VisibilityPublic},
		{name: "one who only manages mirrors adds a private one", viewer: func(f *fixture) mirrors.Viewer { return f.rita }, in: onSite,
			wantVisibility: mirrors.VisibilityPrivate},
		{name: "one who only manages mirrors may not publish through a public one", viewer: func(f *fixture) mirrors.Viewer { return f.rita }, in: onSite,
			before: publicSite, wantErr: auth.ErrForbidden},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, in: onSite, wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, in: onSite, wantErr: mirrors.ErrNotFound},
	}
}

// gitHubRefusedCases are the mirrors on GitHub that GitHub, the installation or their input refuse.
func gitHubRefusedCases() []gitHubCreateCase {
	return []gitHubCreateCase{
		{name: "without a code", in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.GitHubCode = "" }), wantErr: mirrors.ErrGitHubUnauthorized},
		{name: "with a code GitHub didn't give", in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.GitHubCode = "code-2" }),
			wantErr: mirrors.ErrGitHubUnauthorized},
		{name: "by an account that only writes to the repository", in: onSite,
			before: func(_ *fixture, g *mirrorstest.GitHub) { g.Permissions["acme/site"]["octocat"] = "write" }, wantErr: mirrors.ErrGitHubNotAdmin},
		{name: "on a repository the App isn't installed on", in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.URL = "https://github.com/acme/docs" }),
			wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "through an installation another organization linked", in: onSite,
			before: func(f *fixture, _ *mirrorstest.GitHub) {
				f.store.Linked = map[int64]uuid.UUID{gitHubInstallation: uuid.New()}
			},
			wantErr: mirrors.ErrGitHubInstallationTaken},
		{name: "on a repository another mirror is on", in: onSite,
			before: func(f *fixture, _ *mirrorstest.GitHub) {
				f.store.Add(mirrors.Mirror{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub,
					GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository})
			}, wantErr: mirrors.ErrGitHubRepositoryTaken},
		{name: "with a secret", in: onSiteBut(func(f *fixture, in *mirrors.Input) { in.SecretID = f.token }), wantErr: refused("mirror.github_credential")},
		{name: "as private, on a public repository", before: publicSite,
			in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.Visibility = mirrors.VisibilityPrivate }), wantErr: refused("mirror.github_public")},
		{name: "as private, on a public repository, by one who only manages mirrors", viewer: func(f *fixture) mirrors.Viewer { return f.rita },
			before: publicSite, in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.Visibility = mirrors.VisibilityPrivate }),
			wantErr: refused("mirror.github_public")},
		{name: "on another host", in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.URL = "https://git.example.com/acme/site.git" }),
			wantErr: refused("mirror.github_url_invalid")},
		{name: "on a host that is none", in: onSiteBut(func(_ *fixture, in *mirrors.Input) { in.Host = "gitlab" }), wantErr: refused("mirror.host_invalid")},
		{name: "while the installation has no App", in: onSite, before: func(f *fixture, _ *mirrorstest.GitHub) { f.store.App = nil },
			wantErr: mirrors.ErrNoGitHubApp},
		{name: "while the installation forbids mirrors", in: onSite,
			before: func(f *fixture, _ *mirrorstest.GitHub) { f.store.Allowed = mirrors.Policy{Forbidden: true} }, wantErr: mirrors.ErrForbidden},
		{name: "on a host the installation doesn't allow", in: onSite,
			before: func(f *fixture, _ *mirrorstest.GitHub) {
				f.store.Allowed = mirrors.Policy{Hosts: []string{"git.example.com"}}
			},
			wantErr: mirrors.ErrHostRefused},
		{name: "while GitHub is down", in: onSite, before: func(_ *fixture, g *mirrorstest.GitHub) { g.Fail = errors.New("GitHub is down") },
			wantErr: errAny},
	}
}

func TestCreateMirrorOnGitHub(t *testing.T) {
	for _, tt := range append(gitHubAddedCases(), gitHubRefusedCases()...) {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			github := withGitHub(f)
			if tt.before != nil {
				tt.before(f, github)
			}
			viewer := f.olivia
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			mirrorsBefore := len(f.store.Mirrors)
			got, err := f.service.Create(t.Context(), viewer, f.acme, f.website, tt.in(f))
			assertGitHubErr(t, err, tt.wantErr)
			if tt.wantErr == nil {
				assertOnGitHub(t, f, viewer, got, tt.wantVisibility)
			} else if len(f.store.Mirrors) != mirrorsBefore || len(f.store.Events) != 0 {
				t.Errorf("a refused mirror left %d mirrors and events %v", len(f.store.Mirrors), f.store.Events)
			}
		})
	}
}

// assertOnGitHub checks that viewer added got on acme/site through the installation, which it linked to Acme, with
// its credential granted, and visibility: a public one started a publication check of website, which it waits for.
func assertOnGitHub(t *testing.T, f *fixture, viewer mirrors.Viewer, got mirrors.Mirror, visibility mirrors.Visibility) {
	t.Helper()
	public := visibility == mirrors.VisibilityPublic
	if started := len(f.checks.Checks) == 1 && f.checks.Checks[0].RepoID == f.website; started != public || got.PublicationCleared == public {
		t.Errorf("Create() of a %s mirror cleared it %v with checks %+v, want a check started and the mirror waiting for it %v", visibility,
			got.PublicationCleared, f.checks.Checks, public)
	}
	want := mirrors.Mirror{URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub, Username: mirrors.GitHubUsername, Visibility: visibility,
		OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive, Sync: mirrors.SyncPending, GitHubInstallationID: gitHubInstallation,
		GitHubRepositoryID: gitHubRepository, CredentialGranted: true}
	if got.URL != want.URL || got.Host != want.Host || got.Username != want.Username || got.Visibility != want.Visibility || got.State != want.State ||
		got.Sync != want.Sync || got.GitHubInstallationID != want.GitHubInstallationID || got.GitHubRepositoryID != want.GitHubRepositoryID ||
		got.SecretID != uuid.Nil || !got.CredentialGranted || got.CreatedBy != viewer.ID {
		t.Errorf("Create() = %+v, want %+v", got, want)
	}
	if f.store.Linked[gitHubInstallation] != f.acme {
		t.Errorf("the installation is linked to %v, want Acme", f.store.Linked[gitHubInstallation])
	}
	if read, err := f.service.Get(t.Context(), f.gwen, f.acme, f.website, got.ID); err != nil || !read.CredentialGranted {
		t.Errorf("Get() = %+v, %v, want its credential granted", read, err)
	}
}

func public(r mirrors.GitHubRepository) mirrors.GitHubRepository {
	r.Private = false
	return r
}

func TestChangeMirrorOnGitHub(t *testing.T) {
	for _, tt := range []struct {
		name    string
		patch   func(*fixture) mirrors.Patch
		wantErr error
	}{
		{name: "pause it", patch: func(*fixture) mirrors.Patch { return mirrors.Patch{State: ptr(mirrors.StatePaused)} }},
		{name: "have it pause on drift", patch: func(*fixture) mirrors.Patch { return mirrors.Patch{OnDrift: ptr(mirrors.OnDriftPause)} }},
		{name: "aim it at another remote", patch: func(*fixture) mirrors.Patch { return mirrors.Patch{URL: ptr("https://github.com/acme/docs")} },
			wantErr: mirrors.ErrGitHubFixed},
		{name: "give it a secret", patch: func(f *fixture) mirrors.Patch { return mirrors.Patch{SecretID: ptr(f.token)} }, wantErr: mirrors.ErrGitHubFixed},
		{name: "have it sign in as another", patch: func(*fixture) mirrors.Patch { return mirrors.Patch{Username: ptr("octocat")} },
			wantErr: mirrors.ErrGitHubFixed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			withGitHub(f)
			site := mirrors.Mirror{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, PrincipalID: uuid.New(), URL: "https://github.com/acme/site.git",
				Host: mirrors.HostGitHub, Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair,
				State: mirrors.StateActive, Sync: mirrors.SyncInSync, GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository, Version: 2}
			f.store.Add(site)
			got, err := f.service.Change(t.Context(), f.olivia, f.acme, f.website, site.ID, mirrors.AnyVersion, tt.patch(f))
			assertErr(t, err, tt.wantErr)
			if err == nil && (got.URL != site.URL || got.GitHubRepositoryID != gitHubRepository || !got.CredentialGranted) {
				t.Errorf("Change() = %+v, want it on acme/site still, its credential granted", got)
			}
		})
	}
}

// errorOf is the error of a call whose mirror a test doesn't look at.
func errorOf(_ mirrors.Mirror, err error) error { return err }

// TestDeleteMirrorOnGitHub deletes GitHub mirrors, which turn deleting for the worker to let their repositories go, and
// syncs and changes no more.
func TestDeleteMirrorOnGitHub(t *testing.T) {
	for _, tt := range []struct {
		name string
		// state is the mirror's before act; wantState after, empty for a mirror gone.
		state     mirrors.State
		act       func(*fixture, mirrors.Mirror) error
		wantErr   error
		wantState mirrors.State
	}{
		{name: "deleting it turns it deleting", state: mirrors.StateActive, wantState: mirrors.StateDeleting,
			act: func(f *fixture, m mirrors.Mirror) error {
				return f.service.Delete(t.Context(), f.max, f.acme, f.website, m.ID, m.Version)
			}},
		{name: "a paused one too", state: mirrors.StatePaused, wantState: mirrors.StateDeleting,
			act: func(f *fixture, m mirrors.Mirror) error {
				return f.service.Delete(t.Context(), f.olivia, f.acme, f.website, m.ID, mirrors.AnyVersion)
			}},
		{name: "from a version it no longer is", state: mirrors.StateActive, wantErr: mirrors.ErrChanged, wantState: mirrors.StateActive,
			act: func(f *fixture, m mirrors.Mirror) error {
				return f.service.Delete(t.Context(), f.max, f.acme, f.website, m.ID, m.Version-1)
			}},
		{name: "deleting one being deleted does nothing more", state: mirrors.StateDeleting, wantState: mirrors.StateDeleting,
			act: func(f *fixture, m mirrors.Mirror) error {
				return f.service.Delete(t.Context(), f.max, f.acme, f.website, m.ID, m.Version-1)
			}},
		{name: "one being deleted changes no more", state: mirrors.StateDeleting, wantErr: mirrors.ErrDeleting, wantState: mirrors.StateDeleting,
			act: func(f *fixture, m mirrors.Mirror) error {
				return errorOf(f.service.Change(t.Context(), f.olivia, f.acme, f.website, m.ID, mirrors.AnyVersion, mirrors.Patch{State: ptr(mirrors.StatePaused)}))
			}},
		{name: "one being deleted syncs no more", state: mirrors.StateDeleting, wantErr: mirrors.ErrDeleting, wantState: mirrors.StateDeleting,
			act: func(f *fixture, m mirrors.Mirror) error {
				return errorOf(f.service.Sync(t.Context(), f.olivia, f.acme, f.website, m.ID, ""))
			}},
		{name: "a Reader may not delete it", state: mirrors.StateActive, wantErr: auth.ErrForbidden, wantState: mirrors.StateActive,
			act: func(f *fixture, m mirrors.Mirror) error {
				return f.service.Delete(t.Context(), f.gwen, f.acme, f.website, m.ID, m.Version)
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			withGitHub(f)
			site := mirrors.Mirror{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, PrincipalID: uuid.New(), URL: "https://github.com/acme/site.git",
				Host: mirrors.HostGitHub, Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair,
				State: tt.state, Sync: mirrors.SyncInSync, GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository, Version: 2}
			f.store.Add(site)
			assertErr(t, tt.act(f, site), tt.wantErr)
			if got, err := f.store.Get(t.Context(), site.ID); err != nil || got.State != tt.wantState {
				t.Errorf("the mirror is %+v (%v), want it %s", got, err, tt.wantState)
			}
		})
	}
}

func TestSyncerOnGitHub(t *testing.T) {
	main := []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}
	for _, tt := range []struct {
		name   string
		before func(*mirrorstest.Store, *mirrorstest.GitHub)
		want   mirrors.Outcome
	}{
		{name: "pushes with a token of the installation, leaving GitHub's refs", want: mirrors.Outcome{Synced: true, Checked: true,
			Protection: mirrors.ProtectionEnforced}},
		{name: "waits while the installation has no App", before: func(s *mirrorstest.Store, _ *mirrorstest.GitHub) { s.App = nil },
			want: mirrors.Outcome{Reason: "The installation has no GitHub App to push with: its operator sets one in the Back-office."}},
		{name: "waits while the App isn't installed on the repository", before: func(_ *mirrorstest.Store, g *mirrorstest.GitHub) {
			delete(g.Installations, "acme/site")
		}, want: mirrors.Outcome{Reason: "The installation's GitHub App is no longer installed on this repository, or was suspended: install it again on GitHub."}},
		{name: "says what GitHub refuses", before: func(_ *mirrorstest.Store, g *mirrorstest.GitHub) {
			g.Fail = &mirrors.GitHubError{Message: "The installation's GitHub App lacks a permission mirrors need."}
		}, want: mirrors.Outcome{Reason: "The installation's GitHub App lacks a permission mirrors need."}},
		{name: "fails without saying why while GitHub is down", before: func(_ *mirrorstest.Store, g *mirrorstest.GitHub) {
			g.Fail = errors.New("GitHub is down")
		}, want: mirrors.Outcome{Reason: "The sync failed inside Cobranch; its operator's logs say why."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			apps := mirrorstest.NewStore(nil)
			apps.App = mirrorstest.SealedApp("Iv23liTest", "client-secret")
			github := mirrorstest.NewGitHub(gitHubCode, "octocat", "acme", "site", gitHubInstallation, gitHubRepository)
			f := &syncFixture{held: true, snapshot: git.Snapshot{Refs: main}, remote: []git.Ref{{Name: "refs/pull/1/head", SHA: sha("b")}},
				claimed: &mirrors.Claimed{Generation: 4, Mirror: mirrors.Mirror{ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(),
					URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub, Username: mirrors.GitHubUsername, GitHubInstallationID: gitHubInstallation,
					GitHubRepositoryID: gitHubRepository}}}
			if tt.before != nil {
				tt.before(apps, github)
			}
			syncer := mirrors.NewSyncer(f, f, f, f, mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour,
				ReconcileInterval: 10 * time.Minute}).WithGitHub(apps, authtest.Sealer{}, github)
			if processed, err := syncer.Process(t.Context()); err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			got := f.finished[0]
			got.DueAt, got.StartedAt, got.Pushed, got.RemoteRefs = time.Time{}, time.Time{}, nil, nil
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("the sync ended %+v, want %+v", got, tt.want)
			}
			if !tt.want.Synced {
				return
			}
			wantPush := [][]mirrors.Command{{{Ref: "refs/heads/main", Old: git.ZeroSHA, New: sha("a")}}}
			if f.target.URL != "https://github.com/acme/site.git" || f.target.Username != mirrors.GitHubUsername || string(f.target.Credential) != "ghs_token_1001" ||
				f.target.Limits != mirrors.HostGitHub.Limits() || !reflect.DeepEqual(f.pushed, wantPush) {
				t.Errorf("pushed %v to %+v, want %v as the installation", f.pushed, f.target, wantPush)
			}
		})
	}
}
