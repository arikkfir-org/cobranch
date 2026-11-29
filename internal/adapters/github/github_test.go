package github

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/github/githubtest"
	"cobranch.dev/internal/services/mirrors"
)

// The installation every test's fake GitHub starts with: the App on acme, covering acme/website, which octocat
// administers and authorized the App with code.
const (
	installationID = 7
	repositoryID   = 1001
	code           = "code-1"
)

// newClient starts a fake GitHub with the App installed, and a Client of it that waits for nothing but counts what it
// would have waited.
func newClient(t *testing.T) (*githubtest.Server, *Client, mirrors.GitHubApp, *[]time.Duration) {
	t.Helper()
	srv := githubtest.NewServer(t)
	srv.Install(installationID, "acme", "website", repositoryID, "octocat", code)
	c := New(Config{APIURL: srv.URL, WebURL: srv.URL, MaxWait: time.Minute})
	var waits []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	app := mirrors.GitHubApp{ID: srv.AppID, Slug: "cobranch-test", ClientID: srv.ClientID, ClientSecret: srv.ClientSecret, PrivateKey: srv.PrivateKeyPEM()}
	return srv, c, app, &waits
}

// wantRefusal fails t unless err is want, or a *mirrors.GitHubError when want is refusedByGitHub, or nil when want is.
func wantRefusal(t *testing.T, err, want error) {
	t.Helper()
	var refused *mirrors.GitHubError
	switch {
	case want == nil && err != nil:
		t.Fatalf("got %v, want no error", err)
	case want == errRefusedByGitHub && !errors.As(err, &refused):
		t.Fatalf("got %v, want a refusal of GitHub's", err)
	case want != nil && want != errRefusedByGitHub && !errors.Is(err, want):
		t.Fatalf("got %v, want %v", err, want)
	}
}

// errRefusedByGitHub stands for any *mirrors.GitHubError in a case's want.
var errRefusedByGitHub = errors.New("a refusal of GitHub's")

// TestInstallation finds the App's installation on a repository.
func TestInstallation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		owner, repo string
		setup       func(*githubtest.Server, *mirrors.GitHubApp)
		want        mirrors.GitHubInstallation
		wantErr     error
	}{
		{name: "on a repository it covers", owner: "acme", repo: "website",
			want: mirrors.GitHubInstallation{ID: installationID, Account: mirrors.GitHubAccount{ID: installationID * 10, Login: "acme", Type: "Organization"}}},
		{name: "spelled in another case", owner: "ACME", repo: "Website",
			want: mirrors.GitHubInstallation{ID: installationID, Account: mirrors.GitHubAccount{ID: installationID * 10, Login: "acme", Type: "Organization"}}},
		{name: "on a repository it doesn't cover", owner: "acme", repo: "docs", wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "as another App", owner: "acme", repo: "website", setup: func(_ *githubtest.Server, app *mirrors.GitHubApp) { app.ID = 43 },
			wantErr: errRefusedByGitHub},
		{name: "signed with another key", owner: "acme", repo: "website", setup: func(_ *githubtest.Server, app *mirrors.GitHubApp) {
			other := githubtest.NewServer(t)
			app.PrivateKey = other.PrivateKeyPEM()
		}, wantErr: errRefusedByGitHub},
		{name: "without a key that reads", owner: "acme", repo: "website", setup: func(_ *githubtest.Server, app *mirrors.GitHubApp) {
			app.PrivateKey = []byte("not a key")
		}, wantErr: errRefusedByGitHub},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, _ := newClient(t)
			if tc.setup != nil {
				srv.Lock()
				tc.setup(srv, &app)
				srv.Unlock()
			}
			got, err := c.Installation(t.Context(), app, tc.owner, tc.repo)
			wantRefusal(t, err, tc.wantErr)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestAuthorized learns who authorized the App from the code GitHub sent them back with, and lets its token go.
func TestAuthorized(t *testing.T) {
	for _, tc := range []struct {
		name        string
		code        string
		setup       func(*githubtest.Server, *mirrors.GitHubApp)
		want        mirrors.GitHubAccount
		wantErr     error
		wantRevoked int
	}{
		{name: "with the code GitHub gave", code: code, want: mirrors.GitHubAccount{ID: repositoryID * 10, Login: "octocat", Type: "User"}, wantRevoked: 1},
		{name: "with a code GitHub didn't give", code: "code-2", wantErr: mirrors.ErrGitHubUnauthorized},
		{name: "with a code used already", code: code, setup: func(srv *githubtest.Server, _ *mirrors.GitHubApp) { delete(srv.Codes, code) },
			wantErr: mirrors.ErrGitHubUnauthorized},
		{name: "with another client's secret", code: code, setup: func(_ *githubtest.Server, app *mirrors.GitHubApp) { app.ClientSecret = "other" },
			wantErr: errRefusedByGitHub},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, _ := newClient(t)
			if tc.setup != nil {
				srv.Lock()
				tc.setup(srv, &app)
				srv.Unlock()
			}
			got, err := c.Authorized(t.Context(), app, tc.code)
			wantRefusal(t, err, tc.wantErr)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
			srv.Lock()
			defer srv.Unlock()
			if srv.Revoked != tc.wantRevoked || len(srv.UserTokens) != 0 {
				t.Errorf("revoked %d tokens, %d left; want %d revoked, none left", srv.Revoked, len(srv.UserTokens), tc.wantRevoked)
			}
		})
	}
}

// TestAuthorizedOnce exchanges a code once, even when GitHub fails: a code is good once, so trying again would only be
// refused.
func TestAuthorizedOnce(t *testing.T) {
	srv, c, app, waits := newClient(t)
	srv.Lock()
	srv.Fail = http.StatusBadGateway
	srv.Unlock()
	var refused *mirrors.GitHubError
	if _, err := c.Authorized(t.Context(), app, code); err == nil || errors.As(err, &refused) {
		t.Fatalf("got %v, want GitHub unavailable", err)
	}
	srv.Lock()
	defer srv.Unlock()
	if got := srv.Calls["POST /login/oauth/access_token"]; got != 1 || len(*waits) != 0 {
		t.Errorf("exchanged the code %d times, waiting %v; want once, without waiting", got, *waits)
	}
}

// TestRepository reads a repository through the installation, with what an account holds on it.
func TestRepository(t *testing.T) {
	for _, tc := range []struct {
		name         string
		installation int64
		owner, repo  string
		login        string
		setup        func(*githubtest.Server)
		want         mirrors.GitHubRepository
		wantErr      error
	}{
		{name: "that the account administers", installation: installationID, owner: "acme", repo: "website", login: "octocat",
			want: mirrors.GitHubRepository{ID: repositoryID, FullName: "acme/website", Private: true, Permission: "admin"}},
		{name: "that the account writes", installation: installationID, owner: "acme", repo: "website", login: "alice",
			setup: func(srv *githubtest.Server) { srv.Repositories["acme/website"].Permissions["alice"] = "write" },
			want:  mirrors.GitHubRepository{ID: repositoryID, FullName: "acme/website", Private: true, Permission: "write"}},
		{name: "that the account doesn't reach", installation: installationID, owner: "acme", repo: "website", login: "alice",
			want: mirrors.GitHubRepository{ID: repositoryID, FullName: "acme/website", Private: true, Permission: "none"}},
		{name: "that is public", installation: installationID, owner: "acme", repo: "website", login: "octocat",
			setup: func(srv *githubtest.Server) { srv.Repositories["acme/website"].Private = false },
			want:  mirrors.GitHubRepository{ID: repositoryID, FullName: "acme/website", Permission: "admin"}},
		{name: "that the installation doesn't cover", installation: installationID, owner: "acme", repo: "docs", login: "octocat",
			setup:   func(srv *githubtest.Server) { srv.Repositories["acme/docs"] = &githubtest.Repository{ID: 1002} },
			wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "through an installation that is gone", installation: 8, owner: "acme", repo: "website", login: "octocat",
			wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "through a suspended installation", installation: installationID, owner: "acme", repo: "website", login: "octocat",
			setup: func(srv *githubtest.Server) { srv.Installations[installationID].Suspended = true }, wantErr: mirrors.ErrGitHubNotInstalled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, _ := newClient(t)
			if tc.setup != nil {
				srv.Lock()
				tc.setup(srv)
				srv.Unlock()
			}
			got, err := c.Repository(t.Context(), app, tc.installation, tc.owner, tc.repo, tc.login)
			wantRefusal(t, err, tc.wantErr)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestToken mints an installation's token that reaches the one repository.
func TestToken(t *testing.T) {
	for _, tc := range []struct {
		name       string
		repository int64
		setup      func(*githubtest.Server)
		wantErr    error
	}{
		{name: "for a repository it covers", repository: repositoryID},
		{name: "for a repository it no longer covers", repository: repositoryID,
			setup: func(srv *githubtest.Server) { srv.Installations[installationID].Repositories = nil }, wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "for a repository that is gone", repository: 1002, wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "of a suspended installation", repository: repositoryID,
			setup: func(srv *githubtest.Server) { srv.Installations[installationID].Suspended = true }, wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "of an uninstalled App", repository: repositoryID,
			setup: func(srv *githubtest.Server) { delete(srv.Installations, installationID) }, wantErr: mirrors.ErrGitHubNotInstalled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, _ := newClient(t)
			if tc.setup != nil {
				srv.Lock()
				tc.setup(srv)
				srv.Unlock()
			}
			token, err := c.Token(t.Context(), app, installationID, tc.repository)
			wantRefusal(t, err, tc.wantErr)
			if tc.wantErr != nil {
				return
			}
			srv.Lock()
			defer srv.Unlock()
			if reached := srv.Tokens[token]; len(reached) != 2 || reached[0] != installationID || reached[1] != tc.repository {
				t.Errorf("the token reaches %v, want installation %d's repository %d alone", reached, installationID, tc.repository)
			}
		})
	}
}

// TestPrivate reads whether GitHub has a repository private, through the installation.
func TestPrivate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		repository int64
		setup      func(*githubtest.Server)
		want       bool
		wantErr    error
	}{
		{name: "of a private repository", repository: repositoryID, want: true},
		{name: "of a repository made public", repository: repositoryID,
			setup: func(srv *githubtest.Server) { srv.Repositories["acme/website"].Private = false }},
		{name: "of a repository the installation no longer covers", repository: repositoryID,
			setup: func(srv *githubtest.Server) { srv.Installations[installationID].Repositories = nil }, wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "of a repository that is gone", repository: 1002, wantErr: mirrors.ErrGitHubNotInstalled},
		{name: "through a suspended installation", repository: repositoryID,
			setup: func(srv *githubtest.Server) { srv.Installations[installationID].Suspended = true }, wantErr: mirrors.ErrGitHubNotInstalled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, _ := newClient(t)
			if tc.setup != nil {
				srv.Lock()
				tc.setup(srv)
				srv.Unlock()
			}
			got, err := c.Private(t.Context(), app, installationID, tc.repository)
			wantRefusal(t, err, tc.wantErr)
			if got != tc.want {
				t.Errorf("got private %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRetries waits out GitHub's rate limit and its failures, as often and as long as the client allows.
func TestRetries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		maxWait   time.Duration
		limited   int
		fail      int
		wantErr   bool
		wantCalls int
		wantWaits []time.Duration
	}{
		{name: "once rate-limited", maxWait: time.Minute, limited: 1, wantCalls: 2, wantWaits: []time.Duration{time.Second}},
		{name: "rate-limited past its attempts", maxWait: time.Minute, limited: attempts, wantErr: true, wantCalls: attempts,
			wantWaits: []time.Duration{time.Second, time.Second}},
		{name: "rate-limited past its wait", maxWait: 0, limited: 1, wantErr: true, wantCalls: 1},
		{name: "while GitHub fails", maxWait: time.Minute, fail: http.StatusServiceUnavailable, wantErr: true, wantCalls: attempts,
			wantWaits: []time.Duration{time.Second, 2 * time.Second}},
		{name: "refused for good", maxWait: time.Minute, fail: http.StatusNotFound, wantErr: true, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, c, app, waits := newClient(t)
			c.maxWait = tc.maxWait
			srv.Lock()
			srv.Limited, srv.Fail = tc.limited, tc.fail
			srv.Unlock()
			_, err := c.Installation(t.Context(), app, "acme", "website")
			if (err != nil) != tc.wantErr {
				t.Fatalf("got %v, want an error: %v", err, tc.wantErr)
			}
			srv.Lock()
			calls := srv.Calls["GET /repos/{owner}/{name}/installation"]
			srv.Unlock()
			if got := calls; got != tc.wantCalls {
				t.Errorf("called GitHub %d times, want %d", got, tc.wantCalls)
			}
			if len(*waits) != len(tc.wantWaits) {
				t.Fatalf("waited %v, want %v", *waits, tc.wantWaits)
			}
			for i, d := range tc.wantWaits {
				if (*waits)[i] != d {
					t.Errorf("waited %v, want %v", *waits, tc.wantWaits)
				}
			}
		})
	}
}

// TestLimited reads how long GitHub asks the client to wait from each way it says so.
func TestLimited(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := New(Config{})
	c.now = func() time.Time { return now }
	for _, tc := range []struct {
		name        string
		status      int
		header      http.Header
		wantWait    time.Duration
		wantLimited bool
	}{
		{name: "an answer", status: http.StatusOK},
		{name: "a refusal", status: http.StatusForbidden, header: http.Header{"X-Ratelimit-Remaining": {"12"}}},
		{name: "after a while", status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"30"}}, wantWait: 30 * time.Second, wantLimited: true},
		{name: "at once", status: http.StatusForbidden, header: http.Header{"Retry-After": {"0"}}, wantWait: time.Second, wantLimited: true},
		{name: "until its limit resets", status: http.StatusForbidden, header: http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1800000090"}},
			wantWait: 90 * time.Second, wantLimited: true},
		{name: "until a limit that reset", status: http.StatusForbidden, header: http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1799999990"}},
			wantWait: time.Second, wantLimited: true},
		{name: "without saying when", status: http.StatusForbidden, header: http.Header{"X-Ratelimit-Remaining": {"0"}}, wantWait: time.Minute, wantLimited: true},
		{name: "too often", status: http.StatusTooManyRequests, wantWait: time.Second, wantLimited: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait, limited := c.limited(&http.Response{StatusCode: tc.status, Header: tc.header})
			if wait != tc.wantWait || limited != tc.wantLimited {
				t.Errorf("got %v, %v; want %v, %v", wait, limited, tc.wantWait, tc.wantLimited)
			}
		})
	}
}

// TestPrivateKey reads the App's key as GitHub generates it, and as PKCS #8, and refuses any other.
func TestPrivateKey(t *testing.T) {
	srv := githubtest.NewServer(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(srv.Key)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		pem     []byte
		wantErr bool
	}{
		{name: "PKCS #1", pem: srv.PrivateKeyPEM()},
		{name: "PKCS #8", pem: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})},
		{name: "not PEM", pem: []byte("not a key"), wantErr: true},
		{name: "not a key", pem: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("garbage")}), wantErr: true},
		{name: "an elliptic curve's", pem: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecPKCS8}), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := privateKey(tc.pem)
			var refused *mirrors.GitHubError
			switch {
			case tc.wantErr && !errors.As(err, &refused):
				t.Fatalf("got %v, want a refusal its operator acts on", err)
			case !tc.wantErr && (err != nil || !key.Equal(srv.Key)):
				t.Fatalf("got %v, want the App's key", err)
			}
		})
	}
}
