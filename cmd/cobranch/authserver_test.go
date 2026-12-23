package main

import (
	"context"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/system/config"
)

func TestRunAuthServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		env        map[string]string
		seedBefore bool
		requests   []request
	}{
		{
			name: "no provider, seeding on",
			env:  map[string]string{"COBRANCH_SEED": "true"},
			requests: []request{
				{method: "GET", path: "/healthz", wantStatus: 200, wantBody: "ok\n"},
				{method: "GET", path: "/providers", wantStatus: 200, wantBody: `"providers":[],"seeded":[{"subject":"admin"`},
				{method: "GET", path: "/sign-in?user=owner&return=/orgs", wantStatus: 302},
				{method: "GET", path: "/sign-in?provider=google", wantStatus: 302},
				{method: "POST", path: "/sign-out", wantStatus: 204},
				{method: "GET", path: "/v1/version", wantStatus: 404},
			},
		},
		{
			name: "a Google client, seeding off",
			env: variables{
				"COBRANCH_AUTH_PROVIDERS":            `[{"id":"google","name":"Google","preset":"google","clientId":"c"}]`, // the key's older spelling, still read
				"COBRANCH_AUTH_CLIENT_SECRET_GOOGLE": "s",
			},
			requests: []request{
				{method: "GET", path: "/providers", wantStatus: 200, wantBody: `{"providers":[{"id":"google","name":"Google"}],"seeded":[]}`},
				{method: "GET", path: "/sign-in?user=owner", wantStatus: 302},
			},
		},
		{
			name: "a secrets key, no provider added yet",
			env:  map[string]string{"COBRANCH_SEED": "true", "COBRANCH_SECRETS_KEY": strings.Repeat("k", 32)},
			requests: []request{
				{method: "GET", path: "/providers", wantStatus: 200, wantBody: `"providers":[],"seeded":[{"subject":"admin"`},
				{method: "GET", path: "/sign-in?provider=okta", wantStatus: 302},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			addr := freeAddr(t)
			env := variables{"COBRANCH_HTTP_ADDR": addr, "COBRANCH_DATABASE_URL": postgrestest.Database(t),
				"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://cobranch.test/auth"}
			maps.Copy(env, tt.env)
			startAuthServer(t, env)
			for _, r := range tt.requests {
				status, body := get(addr, r.method, r.path, r.body)
				if status != r.wantStatus || !strings.Contains(body, r.wantBody) {
					t.Errorf("%s %s = %d %q, want %d with %q", r.method, r.path, status, body, r.wantStatus, r.wantBody)
				}
			}
		})
	}
}

// TestRunAuthServerOAuth checks that the Auth server offers OAuth only in an installation that runs an MCP server, the
// one server apps sign in to reach.
func TestRunAuthServerOAuth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		mcpURL   string
		requests []request
	}{
		{
			name: "no MCP server",
			requests: []request{
				{method: "GET", path: "/.well-known/oauth-authorization-server", wantStatus: 404},
				{method: "GET", path: "/authorize", wantStatus: 404},
				{method: "POST", path: "/token", wantStatus: 404},
				{method: "POST", path: "/revoke", wantStatus: 404},
			},
		},
		{
			name:   "an MCP server",
			mcpURL: "https://cobranch.test/mcp",
			requests: []request{
				{method: "GET", path: "/.well-known/oauth-authorization-server", wantStatus: 200, wantBody: `"issuer":"https://cobranch.test/auth"`},
				{method: "POST", path: "/token", wantStatus: 400, wantBody: `"error":"unsupported_grant_type"`},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			addr := freeAddr(t)
			env := variables{"COBRANCH_HTTP_ADDR": addr, "COBRANCH_DATABASE_URL": postgrestest.Database(t),
				"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://cobranch.test/auth"}
			if tt.mcpURL != "" {
				env["COBRANCH_MCP_URL"] = tt.mcpURL
			}
			startAuthServer(t, env)
			for _, r := range tt.requests {
				status, body := get(addr, r.method, r.path, r.body)
				if status != r.wantStatus || !strings.Contains(body, r.wantBody) {
					t.Errorf("%s %s = %d %q, want %d with %q", r.method, r.path, status, body, r.wantStatus, r.wantBody)
				}
			}
		})
	}
}

func TestRunAuthServerConfiguration(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     variables
		wantErr string
	}{
		{name: "no URLs", env: variables{}, wantErr: "COBRANCH_CONSOLE_URL and COBRANCH_AUTH_URL"},
		{name: "a bad policy", env: variables{"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://cobranch.test/auth", "COBRANCH_AUTH_SIGN_UP_POLICY": "everyone"}, wantErr: "not a sign-up policy"},
		{name: "an unknown preset", env: variables{"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://cobranch.test/auth", "COBRANCH_AUTH_PROVIDERS": `[{"id":"x","preset":"nope","clientID":"c"}]`, "COBRANCH_AUTH_CLIENT_SECRET_X": "s"}, wantErr: "no preset"},
		{name: "a short secrets key", env: variables{"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://cobranch.test/auth", "COBRANCH_SECRETS_KEY": "short"}, wantErr: "COBRANCH_SECRETS_KEY"},
		{name: "hosts without a parent", env: variables{"COBRANCH_CONSOLE_URL": "https://cobranch.test", "COBRANCH_AUTH_URL": "https://auth.example"}, wantErr: "naming the session cookie"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := runAuthServer(ctx, tt.env.lookup, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("runAuthServer() = %v, want %q in it", err, tt.wantErr)
			}
		})
	}
}

// startAuthServer migrates the database env names, then runs the Auth server env configures until the test ends, and
// waits for it to be ready.
func startAuthServer(t *testing.T, env variables) {
	t.Helper()
	migrate(t, env)
	start(t, "auth-server", env, runAuthServer)
	if status, body := waitReady(t, env["COBRANCH_HTTP_ADDR"], func(status int, _ string) bool { return status == 200 }); status != 200 {
		t.Fatalf("/readyz = %d %q, want 200", status, body)
	}
}

func TestRunMaintenance(t *testing.T) {
	t.Parallel()
	env := variables{"COBRANCH_DATABASE_URL": postgrestest.Database(t)}
	migrate(t, env)
	if err := runMaintenance(context.Background(), env.lookup, io.Discard); err != nil {
		t.Errorf("runMaintenance() = %v", err)
	}
}

func TestAuthSettings(t *testing.T) {
	t.Parallel()
	backOffice := config.URL{URL: &url.URL{Scheme: "https", Host: "admin.cobranch.test", Path: "/back-office"}}
	off := false
	tests := []struct {
		name        string
		cfg         config.AuthServer
		wantReturns []string
		wantSignUp  auth.Policy
		wantLocked  bool
		wantErr     bool
	}{
		{name: "without a Back-office, sign-up the Back-office's", cfg: config.AuthServer{}},
		{name: "with a Back-office", cfg: config.AuthServer{URLs: config.URLs{BackOffice: backOffice}},
			wantReturns: []string{"https://admin.cobranch.test/back-office"}},
		{name: "sign-up the values'", cfg: config.AuthServer{SignUpSettings: config.SignUpSettings{SignUpPolicy: "invited", SelfServe: &off}},
			wantSignUp: auth.PolicyInvited, wantLocked: true},
		{name: "a sign-up policy that isn't one", cfg: config.AuthServer{SignUpSettings: config.SignUpSettings{SignUpPolicy: "everyone"}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := authSettings(tt.cfg)
			if (err != nil) != tt.wantErr {
				t.Fatalf("authSettings() error = %v, want one %t", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if settings.SignUp != tt.wantSignUp || settings.SignUpLocked() != tt.wantLocked || settings.SelfServeLocked() != tt.wantLocked {
				t.Errorf("authSettings() = %+v, want sign-up %q, locked %t", settings, tt.wantSignUp, tt.wantLocked)
			}
			var returns []string
			for _, u := range settings.ReturnURLs {
				returns = append(returns, u.String())
			}
			if !slices.Equal(returns, tt.wantReturns) {
				t.Errorf("ReturnURLs = %v, want %v", returns, tt.wantReturns)
			}
		})
	}
}
