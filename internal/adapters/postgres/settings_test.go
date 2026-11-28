package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
)

func TestInstallationSettings(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	ctx := context.Background()
	auths := NewAuthStore(f.pool)
	first, err := auths.InstallationSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.SignUp != nil || len(first.SignUpDomains) != 0 || first.SelfServe != nil || first.Version != 1 {
		t.Fatalf("InstallationSettings() = %+v, want every setting unset at version 1", first)
	}
	domains, off := auth.PolicyDomains, false
	tests := []struct {
		name        string
		change      func(s admin.StoredSettings) admin.StoredSettings
		wantErr     error
		wantVersion int64
	}{
		{name: "the policy and its domains, self-serve off", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.SignUp, s.SignUpDomains, s.SelfServe = &domains, []string{"example.com"}, &off
			return s
		}, wantVersion: 2},
		{name: "from an old version", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.Version--
			return s
		}, wantErr: admin.ErrStale, wantVersion: 2},
		{name: "the domains policy without a domain", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.SignUpDomains = nil
			return s
		}, wantErr: errAny, wantVersion: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored, err := f.s.InstallationSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.s.ChangeInstallationSettings(ctx, f.olivia, tt.change(stored), now)
			wantError(t, "ChangeInstallationSettings", err, tt.wantErr)
			after, err := auths.InstallationSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if after.Version != tt.wantVersion {
				t.Errorf("version = %d, want %d", after.Version, tt.wantVersion)
			}
			if tt.wantErr == nil && (got.Version != tt.wantVersion || got.UpdatedBy != f.olivia || !got.UpdatedAt.Equal(now) ||
				*got.SignUp != domains || !slices.Equal(got.SignUpDomains, []string{"example.com"}) || *got.SelfServe) {
				t.Errorf("ChangeInstallationSettings() = %+v", got)
			}
		})
	}
	log := auditLog(t, f.pool, "installation_settings")
	if len(log) != 1 || log[0].Action != "update" || log[0].Principal == nil || *log[0].Principal != f.olivia ||
		!slices.Equal(keys(log[0].After), []string{"self_serve", "sign_up", "sign_up_domains", "updated_at", "updated_by", "version"}) {
		t.Errorf("audit log = %+v, want the one change, by Olivia", log)
	}
}

// errAny is any error.
var errAny = errors.New("any error")

// wantError fails t unless err is want, or any error when want is errAny.
func wantError(t *testing.T, call string, err, want error) {
	t.Helper()
	switch {
	case errors.Is(want, errAny) && err == nil, !errors.Is(want, errAny) && !errors.Is(err, want):
		t.Fatalf("%s() error = %v, want %v", call, err, want)
	}
}

// wantGitHubAppAudited fails a test whose audit log of three changes to the settings names the App's private key or
// its client's secret, or leaves the App's ID, slug and client ID out of the second.
func wantGitHubAppAudited(t *testing.T, log []auditRow) {
	t.Helper()
	if len(log) != 3 {
		t.Fatalf("audit log = %+v, want the three changes", log)
	}
	for _, row := range log {
		for _, secret := range []string{"github_app_private_key", "github_app_client_secret"} {
			if slices.Contains(keys(row.After), secret) || slices.Contains(keys(row.Before), secret) {
				t.Errorf("the audit log holds %s: %+v", secret, row)
			}
		}
	}
	for _, column := range []string{"github_app_id", "github_app_slug", "github_app_client_id"} {
		if !slices.Contains(keys(log[1].After), column) {
			t.Errorf("the audit log of the App's setting = %+v, want its %s", log[1], column)
		}
	}
}

// TestInstallationMirrorSettings checks that the settings keep what the installation allows of mirrors and its GitHub
// App with its sealed key and client secret, forget the App, and never write either secret to the audit log.

func TestInstallationMirrorSettings(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	ctx := context.Background()
	first, err := f.s.InstallationSettings(ctx)
	if err != nil || first.Mirrors.Forbidden || len(first.Mirrors.Hosts) != 0 || first.Mirrors.MaxPerRepository != 0 || first.GitHubApp != nil {
		t.Fatalf("InstallationSettings() = %+v, %v, want mirrors allowed anywhere and no App", first, err)
	}
	app := &admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "cobranch-mirrors", ClientID: "Iv23liTest"}, SealedKey: []byte("sealed key"),
		SealedClientSecret: []byte("sealed secret")}
	tests := []struct {
		name   string
		change func(s admin.StoredSettings) admin.StoredSettings
		want   func(s admin.StoredSettings) bool
	}{
		{name: "mirrors forbidden, their hosts and their number", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.Mirrors = mirrors.Policy{Forbidden: true, Hosts: []string{"github.com"}, MaxPerRepository: 2}
			return s
		}, want: func(s admin.StoredSettings) bool {
			return s.Mirrors.Forbidden && slices.Equal(s.Mirrors.Hosts, []string{"github.com"}) && s.Mirrors.MaxPerRepository == 2 && s.GitHubApp == nil
		}},
		{name: "the GitHub App with its sealed key", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.GitHubApp = app
			return s
		}, want: func(s admin.StoredSettings) bool {
			return s.GitHubApp != nil && s.GitHubApp.GitHubApp == app.GitHubApp && string(s.GitHubApp.SealedKey) == "sealed key" &&
				string(s.GitHubApp.SealedClientSecret) == "sealed secret" && s.Mirrors.Forbidden
		}},
		{name: "the App forgotten, mirrors allowed again", change: func(s admin.StoredSettings) admin.StoredSettings {
			s.GitHubApp, s.Mirrors = nil, mirrors.Policy{}
			return s
		}, want: func(s admin.StoredSettings) bool {
			return s.GitHubApp == nil && !s.Mirrors.Forbidden && len(s.Mirrors.Hosts) == 0 && s.Mirrors.MaxPerRepository == 0
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored, err := f.s.InstallationSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.s.ChangeInstallationSettings(ctx, f.olivia, tt.change(stored), now)
			if err != nil {
				t.Fatal(err)
			}
			after, err := f.s.InstallationSettings(ctx)
			if err != nil || !tt.want(got) || !tt.want(after) {
				t.Errorf("ChangeInstallationSettings() = %+v, then read %+v, %v", got, after, err)
			}
		})
	}
	wantGitHubAppAudited(t, auditLog(t, f.pool, "installation_settings"))
}
