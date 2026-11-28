package admin_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/mirrors"
)

// appKeys are private keys in PEM as an administrator may paste them: an RSA key as PKCS #1, which GitHub generates,
// the same as PKCS #8, and an elliptic-curve key, which no GitHub App has.
func appKeys(t *testing.T) (pkcs1, pkcs8, ec string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	curveKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	curve, err := x509.MarshalPKCS8PrivateKey(curveKey)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	return encode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key)), encode("PRIVATE KEY", wrapped), encode("PRIVATE KEY", curve)
}

// TestChangeMirrorSettings checks what an administrator sets of mirrors: whether the installation allows them, on
// which hosts and how many a repository, each refused when it isn't one.
func TestChangeMirrorSettings(t *testing.T) {
	t.Parallel()
	yes := true
	list := func(h ...string) *[]string { return &h }
	count := func(n int64) *int64 { return &n }
	tests := []struct {
		name     string
		change   admin.SettingsChange
		want     mirrors.Policy
		wantCode string
	}{
		{name: "nothing set, the defaults", want: mirrors.Policy{MaxPerRepository: mirrors.MaxPerRepository}},
		{name: "forbidden", change: admin.SettingsChange{MirrorsForbidden: &yes}, want: mirrors.Policy{Forbidden: true, MaxPerRepository: mirrors.MaxPerRepository}},
		{name: "hosts, normalized", change: admin.SettingsChange{MirrorHosts: list(" GitHub.com", "git.example.com", "github.com", "", "gitea")},
			want: mirrors.Policy{Hosts: []string{"git.example.com", "gitea", "github.com"}, MaxPerRepository: mirrors.MaxPerRepository}},
		{name: "as many a repository as it says", change: admin.SettingsChange{MirrorsPerRepository: count(2)}, want: mirrors.Policy{MaxPerRepository: 2}},
		{name: "a URL for a host", change: admin.SettingsChange{MirrorHosts: list("https://github.com")}, wantCode: "mirror_host.invalid"},
		{name: "a host with its port", change: admin.SettingsChange{MirrorHosts: list("github.com:22")}, wantCode: "mirror_host.invalid"},
		{name: "no mirror a repository", change: admin.SettingsChange{MirrorsPerRepository: count(0)}, wantCode: "mirrors_per_repository.invalid"},
		{name: "more than any installation lets", change: admin.SettingsChange{MirrorsPerRepository: count(mirrors.MaxPerRepositoryLimit + 1)},
			wantCode: "mirrors_per_repository.invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			read, err := f.service.Settings(context.Background(), f.ada)
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.service.ChangeSettings(context.Background(), f.ada, read.Fingerprint(), tt.change)
			if failed(t, "ChangeSettings", err, nil, tt.wantCode) {
				return
			}
			if got.Mirrors.Forbidden != tt.want.Forbidden || !slices.Equal(got.Mirrors.Hosts, tt.want.Hosts) || got.Mirrors.MaxPerRepository != tt.want.MaxPerRepository {
				t.Errorf("ChangeSettings() allows %+v of mirrors, want %+v", got.Mirrors, tt.want)
			}
			if tt.change != (admin.SettingsChange{}) && got.Fingerprint() == read.Fingerprint() {
				t.Error("the fingerprint didn't change with what mirrors are allowed")
			}
		})
	}
}

// TestGitHubApp checks that an administrator sets the installation's GitHub App with its private key, which is sealed
// and never shown, changes it keeping the key, and removes it; and what isn't an App is refused.
func TestGitHubApp(t *testing.T) {
	t.Parallel()
	pkcs1, pkcs8, ec := appKeys(t)
	set := func(id int64, slug, key string) *admin.GitHubAppChange {
		return &admin.GitHubAppChange{ID: id, Slug: slug, PrivateKey: key}
	}
	tests := []struct {
		name     string
		noKey    bool
		stored   *admin.StoredGitHubApp
		change   *admin.GitHubAppChange
		want     admin.GitHubApp
		wantKey  string
		wantErr  error
		wantCode string
	}{
		{name: "a new App, its key as GitHub generates it", change: set(42, " Cobranch-Mirrors ", pkcs1), want: admin.GitHubApp{ID: 42, Slug: "cobranch-mirrors"},
			wantKey: "sealed:" + admin.GitHubAppKeyAbout + ":" + pkcs1},
		{name: "a key as PKCS #8", change: set(42, "cobranch", "\n"+pkcs8+"\n"), want: admin.GitHubApp{ID: 42, Slug: "cobranch"},
			wantKey: "sealed:" + admin.GitHubAppKeyAbout + ":" + pkcs8},
		{name: "another slug keeps the App's key", stored: &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "old"}, SealedKey: []byte("kept")},
			change: set(42, "new", ""), want: admin.GitHubApp{ID: 42, Slug: "new"}, wantKey: "kept"},
		{name: "another App needs its own key", stored: &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "old"}, SealedKey: []byte("kept")},
			change: set(43, "new", ""), wantCode: "github_app.private_key_required"},
		{name: "a new App without a key", change: set(42, "cobranch", " "), wantCode: "github_app.private_key_required"},
		{name: "no App ID", change: set(0, "cobranch", pkcs1), wantCode: "github_app.id_invalid"},
		{name: "a link for a slug", change: set(42, "github.com/apps/cobranch", pkcs1), wantCode: "github_app.slug_invalid"},
		{name: "a key that isn't PEM", change: set(42, "cobranch", "hunter2"), wantCode: "github_app.private_key_invalid"},
		{name: "a key that isn't RSA", change: set(42, "cobranch", ec), wantCode: "github_app.private_key_invalid"},
		{name: "two keys", change: set(42, "cobranch", pkcs1+pkcs1), wantCode: "github_app.private_key_invalid"},
		{name: "an installation without a secrets key", noKey: true, change: set(42, "cobranch", pkcs1), wantErr: admin.ErrNoSecretsKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			if !tt.noKey {
				f.service.SetProviders(admin.ProviderSetup{Sealer: authtest.Sealer{}})
			}
			f.store.Installation.GitHubApp = tt.stored
			got, err := f.service.ChangeSettings(context.Background(), f.ada, "*", admin.SettingsChange{GitHubApp: tt.change})
			if failed(t, "ChangeSettings", err, tt.wantErr, tt.wantCode) {
				if f.store.Installation.GitHubApp != tt.stored {
					t.Errorf("a refused App was written: %+v", f.store.Installation.GitHubApp)
				}
				return
			}
			stored := f.store.Installation.GitHubApp
			if got.GitHubApp == nil || *got.GitHubApp != tt.want || stored == nil || stored.GitHubApp != tt.want ||
				!bytes.Equal(bytes.TrimSpace(stored.SealedKey), []byte(strings.TrimSpace(tt.wantKey))) {
				t.Errorf("ChangeSettings() = %+v, stored %+v, want %+v with its key sealed", got.GitHubApp, stored, tt.want)
			}
		})
	}
}

// TestRemoveGitHubApp checks that an administrator, and nobody else, forgets the installation's GitHub App, from the
// settings as they read them.
func TestRemoveGitHubApp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		viewer  func(*fixture) auth.User
		match   func(admin.Settings) string
		wantErr error
	}{
		{name: "an administrator", viewer: func(f *fixture) auth.User { return f.ada }, match: admin.Settings.Fingerprint},
		{name: "from any settings", viewer: func(f *fixture) auth.User { return f.ada }, match: func(admin.Settings) string { return "*" }},
		{name: "from settings that changed", viewer: func(f *fixture) auth.User { return f.ada }, match: func(admin.Settings) string { return "old" },
			wantErr: admin.ErrStale},
		{name: "not an administrator", viewer: func(f *fixture) auth.User { return f.uma }, match: admin.Settings.Fingerprint, wantErr: auth.ErrForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.store.Installation.GitHubApp = &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "cobranch"}, SealedKey: []byte("sealed")}
			read, err := f.service.Settings(context.Background(), f.ada)
			if err != nil || read.GitHubApp == nil {
				t.Fatalf("Settings() = %+v, %v, want the App", read, err)
			}
			got, err := f.service.RemoveGitHubApp(context.Background(), tt.viewer(f), tt.match(read))
			if failed(t, "RemoveGitHubApp", err, tt.wantErr, "") {
				if f.store.Installation.GitHubApp == nil {
					t.Error("a refused removal forgot the App")
				}
				return
			}
			if got.GitHubApp != nil || f.store.Installation.GitHubApp != nil || got.Fingerprint() == read.Fingerprint() {
				t.Errorf("RemoveGitHubApp() = %+v, stored %+v, want no App and another fingerprint", got.GitHubApp, f.store.Installation.GitHubApp)
			}
		})
	}
}
