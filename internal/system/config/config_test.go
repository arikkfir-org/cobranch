package config

import (
	"cmp"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// every names every variable the loaders read, to unset before each test.
var every = []string{"HTTP_ADDR", "DATABASE_URL", "BLOB_URL", "BLOB_MOVE_FROM_URL", "BLOB_RETIRED_URL", "BLOB_RETIRED_DELETES", "BACKUP_URL", "BACKUP_PG_DUMP_PATH", "SHUTDOWN_TIMEOUT", "CONSOLE_URL", "REST_URL", "GRAPHQL_URL",
	"AUTH_URL", "ADMIN_URL", "BACK_OFFICE_URL", "AUTH_PROVIDERS", "AUTH_SIGN_UP_POLICY", "AUTH_SIGN_UP_DOMAINS", "AUTH_ADMINS", "ORGANIZATIONS_SELF_SERVE", "SEED", "SECRETS_KEY",
	"AUTH_CLIENT_SECRET_GOOGLE", "AUTH_CLIENT_SECRET_MY_IDP", "PUSH_POLL_INTERVAL", "GIT_DATA_DIR", "GIT_CACHE_SIZE",
	"GIT_MAX_PUSH_SIZE", "GIT_COMPACT_MIN_PACKS", "GIT_SSH_ADDR", "GIT_SSH_HOST_KEY", "HOOK_URL", "HOOK_TOKEN",
	"LIMITS_ORGANIZATIONS_PER_USER", "LIMITS_REPOSITORIES_PER_ORGANIZATION", "LIMITS_GIT_DATA_PER_ORGANIZATION",
	"JOBS_POLL_INTERVAL", "JOBS_SWEEP_INTERVAL", "JOBS_PODS_ENABLED", "JOBS_LEASE", "JOBS_ROOM_RETRY", "JOBS_TIMEOUT", "JOBS_MAX_TIMEOUT", "JOBS_VANISH_GRACE",
	"JOBS_SCRIPT_IMAGE", "JOBS_CHECKOUT_IMAGE", "JOBS_REST_URL", "JOBS_GIT_URL", "JOBS_LOGS_MAX_BYTES", "JOBS_NAMESPACE_PREFIX",
	"JOBS_INSTALLATION", "JOBS_POD_SECURITY", "JOBS_NAMESPACE_LABELS", "JOBS_RELEASE_NAMESPACE", "JOBS_SERVICE_ACCOUNT", "JOBS_RELEASE",
	"JOBS_RUNNER_ROLE", "JOBS_OWNER_ROLE", "JOBS_LOGS_ROLE", "JOBS_LOGS_READER", "JOBS_LOGS_RETENTION", "JOBS_WEBHOOKS_ALLOWED_CIDRS", "JOBS_EGRESS_EXCEPT", "JOBS_EGRESS_DNS", "JOBS_EGRESS_GATEWAY", "JOBS_RESOURCES", "JOBS_QUOTA", "JOBS_NODE_SELECTOR", "JOBS_TOLERATIONS", "JOBS_AFFINITY",
	"JOBS_IMAGE_PULL_SECRETS", "REST_URL", "GIT_URL", "TOKEN", "SHA", "WORKSPACE", "TOKEN_FILE", "MODEL_PROVIDER", "MODEL", "MODEL_KEY_FILE", "MODEL_URL",
	"MODEL_MAX_TOKENS", "MAX_TURNS", "SHELL_TIMEOUT", "AGENTS_IMAGE", "AGENTS_RESOURCES", "AGENTS_TIMEOUT", "AGENTS_IDLE_TIMEOUT", "AGENTS_MAX_TURNS",
	"AGENTS_SHELL_TIMEOUT", "AGENTS_MODEL_MAX_TOKENS", "AGENTS_PROVIDER_URLS", "VISITORS_REQUESTS_PER_MINUTE", "VISITORS_COSTLY_READS_PER_MINUTE",
	"VISITORS_TRUSTED_PROXY_COUNT", "MODEL_CATALOG_URL", "GIT_SSH_URL"}

// clean unsets every variable, then sets env.
func clean(t *testing.T, env map[string]string) {
	t.Helper()
	for _, name := range every {
		unsetenv(t, "COBRANCH_"+name)
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
}

// mustURL parses s as Decode would.
func mustURL(t *testing.T, s string) URL {
	t.Helper()
	var u URL
	if err := u.Decode(s); err != nil {
		t.Fatal(err)
	}
	return u
}

// serverDefaults is the server's configuration when no variable is set.
func serverDefaults(*testing.T) Server {
	return Server{HTTPAddr: ":8080", ShutdownTimeout: 20 * time.Second, RunLogs: RunLogs{JobsLogsMaxBytes: 10 << 20, JobsArtifactsMaxSize: 10 << 30},
		Visitors: Visitors{RequestsPerMinute: 300, CostlyReadsPerMinute: 30}}
}

func TestLoadServer(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    func(t *testing.T) Server
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{}, want: serverDefaults},
		{
			name: "every variable",
			env: map[string]string{
				"COBRANCH_HTTP_ADDR":                ":9090",
				"COBRANCH_DATABASE_URL":             "postgres://db/cobranch",
				"COBRANCH_SHUTDOWN_TIMEOUT":         "5s",
				"COBRANCH_CONSOLE_URL":              "https://Console.Example.com/home/",
				"COBRANCH_REST_URL":                 "https://api.example.com",
				"COBRANCH_GRAPHQL_URL":              "https://console.example.com/graphql",
				"COBRANCH_AUTH_URL":                 "https://console.example.com/auth",
				"COBRANCH_ADMIN_URL":                "https://admin.example.com/v/",
				"COBRANCH_BACK_OFFICE_URL":          "https://back-office.example.com",
				"COBRANCH_AUTH_SIGN_UP_POLICY":      "domains",
				"COBRANCH_AUTH_SIGN_UP_DOMAINS":     "Example.com",
				"COBRANCH_ORGANIZATIONS_SELF_SERVE": "false",
				"COBRANCH_AUTH_PROVIDERS":           `[{"id":"google","name":"Google","preset":"google","clientID":"c1"}]`,
				"COBRANCH_SECRETS_KEY":              "a secrets key of at least 32 characters",
				"COBRANCH_GIT_INTERNAL_URL":         "http://cobranch-git-server-internal",
				"COBRANCH_BLOB_URL":                 "gs://objects",
				"COBRANCH_JOBS_PODS_ENABLED":        "true",
				"COBRANCH_JOBS_NAMESPACE_PREFIX":    "cobranch-jobs-",
				"COBRANCH_JOBS_LOGS_MAX_BYTES":      "1Mi", "COBRANCH_JOBS_ARTIFACTS_MAX_SIZE": "2Gi",
			},
			want: func(t *testing.T) Server {
				return Server{
					HTTPAddr: ":9090", DatabaseURL: "postgres://db/cobranch", ShutdownTimeout: 5 * time.Second,
					URLs: URLs{Console: mustURL(t, "https://console.example.com/home"), REST: mustURL(t, "https://api.example.com"),
						GraphQL: mustURL(t, "https://console.example.com/graphql"), Auth: mustURL(t, "https://console.example.com/auth"),
						Admin: mustURL(t, "https://admin.example.com/v"), BackOffice: mustURL(t, "https://back-office.example.com")},
					SignUpSettings: SignUpSettings{SignUpPolicy: "domains", SignUpDomains: []string{"example.com"}, SelfServe: &no},
					Providers:      Providers{{ID: "google", Name: "Google", Preset: "google", ClientID: "c1"}}, SecretsKey: "a secrets key of at least 32 characters",
					GitInternalURL: mustURL(t, "http://cobranch-git-server-internal"),
					RunLogs:        RunLogs{BlobURL: "gs://objects", JobsPodsEnabled: true, JobsNamespacePrefix: "cobranch-jobs-", JobsLogsMaxBytes: 1 << 20, JobsArtifactsMaxSize: 2 << 30},
					Visitors:       Visitors{RequestsPerMinute: 300, CostlyReadsPerMinute: 30},
				}
			},
		},
		{name: "the Console set empty", env: map[string]string{"COBRANCH_CONSOLE_URL": ""}, want: serverDefaults},
		{name: "the Console without a scheme", env: map[string]string{"COBRANCH_CONSOLE_URL": "console"}, wantErr: true},
		{name: "bad duration", env: map[string]string{"COBRANCH_SHUTDOWN_TIMEOUT": "soon"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadServer() error = %v, want error %t", err, tt.wantErr)
			}
			if want := tt.want; err == nil && !reflect.DeepEqual(got, want(t)) {
				t.Errorf("LoadServer() = %+v, want %+v", got, want(t))
			}
		})
	}
}

func TestLoadServerModelCatalog(t *testing.T) {
	catalogURL := "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	tests := []struct {
		name    string
		env     map[string]string
		want    func(t *testing.T) URL
		wantErr bool
	}{
		{name: "unset", env: map[string]string{}, want: func(*testing.T) URL { return URL{} }},
		{name: "a URL", env: map[string]string{"COBRANCH_MODEL_CATALOG_URL": catalogURL},
			want: func(t *testing.T) URL { return mustURL(t, catalogURL) }},
		{name: "not a URL", env: map[string]string{"COBRANCH_MODEL_CATALOG_URL": "litellm.json"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadServer() error = %v, want error %t", err, tt.wantErr)
			}
			if err == nil && !reflect.DeepEqual(got.ModelCatalogURL, tt.want(t)) {
				t.Errorf("LoadServer().ModelCatalogURL = %v, want %v", got.ModelCatalogURL, tt.want(t))
			}
		})
	}
}

func TestLoadServerGitSSHURL(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    string
		wantErr bool
	}{
		{name: "unset", env: map[string]string{}},
		{name: "an ssh URL", env: map[string]string{"COBRANCH_GIT_SSH_URL": "ssh://git@git.example.com"}, want: "ssh://git@git.example.com"},
		{name: "with a port", env: map[string]string{"COBRANCH_GIT_SSH_URL": "ssh://git@example.com:2222"}, want: "ssh://git@example.com:2222"},
		{name: "an https URL", env: map[string]string{"COBRANCH_GIT_SSH_URL": "https://git.example.com"}, wantErr: true},
		{name: "scp's form", env: map[string]string{"COBRANCH_GIT_SSH_URL": "git@git.example.com"}, wantErr: true},
		{name: "no host", env: map[string]string{"COBRANCH_GIT_SSH_URL": "ssh:///repos"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadServer() error = %v, want error %t", err, tt.wantErr)
			}
			if err == nil && got.GitSSHURL != tt.want {
				t.Errorf("LoadServer().GitSSHURL = %q, want %q", got.GitSSHURL, tt.want)
			}
		})
	}
}

func TestLoadServerVisitors(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Visitors
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{}, want: Visitors{RequestsPerMinute: 300, CostlyReadsPerMinute: 30}},
		{name: "every variable", env: map[string]string{"COBRANCH_VISITORS_REQUESTS_PER_MINUTE": "600",
			"COBRANCH_VISITORS_COSTLY_READS_PER_MINUTE": "0", "COBRANCH_VISITORS_TRUSTED_PROXY_COUNT": "1"},
			want: Visitors{RequestsPerMinute: 600, TrustedProxyCount: 1}},
		{name: "requests below 0", env: map[string]string{"COBRANCH_VISITORS_REQUESTS_PER_MINUTE": "-1"}, wantErr: true},
		{name: "costly reads below 0", env: map[string]string{"COBRANCH_VISITORS_COSTLY_READS_PER_MINUTE": "-1"}, wantErr: true},
		{name: "proxies below 0", env: map[string]string{"COBRANCH_VISITORS_TRUSTED_PROXY_COUNT": "-1"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadServer() error = %v, want error %t", err, tt.wantErr)
			}
			if err == nil && got.Visitors != tt.want {
				t.Errorf("Visitors = %+v, want %+v", got.Visitors, tt.want)
			}
		})
	}
}

func TestLoadServerLimits(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Limits
		wantErr bool
	}{
		{name: "none", env: map[string]string{}},
		{name: "every limit", env: map[string]string{"COBRANCH_LIMITS_ORGANIZATIONS_PER_USER": "3", "COBRANCH_LIMITS_REPOSITORIES_PER_ORGANIZATION": "0",
			"COBRANCH_LIMITS_GIT_DATA_PER_ORGANIZATION": "5Gi", "COBRANCH_LIMITS_RUN_ARTIFACTS_PER_ORGANIZATION": "20Gi", "COBRANCH_LIMITS_RUN_ARTIFACTS_TOTAL": "0"},
			want: Limits{OrganizationsPerUser: ptr[int64](3), RepositoriesPerOrganization: ptr[int64](0), GitDataPerOrganization: Quota{Bytes: ptr[int64](5 << 30)},
				RunArtifactsPerOrganization: Quota{Bytes: ptr[int64](20 << 30)}, RunArtifactsTotal: Quota{Bytes: ptr[int64](0)}}},
		{name: "no Git data limit", env: map[string]string{"COBRANCH_LIMITS_GIT_DATA_PER_ORGANIZATION": "0"},
			want: Limits{GitDataPerOrganization: Quota{Bytes: ptr[int64](0)}}},
		{name: "a limit below 0", env: map[string]string{"COBRANCH_LIMITS_ORGANIZATIONS_PER_USER": "-1"}, wantErr: true},
		{name: "a repositories' limit below 0", env: map[string]string{"COBRANCH_LIMITS_REPOSITORIES_PER_ORGANIZATION": "-5"}, wantErr: true},
		{name: "a limit that isn't a number", env: map[string]string{"COBRANCH_LIMITS_REPOSITORIES_PER_ORGANIZATION": "many"}, wantErr: true},
		{name: "a Git data limit that isn't a size", env: map[string]string{"COBRANCH_LIMITS_GIT_DATA_PER_ORGANIZATION": "1GB"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadServer()
			if (err != nil) != tt.wantErr || (err == nil && !reflect.DeepEqual(got.Limits, tt.want)) {
				t.Errorf("LoadServer() = %+v, %v, want limits %+v", got.Limits, err, tt.want)
			}
		})
	}
}

func TestURLDecode(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		want       string
		wantOrigin string
		wantErr    bool
	}{
		{name: "a URL with a path", value: "https://console.example.com/home", want: "https://console.example.com/home", wantOrigin: "https://console.example.com"},
		{name: "a trailing slash", value: "https://console.example.com/", want: "https://console.example.com", wantOrigin: "https://console.example.com"},
		{name: "a host in capitals", value: "https://Console.Example.com", want: "https://console.example.com", wantOrigin: "https://console.example.com"},
		{name: "a port", value: "http://localhost:8080/", want: "http://localhost:8080", wantOrigin: "http://localhost:8080"},
		{name: "empty", value: ""},
		{name: "no scheme", value: "console.example.com", wantErr: true},
		{name: "another scheme", value: "ftp://console.example.com", wantErr: true},
		{name: "no host", value: "https:///home", wantErr: true},
		{name: "a query", value: "https://console.example.com/?x=1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got URL
			err := got.Decode(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Decode(%q) error = %v, want error %t", tt.value, err, tt.wantErr)
			}
			if err != nil {
				return
			}
			var s string
			if got.URL != nil {
				s = got.String()
			}
			if s != tt.want || got.Origin() != tt.wantOrigin {
				t.Errorf("Decode(%q) = %q with origin %q, want %q and %q", tt.value, s, got.Origin(), tt.want, tt.wantOrigin)
			}
		})
	}
}

func TestURLsAll(t *testing.T) {
	u := URLs{Console: mustURL(t, "https://a.example.com"), Auth: mustURL(t, "https://b.example.com"), BackOffice: mustURL(t, "https://c.example.com")}
	all := u.All()
	if len(all) != 3 || all[0].Host != "a.example.com" || all[1].Host != "b.example.com" || all[2].Host != "c.example.com" {
		t.Errorf("All() = %v", all)
	}
	if (URLs{}).All() != nil {
		t.Error("All() of no URLs isn't nil")
	}
}

// authBase is the least auth-server needs: the Console's and its own URL.
var authBase = map[string]string{"COBRANCH_CONSOLE_URL": "https://cobranch.example.com", "COBRANCH_AUTH_URL": "https://cobranch.example.com/auth"}

// with is authBase plus more.
func with(more map[string]string) map[string]string {
	env := map[string]string{}
	for k, v := range authBase {
		env[k] = v
	}
	for k, v := range more {
		env[k] = v
	}
	return env
}

// yes and no are a setting's values, which a nil leaves unset.
var yes, no = true, false

// authServerTests are TestLoadAuthServer's cases.
var authServerTests = []struct {
	name          string
	env           map[string]string
	wantProviders Providers
	wantSignUp    string
	wantDomains   []string
	wantAdmins    []string
	wantSelfServe *bool
	wantSeed      bool
	wantKey       string
	wantErr       bool
}{
	{name: "defaults, no provider: sign-up is the Back-office's", env: authBase},
	{
		name: "every variable",
		env: with(map[string]string{
			"COBRANCH_AUTH_PROVIDERS":            `[{"id":"google","name":"Google","preset":"google","clientID":"c1"},{"id":"my-idp","issuer":"https://idp.example.com","clientID":"c2"}]`,
			"COBRANCH_AUTH_CLIENT_SECRET_GOOGLE": "s1",
			"COBRANCH_AUTH_CLIENT_SECRET_MY_IDP": "s2",
			"COBRANCH_AUTH_SIGN_UP_POLICY":       "domains",
			"COBRANCH_AUTH_SIGN_UP_DOMAINS":      "Example.com, example.org",
			"COBRANCH_AUTH_ADMINS":               "Alice@Example.com",
			"COBRANCH_ORGANIZATIONS_SELF_SERVE":  "false",
			"COBRANCH_SEED":                      "true",
			"COBRANCH_SECRETS_KEY":               "a secrets key of at least 32 characters",
		}),
		wantProviders: Providers{
			{ID: "google", Name: "Google", Preset: "google", ClientID: "c1", ClientSecret: "s1"},
			{ID: "my-idp", Issuer: "https://idp.example.com", ClientID: "c2", ClientSecret: "s2"},
		},
		wantSignUp: "domains", wantDomains: []string{"example.com", "example.org"}, wantAdmins: []string{"alice@example.com"}, wantSelfServe: &no, wantSeed: true,
		wantKey: "a secrets key of at least 32 characters",
	},
	{name: "self-serve set on", env: with(map[string]string{"COBRANCH_ORGANIZATIONS_SELF_SERVE": "true"}), wantSelfServe: &yes},
	{name: "self-serve that isn't a boolean", env: with(map[string]string{"COBRANCH_ORGANIZATIONS_SELF_SERVE": "maybe"}), wantErr: true},
	{name: "a provider without its secret", env: with(map[string]string{"COBRANCH_AUTH_PROVIDERS": `[{"id":"google","preset":"google","clientID":"c1"}]`}), wantErr: true},
	{name: "a provider with an empty secret", env: with(map[string]string{"COBRANCH_AUTH_PROVIDERS": `[{"id":"google","preset":"google","clientID":"c1"}]`, "COBRANCH_AUTH_CLIENT_SECRET_GOOGLE": ""}), wantErr: true},
	{name: "a bad provider ID", env: with(map[string]string{"COBRANCH_AUTH_PROVIDERS": `[{"id":"My IdP","issuer":"https://idp.example.com","clientID":"c"}]`}), wantErr: true},
	{name: "a provider twice", env: with(map[string]string{"COBRANCH_AUTH_PROVIDERS": `[{"id":"a","issuer":"x","clientID":"c"},{"id":"a","issuer":"y","clientID":"c"}]`}), wantErr: true},
	{name: "providers that aren't JSON", env: with(map[string]string{"COBRANCH_AUTH_PROVIDERS": `google`}), wantErr: true},
	{name: "no Console URL", env: map[string]string{"COBRANCH_AUTH_URL": "https://cobranch.example.com/auth"}, wantErr: true},
	{name: "no Auth URL", env: map[string]string{"COBRANCH_CONSOLE_URL": "https://cobranch.example.com"}, wantErr: true},
}

func TestLoadAuthServer(t *testing.T) {
	for _, tt := range authServerTests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadAuthServer()
			if (err != nil) != tt.wantErr {
				t.Fatalf("LoadAuthServer() error = %v, want error %t", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if !reflect.DeepEqual(got.Providers, tt.wantProviders) || got.SignUpPolicy != tt.wantSignUp ||
				!reflect.DeepEqual(got.SignUpDomains, tt.wantDomains) || !reflect.DeepEqual(got.Admins, tt.wantAdmins) ||
				!reflect.DeepEqual(got.SelfServe, tt.wantSelfServe) || got.Seed != tt.wantSeed || got.SecretsKey != tt.wantKey {
				t.Errorf("LoadAuthServer() = %+v", got)
			}
			if got.Console.Host != "cobranch.example.com" || got.Auth.Path != "/auth" || got.HTTPAddr != ":8080" {
				t.Errorf("LoadAuthServer() URLs = %+v, addr %q", got.URLs, got.HTTPAddr)
			}
		})
	}
}

func TestSecretVariable(t *testing.T) {
	tests := []struct{ id, want string }{
		{id: "google", want: "COBRANCH_AUTH_CLIENT_SECRET_GOOGLE"},
		{id: "my-idp", want: "COBRANCH_AUTH_CLIENT_SECRET_MY_IDP"},
	}
	for _, tt := range tests {
		if got := SecretVariable(tt.id); got != tt.want {
			t.Errorf("SecretVariable(%q) = %q, want %q", tt.id, got, tt.want)
		}
	}
}

func TestLoadMigrate(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Migrate
	}{
		{name: "libpq's variables", env: map[string]string{}, want: Migrate{}},
		{name: "a URL", env: map[string]string{"COBRANCH_DATABASE_URL": "postgres://db/cobranch"}, want: Migrate{DatabaseURL: "postgres://db/cobranch"}},
		{name: "seeds", env: map[string]string{"COBRANCH_SEED": "true"}, want: Migrate{Seed: true}},
		{name: "no seeds", env: map[string]string{"COBRANCH_SEED": "false"}, want: Migrate{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadMigrate()
			if err != nil {
				t.Fatalf("LoadMigrate() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("LoadMigrate() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadMaintenance(t *testing.T) {
	catalogURL := "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	tests := []struct {
		name    string
		env     map[string]string
		want    Maintenance
		wantErr bool
	}{
		{name: "the database alone", env: map[string]string{"COBRANCH_DATABASE_URL": "postgres://db/cobranch"},
			want: Maintenance{DatabaseURL: "postgres://db/cobranch", GitDataDir: "/var/lib/cobranch/git"}},
		{name: "the packs in the database", env: map[string]string{"COBRANCH_GIT_COMPACT_MIN_PACKS": "8"},
			want: Maintenance{GitDataDir: "/var/lib/cobranch/git", CompactMinPacks: 8}},
		{name: "the packs in a bucket", env: map[string]string{"COBRANCH_BLOB_URL": "gs://objects", "COBRANCH_GIT_COMPACT_MIN_PACKS": "4", "COBRANCH_GIT_DATA_DIR": "/data"},
			want: Maintenance{BlobURL: "gs://objects", GitDataDir: "/data", CompactMinPacks: 4}},
		{name: "the packs moving into the database", env: map[string]string{"COBRANCH_BLOB_MOVE_FROM_URL": "gs://objects", "COBRANCH_GIT_COMPACT_MIN_PACKS": "8"},
			want: Maintenance{BlobMoveFromURL: "gs://objects", GitDataDir: "/var/lib/cobranch/git", CompactMinPacks: 8}},
		{name: "the packs moved out of the database", env: map[string]string{"COBRANCH_BLOB_URL": "gs://objects", "COBRANCH_BLOB_RETIRED_URL": "postgres://"},
			want: Maintenance{BlobURL: "gs://objects", BlobRetiredURL: "postgres://", GitDataDir: "/var/lib/cobranch/git"}},
		{name: "deleting the unreferenced objects too",
			env:  map[string]string{"COBRANCH_BLOB_URL": "gs://objects", "COBRANCH_BLOB_RETIRED_URL": "postgres://", "COBRANCH_BLOB_RETIRED_DELETES": "unreferenced"},
			want: Maintenance{BlobURL: "gs://objects", BlobRetiredURL: "postgres://", BlobRetiredDeletes: "unreferenced", GitDataDir: "/var/lib/cobranch/git"}},
		{name: "a dry run", env: map[string]string{"COBRANCH_BLOB_RETIRED_URL": "gs://objects", "COBRANCH_BLOB_RETIRED_DELETES": "none"},
			want: Maintenance{BlobRetiredURL: "gs://objects", BlobRetiredDeletes: "none", GitDataDir: "/var/lib/cobranch/git"}},
		{name: "deleting what no value names", env: map[string]string{"COBRANCH_BLOB_RETIRED_URL": "gs://objects", "COBRANCH_BLOB_RETIRED_DELETES": "all"},
			wantErr: true},
		{name: "deleting from a store while objects move", env: map[string]string{"COBRANCH_BLOB_MOVE_FROM_URL": "gs://objects", "COBRANCH_BLOB_RETIRED_URL": "gs://objects"},
			wantErr: true},
		{name: "logs kept 30 days", env: map[string]string{"COBRANCH_JOBS_LOGS_RETENTION": "720h"},
			want: Maintenance{GitDataDir: "/var/lib/cobranch/git", LogsRetention: 720 * time.Hour}},
		{name: "a retention below 0", env: map[string]string{"COBRANCH_JOBS_LOGS_RETENTION": "-1h"}, wantErr: true},
		{name: "artifacts kept a day", env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_RETENTION": "24h"},
			want: Maintenance{GitDataDir: "/var/lib/cobranch/git", ArtifactsRetention: ArtifactsRetention{JobsArtifactsRetention: 24 * time.Hour}}},
		{name: "artifacts kept a day, a week at most, where runs execute pods",
			env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_RETENTION": "24h", "COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION": "168h", "COBRANCH_JOBS_PODS_ENABLED": "true"},
			want: Maintenance{GitDataDir: "/var/lib/cobranch/git", JobsPodsEnabled: true,
				ArtifactsRetention: ArtifactsRetention{JobsArtifactsRetention: 24 * time.Hour, JobsArtifactsMaxRetention: 168 * time.Hour}}},
		{name: "artifacts kept longer than the longest",
			env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_RETENTION": "48h", "COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION": "24h"}, wantErr: true},
		{name: "artifacts kept for ever, with a longest", env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION": "24h"}, wantErr: true},
		{name: "a longest below 0", env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION": "-1h"}, wantErr: true},
		{name: "an artifacts' retention below 0", env: map[string]string{"COBRANCH_JOBS_ARTIFACTS_RETENTION": "-1h"}, wantErr: true},
		{name: "a threshold that compacts nothing", env: map[string]string{"COBRANCH_GIT_COMPACT_MIN_PACKS": "1"}, wantErr: true},
		{name: "a threshold that isn't a number", env: map[string]string{"COBRANCH_GIT_COMPACT_MIN_PACKS": "eight"}, wantErr: true},
		{name: "the model catalog's URL", env: map[string]string{"COBRANCH_MODEL_CATALOG_URL": catalogURL},
			want: Maintenance{GitDataDir: "/var/lib/cobranch/git", ModelCatalogURL: mustURL(t, catalogURL)}},
		{name: "a model catalog that isn't a URL", env: map[string]string{"COBRANCH_MODEL_CATALOG_URL": "ftp://example.com/litellm.json"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			if !tt.wantErr {
				tt.want.BlobRetiredDeletes = cmp.Or(tt.want.BlobRetiredDeletes, "identical") // the default
			}
			got, err := LoadMaintenance()
			if (err != nil) != tt.wantErr || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("LoadMaintenance() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestLoadBackup(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Backup
		wantErr bool
	}{
		{name: "the database alone", env: map[string]string{"COBRANCH_BACKUP_URL": "gs://backups"},
			want: Backup{BackupURL: "gs://backups"}},
		{name: "a bucket of objects", env: map[string]string{"COBRANCH_BACKUP_URL": "s3://backups?region=eu-west-1",
			"COBRANCH_DATABASE_URL": "postgres://db/cobranch", "COBRANCH_BLOB_URL": "gs://objects"},
			want: Backup{BackupURL: "s3://backups?region=eu-west-1", DatabaseURL: "postgres://db/cobranch", BlobURL: "gs://objects"}},
		{name: "objects moving, and pg_dump of its own", env: map[string]string{"COBRANCH_BACKUP_URL": "file:///backups",
			"COBRANCH_BLOB_MOVE_FROM_URL": "gs://objects", "COBRANCH_BACKUP_PG_DUMP_PATH": "/usr/lib/postgresql/18/bin/pg_dump"},
			want: Backup{BackupURL: "file:///backups", BlobMoveFromURL: "gs://objects", PgDumpPath: "/usr/lib/postgresql/18/bin/pg_dump"}},
		{name: "nowhere to back up to", env: map[string]string{}, wantErr: true},
		{name: "into the database", env: map[string]string{"COBRANCH_BACKUP_URL": "postgres://"}, wantErr: true},
		{name: "into the bucket it backs up", env: map[string]string{"COBRANCH_BACKUP_URL": "gs://objects?prefix=backups/",
			"COBRANCH_BLOB_URL": "gs://objects"}, wantErr: true},
		{name: "into the bucket objects move from", env: map[string]string{"COBRANCH_BACKUP_URL": "gs://objects",
			"COBRANCH_BLOB_MOVE_FROM_URL": "gs://objects"}, wantErr: true},
		{name: "into the directory it backs up", env: map[string]string{"COBRANCH_BACKUP_URL": "file:///data/blob/backups",
			"COBRANCH_BLOB_URL": "file:///data/blob"}, wantErr: true},
		{name: "beside the directory it backs up", env: map[string]string{"COBRANCH_BACKUP_URL": "file:///data/blob-backups",
			"COBRANCH_BLOB_URL": "file:///data/blob"},
			want: Backup{BackupURL: "file:///data/blob-backups", BlobURL: "file:///data/blob"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadBackup()
			if (err != nil) != tt.wantErr || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("LoadBackup() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

// unsetenv unsets name for the test, and sets it back when the test ends.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "") // records the value to restore
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

func TestLoadGitServer(t *testing.T) {
	required := map[string]string{}
	with := func(extra map[string]string) map[string]string {
		env := map[string]string{}
		for _, m := range []map[string]string{required, extra} {
			for k, v := range m {
				env[k] = v
			}
		}
		return env
	}
	tests := []struct {
		name    string
		env     map[string]string
		want    GitServer
		wantErr bool
	}{
		{name: "defaults", env: required, want: GitServer{HTTPAddr: ":8080",
			DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":8081", ShutdownTimeout: 20 * time.Second}},
		{name: "sizes", env: with(map[string]string{"COBRANCH_GIT_CACHE_SIZE": "512Mi", "COBRANCH_GIT_MAX_PUSH_SIZE": "1048576", "COBRANCH_GIT_DATA_DIR": "/data"}),
			want: GitServer{HTTPAddr: ":8080",
				DataDir: "/data", CacheSize: 512 << 20, MaxPushSize: 1 << 20, InternalAddr: ":8081", ShutdownTimeout: 20 * time.Second}},
		{name: "the internal call's address", env: with(map[string]string{"COBRANCH_GIT_INTERNAL_ADDR": ":9000"}),
			want: GitServer{HTTPAddr: ":8080",
				DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":9000", ShutdownTimeout: 20 * time.Second}},
		{name: "a size that isn't one", env: with(map[string]string{"COBRANCH_GIT_CACHE_SIZE": "10GB"}), wantErr: true},
		{name: "SSH", env: with(map[string]string{"COBRANCH_GIT_SSH_ADDR": ":2222", "COBRANCH_GIT_SSH_HOST_KEY": "-----BEGIN OPENSSH PRIVATE KEY-----"}),
			want: GitServer{HTTPAddr: ":8080", DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30,
				SSHAddr: ":2222", SSHHostKey: "-----BEGIN OPENSSH PRIVATE KEY-----", InternalAddr: ":8081", ShutdownTimeout: 20 * time.Second}},
		{name: "SSH without a host key", env: with(map[string]string{"COBRANCH_GIT_SSH_ADDR": ":2222"}), wantErr: true},
		{name: "a bucket", env: with(map[string]string{"COBRANCH_BLOB_URL": "gs://objects"}),
			want: GitServer{HTTPAddr: ":8080", BlobURL: "gs://objects",
				DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":8081", ShutdownTimeout: 20 * time.Second}},
		{name: "packs moving from a bucket", env: with(map[string]string{"COBRANCH_BLOB_MOVE_FROM_URL": "gs://objects"}),
			want: GitServer{HTTPAddr: ":8080", BlobMoveFromURL: "gs://objects",
				DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":8081", ShutdownTimeout: 20 * time.Second}},
		{name: "a Git data limit", env: with(map[string]string{"COBRANCH_LIMITS_GIT_DATA_PER_ORGANIZATION": "512Mi"}),
			want: GitServer{HTTPAddr: ":8080", DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":8081",
				ShutdownTimeout: 20 * time.Second, Limits: Limits{GitDataPerOrganization: Quota{Bytes: ptr[int64](512 << 20)}}}},
		{name: "a secrets key", env: with(map[string]string{"COBRANCH_SECRETS_KEY": "a secrets key of at least 32 characters"}),
			want: GitServer{HTTPAddr: ":8080", DataDir: "/var/lib/cobranch/git", CacheSize: 10 << 30, MaxPushSize: 2 << 30, InternalAddr: ":8081",
				ShutdownTimeout: 20 * time.Second, SecretsKey: "a secrets key of at least 32 characters"}},
		{name: "a limit below 0", env: with(map[string]string{"COBRANCH_LIMITS_ORGANIZATIONS_PER_USER": "-1"}), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadGitServer()
			if (err != nil) != tt.wantErr || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("LoadGitServer() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestLoadPushWorker(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    PushWorker
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{"COBRANCH_DATABASE_URL": "postgres://db/cobranch"},
			want: PushWorker{HTTPAddr: ":8080", DatabaseURL: "postgres://db/cobranch", PollInterval: 30 * time.Second, ShutdownTimeout: 20 * time.Second}},
		{name: "a poll interval", env: map[string]string{"COBRANCH_PUSH_POLL_INTERVAL": "5s"},
			want: PushWorker{HTTPAddr: ":8080", PollInterval: 5 * time.Second, ShutdownTimeout: 20 * time.Second}},
		{name: "a poll interval that isn't one", env: map[string]string{"COBRANCH_PUSH_POLL_INTERVAL": "often"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadPushWorker()
			if (err != nil) != tt.wantErr || (!tt.wantErr && got != tt.want) {
				t.Errorf("LoadPushWorker() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestLoadHook(t *testing.T) {
	clean(t, map[string]string{"COBRANCH_HOOK_URL": "http://127.0.0.1:1/pre-receive", "COBRANCH_HOOK_TOKEN": "t"})
	if got, err := LoadHook(); err != nil || got != (Hook{URL: "http://127.0.0.1:1/pre-receive", Token: "t"}) {
		t.Errorf("LoadHook() = %+v, %v", got, err)
	}
	clean(t, map[string]string{"COBRANCH_HOOK_URL": "http://127.0.0.1:1/pre-receive"})
	if _, err := LoadHook(); err == nil {
		t.Error("LoadHook() without a token succeeded")
	}
}

func TestSizeDecode(t *testing.T) {
	tests := []struct {
		value   string
		want    Size
		wantErr bool
	}{
		{value: "1048576", want: 1 << 20},
		{value: "512Ki", want: 512 << 10},
		{value: "10Gi", want: 10 << 30},
		{value: " 2Ti ", want: 2 << 40},
		{value: "8388607Ti", want: 8388607 << 40},
		{value: "8388608Ti", wantErr: true},
		{value: "0", wantErr: true},
		{value: "-1Gi", wantErr: true},
		{value: "1.5Gi", wantErr: true},
		{value: "10G", wantErr: true},
		{value: "Gi", wantErr: true},
		{value: "", wantErr: true},
	}
	for _, tt := range tests {
		var got Size
		if err := got.Decode(tt.value); (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("Decode(%q) = %d, %v, want %d", tt.value, got, err, tt.want)
		}
	}
}

func TestQuotaDecode(t *testing.T) {
	tests := []struct {
		value   string
		want    *int64
		wantErr bool
	}{
		{value: "0", want: ptr[int64](0)},
		{value: " 0 ", want: ptr[int64](0)},
		{value: "1Gi", want: ptr[int64](1 << 30)},
		{value: "1073741824", want: ptr[int64](1 << 30)},
		{value: "-1", wantErr: true},
		{value: "0Gi", wantErr: true},
		{value: "1GB", wantErr: true},
		{value: "", wantErr: true},
	}
	for _, tt := range tests {
		var got Quota
		if err := got.Decode(tt.value); (err != nil) != tt.wantErr || !reflect.DeepEqual(got.Bytes, tt.want) {
			t.Errorf("Decode(%q) = %v, %v, want %v", tt.value, got.Bytes, err, tt.want)
		}
	}
}

// ptr points at v.
func ptr[T any](v T) *T { return &v }

func TestLoadAgent(t *testing.T) {
	needed := map[string]string{"COBRANCH_REST_URL": "http://rest.cobranch.svc:8080/", "COBRANCH_TOKEN_FILE": "/var/run/cobranch/token",
		"COBRANCH_MODEL_PROVIDER": "anthropic", "COBRANCH_MODEL": "test-model", "COBRANCH_MODEL_KEY_FILE": "/var/run/cobranch/model-key"}
	with := func(extra map[string]string) map[string]string {
		env := maps.Clone(needed)
		maps.Copy(env, extra)
		return env
	}
	tests := []struct {
		name    string
		env     map[string]string
		check   func(Agent) bool
		wantErr string
	}{
		{name: "defaults", env: needed, check: func(c Agent) bool {
			return c.REST.String() == "http://rest.cobranch.svc:8080" && c.TokenFile == "/var/run/cobranch/token" && c.ModelProvider == "anthropic" &&
				c.Model == "test-model" && c.ModelKeyFile == "/var/run/cobranch/model-key" && c.ModelURL.URL == nil && c.ModelMaxTokens == 8192 &&
				c.Workspace == "/workspace" && c.MaxTurns == 200 && c.ShellTimeout == 10*time.Minute
		}},
		{name: "a proxy and limits", env: with(map[string]string{"COBRANCH_MODEL_URL": "https://models.example.com/anthropic", "COBRANCH_MODEL_MAX_TOKENS": "32000",
			"COBRANCH_MAX_TURNS": "50", "COBRANCH_SHELL_TIMEOUT": "2m", "COBRANCH_WORKSPACE": "/work"}), check: func(c Agent) bool {
			return c.ModelURL.String() == "https://models.example.com/anthropic" && c.ModelMaxTokens == 32000 && c.MaxTurns == 50 &&
				c.ShellTimeout == 2*time.Minute && c.Workspace == "/work"
		}},
		{name: "a proxy that adds the key", env: map[string]string{"COBRANCH_REST_URL": "http://rest.cobranch.svc:8080/", "COBRANCH_TOKEN_FILE": "/t",
			"COBRANCH_MODEL_PROVIDER": "anthropic", "COBRANCH_MODEL": "test-model", "COBRANCH_MODEL_URL": "http://127.0.0.1:8090"}, check: func(c Agent) bool {
			return c.ModelKeyFile == "" && c.ModelURL.String() == "http://127.0.0.1:8090"
		}},
		{name: "nothing", env: map[string]string{},
			wantErr: "the agent takes COBRANCH_MODEL, COBRANCH_MODEL_KEY_FILE, COBRANCH_MODEL_PROVIDER, COBRANCH_REST_URL, COBRANCH_TOKEN_FILE"},
		{name: "no turns", env: with(map[string]string{"COBRANCH_MAX_TURNS": "0"}), wantErr: "COBRANCH_MODEL_MAX_TOKENS, COBRANCH_MAX_TURNS and COBRANCH_SHELL_TIMEOUT are more than 0"},
		{name: "a URL that isn't one", env: with(map[string]string{"COBRANCH_REST_URL": "rest:8080"}), wantErr: "reading the agent's configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadAgent()
			if tt.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Errorf("LoadAgent() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !tt.check(got) {
				t.Errorf("LoadAgent() = %+v, %v", got, err)
			}
		})
	}
}

func TestLoadModelProxy(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    ModelProxy
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{"COBRANCH_MODEL_PROVIDER": "google", "COBRANCH_MODEL": "test-model", "COBRANCH_MODEL_KEY_FILE": "/cobranch/key/key",
			"COBRANCH_REST_URL": "http://rest:8080", "COBRANCH_TOKEN_FILE": "/cobranch/token/token"},
			want: ModelProxy{HTTPAddr: "127.0.0.1:8090", ModelProvider: "google", Model: "test-model", ModelKeyFile: "/cobranch/key/key",
				REST: mustURL(t, "http://rest:8080"), TokenFile: "/cobranch/token/token", ShutdownTimeout: 5 * time.Second}},
		{name: "no key", env: map[string]string{"COBRANCH_MODEL_PROVIDER": "google", "COBRANCH_MODEL": "test-model", "COBRANCH_REST_URL": "http://rest:8080",
			"COBRANCH_TOKEN_FILE": "/cobranch/token/token"}, wantErr: true},
		{name: "nowhere to report spend", env: map[string]string{"COBRANCH_MODEL_PROVIDER": "google", "COBRANCH_MODEL": "test-model",
			"COBRANCH_MODEL_KEY_FILE": "/cobranch/key/key", "COBRANCH_TOKEN_FILE": "/cobranch/token/token"}, wantErr: true},
		{name: "no model", env: map[string]string{"COBRANCH_MODEL_PROVIDER": "google", "COBRANCH_MODEL_KEY_FILE": "/cobranch/key/key",
			"COBRANCH_REST_URL": "http://rest:8080", "COBRANCH_TOKEN_FILE": "/cobranch/token/token"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadModelProxy()
			if (err != nil) != tt.wantErr || (!tt.wantErr && !reflect.DeepEqual(got, tt.want)) {
				t.Errorf("LoadModelProxy() = %+v, %v", got, err)
			}
		})
	}
}

func TestLoadMCPServer(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    MCPServer
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{"COBRANCH_REST_URL": "http://rest"},
			want: MCPServer{HTTPAddr: ":8080", REST: mustURL(t, "http://rest"), ShutdownTimeout: 20 * time.Second}},
		{name: "with a Git server", env: map[string]string{"COBRANCH_REST_URL": "http://rest", "COBRANCH_GIT_URL": "https://git.example.com/"},
			want: MCPServer{HTTPAddr: ":8080", REST: mustURL(t, "http://rest"), Git: mustURL(t, "https://git.example.com"), ShutdownTimeout: 20 * time.Second}},
		{name: "with the Admin server", env: map[string]string{"COBRANCH_REST_URL": "http://rest", "COBRANCH_ADMIN_URL": "http://admin"},
			want: MCPServer{HTTPAddr: ":8080", REST: mustURL(t, "http://rest"), Admin: mustURL(t, "http://admin"), ShutdownTimeout: 20 * time.Second}},
		{name: "no REST API to call", env: map[string]string{}, wantErr: true},
		{name: "an empty REST URL", env: map[string]string{"COBRANCH_REST_URL": ""}, wantErr: true},
		{name: "an Admin URL that isn't one", env: map[string]string{"COBRANCH_REST_URL": "http://rest", "COBRANCH_ADMIN_URL": "admin"}, wantErr: true},
		{name: "a Git URL that isn't one", env: map[string]string{"COBRANCH_REST_URL": "http://rest", "COBRANCH_GIT_URL": "git"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadMCPServer()
			if (err != nil) != tt.wantErr || (!tt.wantErr && !reflect.DeepEqual(got, tt.want)) {
				t.Errorf("LoadMCPServer() = %+v, %v", got, err)
			}
		})
	}
}

func TestLoadMirrorWorker(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		check   func(MirrorWorker) bool
		wantErr bool
	}{
		{name: "defaults", env: map[string]string{"COBRANCH_DATABASE_URL": "postgres://db/cobranch"}, check: func(c MirrorWorker) bool {
			return c.DatabaseURL == "postgres://db/cobranch" && c.DataDir == "/var/lib/cobranch/mirrors" && c.CacheSize == 10<<30 && c.PollInterval == 2*time.Second &&
				c.ListTimeout == time.Minute && c.PushTimeout == 30*time.Minute && c.RetryMin == 30*time.Second && c.RetryMax == 15*time.Minute &&
				c.ReconcileInterval == 15*time.Minute && len(c.EgressExcept) == 0 && len(c.AllowedCIDRs) == 0 && c.ConsoleURL.URL == nil
		}},
		{name: "the Console's URL, which GitHub mirrors point to", env: map[string]string{"COBRANCH_CONSOLE_URL": "https://Cobranch.example/"},
			check: func(c MirrorWorker) bool { return c.ConsoleURL.String() == "https://cobranch.example" }},
		{name: "a Console URL that isn't one", env: map[string]string{"COBRANCH_CONSOLE_URL": "cobranch.example"}, wantErr: true},
		{name: "the ranges remotes may not be in, and those they may", env: map[string]string{"COBRANCH_JOBS_EGRESS_EXCEPT": "10.0.0.0/8,192.168.0.0/16",
			"COBRANCH_MIRRORS_ALLOWED_CIDRS": "10.20.0.0/16"}, check: func(c MirrorWorker) bool {
			return len(c.EgressExcept) == 2 && len(c.AllowedCIDRs) == 1 && c.AllowedCIDRs[0] == "10.20.0.0/16"
		}},
		{name: "a longest wait shorter than the shortest", env: map[string]string{"COBRANCH_MIRRORS_RETRY_MIN": "1h"}, wantErr: true},
		{name: "a cache size that isn't one", env: map[string]string{"COBRANCH_MIRRORS_CACHE_SIZE": "lots"}, wantErr: true},
		{name: "no time between a mirror's checks", env: map[string]string{"COBRANCH_MIRRORS_RECONCILE_INTERVAL": "0s"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadMirrorWorker()
			if (err != nil) != tt.wantErr || (!tt.wantErr && !tt.check(got)) {
				t.Errorf("LoadMirrorWorker() = %+v, %v", got, err)
			}
		})
	}
}
