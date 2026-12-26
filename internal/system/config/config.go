// Package config reads the workloads' configuration from environment variables, the only configuration Cobranch reads.
// The Helm chart renders them.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Prefix starts every variable's name: COBRANCH_HTTP_ADDR, COBRANCH_BLOB_URL and so on.
const Prefix = "COBRANCH"

// URLs are the workloads' public URLs, as the browser sees them: where the Console's pages find each API, and
// together, the hosts the session cookie is set for. A server lets the Console's pages call it from its origin (CORS);
// the Admin server, the Back-office's. An empty URL is a workload that has none.
type URLs struct {
	Console    URL `envconfig:"CONSOLE_URL"`
	REST       URL `envconfig:"REST_URL"`
	GraphQL    URL `envconfig:"GRAPHQL_URL"`
	Auth       URL `envconfig:"AUTH_URL"`
	Admin      URL `envconfig:"ADMIN_URL"`
	BackOffice URL `envconfig:"BACK_OFFICE_URL"`
}

// All lists the URLs that are set.
func (u URLs) All() []*url.URL {
	var all []*url.URL
	for _, each := range []URL{u.Console, u.REST, u.GraphQL, u.Auth, u.Admin, u.BackOffice} {
		if each.URL != nil {
			all = append(all, each.URL)
		}
	}
	return all
}

// URL is an absolute http or https URL read from a variable, or nil when the variable is empty.
type URL struct {
	*url.URL
}

// Decode reads value, an absolute http or https URL, whose host is lowercased and whose trailing slash is dropped. An
// empty value is no URL.
func (u *URL) Decode(value string) error {
	if value == "" {
		u.URL = nil
		return nil
	}
	parsedURL, err := url.Parse(value)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return fmt.Errorf("%q is not an absolute http or https URL of a host and a path", value)
	}
	parsedURL.Host = strings.ToLower(parsedURL.Host)
	parsedURL.Path = strings.TrimSuffix(parsedURL.Path, "/")
	parsedURL.RawPath = ""
	u.URL = parsedURL
	return nil
}

// Origin is the URL's origin, its scheme and host, or "" without a URL.
func (u URL) Origin() string {
	if u.URL == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Server configures the servers that serve an API: rest-server, graphql-server and admin-server.
type Server struct {
	// HTTPAddr is the address the server listens on.
	HTTPAddr string `envconfig:"HTTP_ADDR" default:":8080"`
	// DatabaseURL is PostgreSQL's connection URL. When empty, pgx reads libpq's variables (PGHOST, PGPASSWORD and so
	// on), as the chart sets them for its own PostgreSQL.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// ShutdownTimeout bounds how long the server waits for requests in flight once asked to stop. It must end before
	// the pod's grace period does.
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
	URLs
	// SignUpSettings are the Admin server's, which shows those the values set as locked.
	SignUpSettings
	// Providers are the values' identity providers, without their secrets: the Admin server's, which shows them.
	Providers Providers `envconfig:"AUTH_PROVIDERS"`
	// SecretsKey seals the secrets the servers keep: the Back-office's providers' client secrets, the Admin server's,
	// and the organizations' and repositories' secrets, the REST and GraphQL servers'.
	SecretsKey string `envconfig:"SECRETS_KEY"`
	// GitInternalURL is the Git server's internal port, where the REST and GraphQL servers read repositories' trees
	// and files; empty, as in an installation without a Git server, those reads answer 503.
	GitInternalURL URL `envconfig:"GIT_INTERNAL_URL"`
	// GitURL is the Git server's public URL, where Git clients clone, fetch and push: the REST server answers each Git
	// credential with its repository's Git URL under it, and empty, as in an installation without a Git server, makes
	// none (503).
	GitURL URL `envconfig:"GIT_URL"`
	// GitSSHURL is the Git server's SSH address, such as ssh://git@git.cobranch.example.com, which the REST server
	// answers as where Git clients reach it over SSH; empty, as in an installation whose Git server serves no SSH,
	// answers none.
	GitSSHURL string `envconfig:"GIT_SSH_URL"`
	// Limits are the organizations, repositories and Git data the values allow.
	Limits
	// RunLogs are where the REST and GraphQL servers read runs' logs.
	RunLogs
	// Visitors are what visitors may ask of the REST and GraphQL servers.
	Visitors
	// ModelCatalogURL is where the Admin server syncs the model catalog from when an administrator asks: LiteLLM's
	// file, by default on GitHub; empty, it syncs none.
	ModelCatalogURL URL `envconfig:"MODEL_CATALOG_URL"`
}

// Visitors are how much a visitor, a caller who holds nothing of their own where they read a public organization or
// repository, may ask of each REST and GraphQL server replica a minute from one address, and how a server reads that
// address.
type Visitors struct {
	// RequestsPerMinute are the requests an address makes a minute, and CostlyReadsPerMinute those of them that are
	// costly reads, such as diffs, blame and runs' logs: each a minute's worth at once, then at that rate; 0 limits none.
	RequestsPerMinute    int `envconfig:"VISITORS_REQUESTS_PER_MINUTE" default:"300"`
	CostlyReadsPerMinute int `envconfig:"VISITORS_COSTLY_READS_PER_MINUTE" default:"30"`
	// TrustedProxyCount is how many proxies in front of the servers append the address they saw to X-Forwarded-For,
	// such as 1 behind a load balancer: the outermost one's is the visitor's. 0 reads the connection's.
	TrustedProxyCount int `envconfig:"VISITORS_TRUSTED_PROXY_COUNT"`
}

// check refuses a number below 0.
func (v Visitors) check() error {
	switch {
	case v.RequestsPerMinute < 0:
		return fmt.Errorf("COBRANCH_VISITORS_REQUESTS_PER_MINUTE is %d: a limit is 0, for none, or more", v.RequestsPerMinute)
	case v.CostlyReadsPerMinute < 0:
		return fmt.Errorf("COBRANCH_VISITORS_COSTLY_READS_PER_MINUTE is %d: a limit is 0, for none, or more", v.CostlyReadsPerMinute)
	case v.TrustedProxyCount < 0:
		return fmt.Errorf("COBRANCH_VISITORS_TRUSTED_PROXY_COUNT is %d: a count is 0 or more", v.TrustedProxyCount)
	}
	return nil
}

// RunLogs are where the REST and GraphQL servers read runs' logs: an ended run's from the object store, where the
// controller keeps them, a running run's from its pod. They keep the files artifacts are in that store too.
type RunLogs struct {
	// BlobURL names the object store, as the controller's does.
	BlobURL string `envconfig:"BLOB_URL"`
	// BlobMoveFromURL names the store objects move from, as the Git server's.
	BlobMoveFromURL string `envconfig:"BLOB_MOVE_FROM_URL"`
	// JobsPods is whether runs execute pods, whose logs the servers then read from the cluster they run in, in the job
	// namespaces JobsNamespacePrefix starts; JobsLogsMaxBytes is the most of each container's log they read.
	JobsPodsEnabled     bool   `envconfig:"JOBS_PODS_ENABLED"`
	JobsNamespacePrefix string `envconfig:"JOBS_NAMESPACE_PREFIX"`
	JobsLogsMaxBytes    Size   `envconfig:"JOBS_LOGS_MAX_BYTES" default:"10Mi"`
	// JobsArtifactsMaxSize is the largest artifact a run may keep.
	JobsArtifactsMaxSize Size `envconfig:"JOBS_ARTIFACTS_MAX_SIZE" default:"10Gi"`
	ArtifactsRetention
}

// ArtifactsRetention is how long the store keeps runs' artifacts: maintenance deletes them after, the servers show
// when, and the Git server refuses a file that asks for longer.
type ArtifactsRetention struct {
	// JobsArtifactsRetention keeps an artifact whose job names no retention; 0, unset, keeps it.
	JobsArtifactsRetention time.Duration `envconfig:"JOBS_ARTIFACTS_RETENTION"`
	// JobsArtifactsMaxRetention is the longest a job may name; 0, unset, is JobsArtifactsRetention.
	JobsArtifactsMaxRetention time.Duration `envconfig:"JOBS_ARTIFACTS_MAX_RETENTION"`
}

// MaxArtifactRetention is the longest a job may keep an artifact: 0 when nothing bounds it.
func (a ArtifactsRetention) MaxArtifactRetention() time.Duration {
	return cmp.Or(a.JobsArtifactsMaxRetention, a.JobsArtifactsRetention)
}

func (a ArtifactsRetention) check() error {
	switch {
	case a.JobsArtifactsRetention < 0:
		return fmt.Errorf("COBRANCH_JOBS_ARTIFACTS_RETENTION is %s: a retention is 0, to keep the artifacts, or more", a.JobsArtifactsRetention)
	case a.JobsArtifactsMaxRetention < 0:
		return fmt.Errorf("COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION is %s: a retention is 0, for COBRANCH_JOBS_ARTIFACTS_RETENTION, or more", a.JobsArtifactsMaxRetention)
	case a.JobsArtifactsMaxRetention > 0 && (a.JobsArtifactsRetention == 0 || a.JobsArtifactsRetention > a.JobsArtifactsMaxRetention):
		return fmt.Errorf("COBRANCH_JOBS_ARTIFACTS_RETENTION is %s and COBRANCH_JOBS_ARTIFACTS_MAX_RETENTION %s: the default can't be longer than the longest, and 0 keeps the artifacts",
			a.JobsArtifactsRetention, a.JobsArtifactsMaxRetention)
	}
	return nil
}

// Limits are the limits the chart's values set: nil where they set none, which leaves it to the Back-office, else to
// the built-in default. 0 caps nothing.
type Limits struct {
	// OrganizationsPerUser caps the organizations a user creates for themselves.
	OrganizationsPerUser *int64 `envconfig:"LIMITS_ORGANIZATIONS_PER_USER"`
	// RepositoriesPerOrganization caps an organization's repositories.
	RepositoriesPerOrganization *int64 `envconfig:"LIMITS_REPOSITORIES_PER_ORGANIZATION"`
	// GitDataPerOrganization caps the bytes of Git data an organization stores, such as 1Gi.
	GitDataPerOrganization Quota `envconfig:"LIMITS_GIT_DATA_PER_ORGANIZATION"`
	// ArtifactsPerOrganization caps the bytes of every version of an organization's artifacts, such as 5Gi.
	ArtifactsPerOrganization Quota `envconfig:"LIMITS_ARTIFACTS_PER_ORGANIZATION"`
	// ArtifactFileSize caps the bytes of one file added to an issue, such as 100Mi.
	ArtifactFileSize Quota `envconfig:"LIMITS_ARTIFACT_FILE_SIZE"`
	// RunArtifactsPerOrganization caps the bytes of run artifacts an organization keeps, such as 20Gi.
	RunArtifactsPerOrganization Quota `envconfig:"LIMITS_RUN_ARTIFACTS_PER_ORGANIZATION"`
	// RunArtifactsTotal caps the bytes of run artifacts the organizations keep together, such as 200Gi.
	RunArtifactsTotal Quota `envconfig:"LIMITS_RUN_ARTIFACTS_TOTAL"`
}

// check refuses a limit below 0.
func (l Limits) check() error {
	switch {
	case l.OrganizationsPerUser != nil && *l.OrganizationsPerUser < 0:
		return fmt.Errorf("COBRANCH_LIMITS_ORGANIZATIONS_PER_USER is %d: a limit is 0, for none, or more", *l.OrganizationsPerUser)
	case l.RepositoriesPerOrganization != nil && *l.RepositoriesPerOrganization < 0:
		return fmt.Errorf("COBRANCH_LIMITS_REPOSITORIES_PER_ORGANIZATION is %d: a limit is 0, for none, or more", *l.RepositoriesPerOrganization)
	}
	return nil
}

// SignUpSettings are the sign-up settings the chart's values give. Each they leave unset is the Back-office's, kept in
// the database.
type SignUpSettings struct {
	// SignUp is the sign-up policy: anyone, domains or invited; empty, the Back-office's.
	SignUpPolicy string `envconfig:"AUTH_SIGN_UP_POLICY"`
	// SignUpDomains are the email domains the domains policy admits.
	SignUpDomains []string `envconfig:"AUTH_SIGN_UP_DOMAINS"`
	// SelfServe grants every new user Installation user, which creates organizations; unset, the Back-office's.
	SelfServe *bool `envconfig:"ORGANIZATIONS_SELF_SERVE"`
}

// LoadServer reads a server's configuration through lookup.
func LoadServer(lookup Lookup) (Server, error) {
	var c Server
	if err := Read(lookup, &c); err != nil {
		return Server{}, fmt.Errorf("reading the server's configuration from the COBRANCH_ variables: %w", err)
	}
	lower(c.SignUpDomains)
	if err := c.Limits.check(); err != nil {
		return Server{}, err
	}
	if err := checkSSHURL(c.GitSSHURL); err != nil {
		return Server{}, err
	}
	if err := errors.Join(c.Visitors.check(), c.ArtifactsRetention.check()); err != nil {
		return Server{}, err
	}
	return c, nil
}

// checkSSHURL refuses COBRANCH_GIT_SSH_URL unless it is empty or an ssh URL of a host, such as
// ssh://git@git.cobranch.example.com:2222.
func checkSSHURL(value string) error {
	if value == "" {
		return nil
	}
	parsedURL, err := url.Parse(value)
	if err != nil || parsedURL.Scheme != "ssh" || parsedURL.Host == "" {
		return fmt.Errorf("COBRANCH_GIT_SSH_URL %q is not an ssh URL of a host", value)
	}
	return nil
}

// Provider is an identity provider, as the chart's values describe it in COBRANCH_AUTH_PROVIDERS. Its client secret
// comes from COBRANCH_AUTH_CLIENT_SECRET_<ID>, the ID in capitals with dashes as underscores.
type Provider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Issuer is the provider's issuer URL; Preset names a known provider's instead (google).
	Issuer string `json:"issuer"`
	Preset string `json:"preset"`
	// ClientID is read from clientId too, its key before: encoding/json matches keys whatever their case.
	ClientID     string `json:"clientID"`
	ClientSecret string `json:"-"`
}

// providerID is what a provider's ID may look like: it names the provider in URLs, the database and a variable.
var providerID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Providers is the list of identity providers, read from JSON.
type Providers []Provider

// Decode reads the providers from a JSON list; an empty value is none.
func (p *Providers) Decode(value string) error {
	*p = nil
	if value == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(value), p); err != nil {
		return fmt.Errorf("the providers are not a JSON list: %w", err)
	}
	seen := map[string]bool{}
	for _, each := range *p {
		if !providerID.MatchString(each.ID) {
			return fmt.Errorf("provider ID %q: lowercase letters, digits and dashes, 32 at most", each.ID)
		}
		if seen[each.ID] {
			return fmt.Errorf("provider %q is listed twice", each.ID)
		}
		seen[each.ID] = true
	}
	return nil
}

// SecretVariable names the variable that holds provider id's client secret.
func SecretVariable(id string) string {
	return Prefix + "_AUTH_CLIENT_SECRET_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
}

// AuthServer configures auth-server, which signs people in.
type AuthServer struct {
	HTTPAddr        string        `envconfig:"HTTP_ADDR" default:":8080"`
	DatabaseURL     string        `envconfig:"DATABASE_URL"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
	URLs
	// Providers are the identity providers, each with its client secret from its own variable.
	Providers Providers `envconfig:"AUTH_PROVIDERS"`
	SignUpSettings
	// SecretsKey opens the Back-office's providers' client secrets; without one, only the values' providers sign in.
	SecretsKey string `envconfig:"SECRETS_KEY"`
	// Admins are the first administrators' emails.
	Admins []string `envconfig:"AUTH_ADMINS"`
	// Seed lets the demo data's users sign in without a provider: demo installations only.
	Seed bool `envconfig:"SEED"`
	// MCP is the MCP server's public URL, the resource apps ask tokens for; empty in an installation without one.
	MCP URL `envconfig:"MCP_URL"`
	// EgressExcept are the address ranges runs may not reach, where no app's client document may be fetched from
	// either.
	EgressExcept []string `envconfig:"JOBS_EGRESS_EXCEPT"`
}

// LoadAuthServer reads auth-server's configuration through lookup. The Console's and the Auth server's own URL
// are required: it sends browsers to the one and providers send them back to the other.
func LoadAuthServer(lookup Lookup) (AuthServer, error) {
	var c AuthServer
	if err := Read(lookup, &c); err != nil {
		return AuthServer{}, fmt.Errorf("reading auth-server's configuration from the COBRANCH_ variables: %w", err)
	}
	if c.Console.URL == nil || c.Auth.URL == nil {
		return AuthServer{}, fmt.Errorf("auth-server needs %s_CONSOLE_URL and %s_AUTH_URL", Prefix, Prefix)
	}
	for i, p := range c.Providers {
		secret, ok := lookup(SecretVariable(p.ID))
		if !ok || secret == "" {
			return AuthServer{}, fmt.Errorf("provider %q has no client secret: set %s", p.ID, SecretVariable(p.ID))
		}
		c.Providers[i].ClientSecret = secret
	}
	lower(c.SignUpDomains)
	lower(c.Admins)
	return c, nil
}

func lower(values []string) {
	for i, v := range values {
		values[i] = strings.ToLower(strings.TrimSpace(v))
	}
}

// Migrate configures the migrate Job.
type Migrate struct {
	// DatabaseURL is PostgreSQL's connection URL, as the servers'.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// Seed adds the demo data (db/seeds) after migrating the schema: for demo installations only, never a real one.
	Seed bool `envconfig:"SEED"`
}

// LoadMigrate reads the migrate Job's configuration through lookup.
func LoadMigrate(lookup Lookup) (Migrate, error) {
	var c Migrate
	if err := Read(lookup, &c); err != nil {
		return Migrate{}, fmt.Errorf("reading the migrate Job's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// Maintenance configures the maintenance CronJob, which deletes what expired and, given CompactAt, compacts the
// repositories' packs and deletes those nobody lists any more.
type Maintenance struct {
	// DatabaseURL is PostgreSQL's connection URL, as the servers'.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// BlobURL names the object store, as the Git server's.
	BlobURL string `envconfig:"BLOB_URL"`
	// BlobMoveFromURL names the store objects move from, as the Git server's; maintenance copies it over each run.
	BlobMoveFromURL string `envconfig:"BLOB_MOVE_FROM_URL"`
	// BlobRetiredURL names a store objects moved from, as BlobURL names one, once the move is over: each run deletes
	// from it what BlobRetiredDeletes names.
	BlobRetiredURL string `envconfig:"BLOB_RETIRED_URL"`
	// BlobRetiredDeletes is what each run deletes from it: identical, each object BlobURL's store holds with the same
	// size and MD5; unreferenced, those and each it lacks that nothing needs; none, nothing, counting what they would.
	BlobRetiredDeletes string `envconfig:"BLOB_RETIRED_DELETES" default:"identical"`
	// GitDataDir holds the throwaway repositories it compacts in.
	GitDataDir string `envconfig:"GIT_DATA_DIR" default:"/var/lib/cobranch/git"`
	// CompactAt is how many active packs make a repository due for compaction, 2 or more; 0, unset, leaves every pack
	// alone, as in an installation whose Git servers each keep their packs on a disk of their own.
	CompactMinPacks int `envconfig:"GIT_COMPACT_MIN_PACKS"`
	// LogsRetention is how long the store keeps runs' logs after the controller archived them; 0, unset, keeps them.
	LogsRetention time.Duration `envconfig:"JOBS_LOGS_RETENTION"`
	// JobsPodsEnabled is whether runs execute pods, whose artifacts maintenance then deletes once they expire.
	JobsPodsEnabled bool `envconfig:"JOBS_PODS_ENABLED"`
	ArtifactsRetention
	// ModelCatalogURL is where each run syncs the model catalog from: LiteLLM's file, by default on GitHub; empty, it
	// syncs none.
	ModelCatalogURL URL `envconfig:"MODEL_CATALOG_URL"`
}

// LoadMaintenance reads the maintenance CronJob's configuration through lookup.
func LoadMaintenance(lookup Lookup) (Maintenance, error) {
	var c Maintenance
	if err := Read(lookup, &c); err != nil {
		return Maintenance{}, fmt.Errorf("reading the maintenance job's configuration from the COBRANCH_ variables: %w", err)
	}
	if c.CompactMinPacks != 0 && c.CompactMinPacks < 2 {
		return Maintenance{}, fmt.Errorf("COBRANCH_GIT_COMPACT_MIN_PACKS is %d: compacting takes 2 packs or more", c.CompactMinPacks)
	}
	if c.LogsRetention < 0 {
		return Maintenance{}, fmt.Errorf("COBRANCH_JOBS_LOGS_RETENTION is %s: a retention is 0, to keep the logs, or more", c.LogsRetention)
	}
	if !slices.Contains([]string{"identical", "unreferenced", "none"}, c.BlobRetiredDeletes) {
		return Maintenance{}, fmt.Errorf("COBRANCH_BLOB_RETIRED_DELETES is %q: it is identical, unreferenced or none", c.BlobRetiredDeletes)
	}
	if c.BlobRetiredURL != "" && c.BlobMoveFromURL != "" {
		return Maintenance{}, errors.New("COBRANCH_BLOB_RETIRED_URL and COBRANCH_BLOB_MOVE_FROM_URL are both set: finish the move before deleting from a store")
	}
	if err := c.check(); err != nil {
		return Maintenance{}, err
	}
	return c, nil
}

// Backup configures the backup CronJob, which writes the whole installation to an object store
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/backups.mdx).
type Backup struct {
	// DatabaseURL is PostgreSQL's connection URL, as the servers'; empty leaves pg_dump to read libpq's variables.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// BlobURL names the installation's object store, as the Git server's: a backup copies its objects unless it is
	// the database, whose dump holds them.
	BlobURL string `envconfig:"BLOB_URL"`
	// BlobMoveFromURL names the store objects move from, as the Git server's: a backup copies what either holds.
	BlobMoveFromURL string `envconfig:"BLOB_MOVE_FROM_URL"`
	// BackupURL names the object store backups go to, as a Go Cloud URL: s3://, gs://, azblob:// or file://.
	BackupURL string `envconfig:"BACKUP_URL" required:"true"`
	// PgDumpPath is pg_dump's; empty finds it on the PATH.
	PgDumpPath string `envconfig:"BACKUP_PG_DUMP_PATH"`
}

// LoadBackup reads the backup CronJob's configuration through lookup.
func LoadBackup(lookup Lookup) (Backup, error) {
	var c Backup
	if err := Read(lookup, &c); err != nil {
		return Backup{}, fmt.Errorf("reading the backup job's configuration from the COBRANCH_ variables: %w", err)
	}
	if strings.HasPrefix(c.BackupURL, "postgres") {
		return Backup{}, errors.New("COBRANCH_BACKUP_URL names a database: backups go to a bucket or a directory, apart from what they back up")
	}
	for _, store := range []string{c.BlobURL, c.BlobMoveFromURL} {
		if sameStore(c.BackupURL, store) {
			return Backup{}, errors.New("COBRANCH_BACKUP_URL names the object store it backs up: each backup would copy the ones before it")
		}
	}
	return c, nil
}

// sameStore tells whether backupURL names the object store at storeURL or a part of it: the same bucket, whatever the
// prefix, or the same directory or one inside it. URLs that don't parse name no store.
func sameStore(backupURL, storeURL string) bool {
	backup, backupErr := url.Parse(backupURL)
	store, storeErr := url.Parse(storeURL)
	if backupErr != nil || storeErr != nil || storeURL == "" || backup.Scheme != store.Scheme || backup.Host != store.Host {
		return false
	}
	if backup.Scheme != "file" {
		return true
	}
	storePath := strings.TrimSuffix(path.Clean(store.Path), "/") + "/"
	return strings.HasPrefix(strings.TrimSuffix(path.Clean(backup.Path), "/")+"/", storePath)
}

// GitServer configures git-server, which serves Git's smart HTTP protocol.
type GitServer struct {
	HTTPAddr string `envconfig:"HTTP_ADDR" default:":8080"`
	// DatabaseURL is PostgreSQL's connection URL, as the servers'.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// BlobURL names the object store, which holds the packs: empty or postgres:// for the database's large objects,
	// s3://, gs:// or azblob:// for a cloud's bucket, file:// for a directory.
	BlobURL string `envconfig:"BLOB_URL"`
	// BlobMoveFrom names the store objects move from, in BlobURL's terms, while an installation moves them to BlobURL's;
	// empty when nothing moves. Reads fall back to it, and deletes reach it too.
	BlobMoveFromURL string `envconfig:"BLOB_MOVE_FROM_URL"`
	// DataDir holds the pack cache and the throwaway repositories, on one filesystem.
	DataDir string `envconfig:"GIT_DATA_DIR" default:"/var/lib/cobranch/git"`
	// CacheSize is how much of the bucket's packs the pod keeps, such as 10Gi.
	CacheSize Size `envconfig:"GIT_CACHE_SIZE" default:"10Gi"`
	// MaxPushSize is the largest pack a push may send, such as 2Gi.
	MaxPushSize Size `envconfig:"GIT_MAX_PUSH_SIZE" default:"2Gi"`
	// SSHAddr is where it also serves Git over SSH, such as :2222; empty, it serves HTTPS alone.
	SSHAddr string `envconfig:"GIT_SSH_ADDR"`
	// SSHHostKey is the private key, in PEM, that SSH clients know the server by; SSHAddr needs it.
	SSHHostKey string `envconfig:"GIT_SSH_HOST_KEY"`
	// InternalAddr is where it serves the internal call, the REST and GraphQL servers' reads of trees and files, on a
	// port no route names.
	InternalAddr    string        `envconfig:"GIT_INTERNAL_ADDR" default:":8081"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
	// SecretsKey opens the organizations' stored secrets, whose values a push to a public repository must not hold;
	// without one, pushes to the public repositories of an organization that stores any are refused.
	SecretsKey string `envconfig:"SECRETS_KEY"`
	// Limits are the API servers', of which the Git server holds pushes to the Git data's.
	Limits
	ArtifactsRetention
}

// LoadGitServer reads git-server's configuration through lookup.
func LoadGitServer(lookup Lookup) (GitServer, error) {
	var c GitServer
	if err := Read(lookup, &c); err != nil {
		return GitServer{}, fmt.Errorf("reading git-server's configuration from the COBRANCH_ variables: %w", err)
	}
	if c.SSHAddr != "" && c.SSHHostKey == "" {
		return GitServer{}, errors.New("COBRANCH_GIT_SSH_ADDR needs COBRANCH_GIT_SSH_HOST_KEY, the private key SSH clients know the server by")
	}
	if err := errors.Join(c.Limits.check(), c.ArtifactsRetention.check()); err != nil {
		return GitServer{}, err
	}
	return c, nil
}

// PushWorker configures push-worker, which processes the pushes the Git server recorded.
type PushWorker struct {
	HTTPAddr string `envconfig:"HTTP_ADDR" default:":8080"`
	// DatabaseURL is PostgreSQL's connection URL, as the servers'.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// PollInterval is how often it looks for waiting pushes without being woken, in case it missed a notification.
	PollInterval    time.Duration `envconfig:"PUSH_POLL_INTERVAL" default:"30s"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
}

// LoadPushWorker reads push-worker's configuration through lookup.
func LoadPushWorker(lookup Lookup) (PushWorker, error) {
	var c PushWorker
	if err := Read(lookup, &c); err != nil {
		return PushWorker{}, fmt.Errorf("reading push-worker's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// MirrorWorker configures mirror-worker, which syncs repositories' mirrors to their remotes.
type MirrorWorker struct {
	HTTPAddr string `envconfig:"HTTP_ADDR" default:":8080"`
	// DatabaseURL is PostgreSQL's connection URL, as the servers'.
	DatabaseURL string `envconfig:"DATABASE_URL"`
	// BlobURL and BlobMoveFromURL name the object store that holds the packs, as the Git server's do.
	BlobURL         string `envconfig:"BLOB_URL"`
	BlobMoveFromURL string `envconfig:"BLOB_MOVE_FROM_URL"`
	// SecretsKey opens the secrets mirrors sign in to their remotes with; without one, every sync fails.
	SecretsKey string `envconfig:"SECRETS_KEY"`
	// DataDir holds the pack cache and the throwaway repositories it pushes from, on one filesystem.
	DataDir string `envconfig:"MIRRORS_DATA_DIR" default:"/var/lib/cobranch/mirrors"`
	// CacheSize is how much of the bucket's packs the pod keeps, such as 10Gi.
	CacheSize Size `envconfig:"MIRRORS_CACHE_SIZE" default:"10Gi"`
	// PollInterval is how often it looks for a mirror that is due.
	PollInterval time.Duration `envconfig:"MIRRORS_POLL_INTERVAL" default:"2s"`
	// ListTimeout and PushTimeout bound a listing of a remote's refs and a push to it.
	ListTimeout time.Duration `envconfig:"MIRRORS_LIST_TIMEOUT" default:"1m"`
	PushTimeout time.Duration `envconfig:"MIRRORS_PUSH_TIMEOUT" default:"30m"`
	// RetryMin and RetryMax bound the wait before a failed sync's next attempt, which doubles with each failure.
	RetryMin time.Duration `envconfig:"MIRRORS_RETRY_MIN" default:"30s"`
	RetryMax time.Duration `envconfig:"MIRRORS_RETRY_MAX" default:"15m"`
	// ReconcileInterval is how often a mirror in sync is compared with its remote again.
	ReconcileInterval time.Duration `envconfig:"MIRRORS_RECONCILE_INTERVAL" default:"15m"`
	// ConsoleURL is the Console's public URL, whose page of a repository its GitHub mirrors point to; empty names the
	// repository by its path alone.
	ConsoleURL URL `envconfig:"CONSOLE_URL"`
	// EgressExcept are the address ranges runs may not reach, which mirrors' remotes may not be in either, and
	// AllowedCIDRs the ranges of those where a remote may be all the same: a private Git host's.
	EgressExcept    []string      `envconfig:"JOBS_EGRESS_EXCEPT"`
	AllowedCIDRs    []string      `envconfig:"MIRRORS_ALLOWED_CIDRS"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
}

// LoadMirrorWorker reads mirror-worker's configuration through lookup.
func LoadMirrorWorker(lookup Lookup) (MirrorWorker, error) {
	var c MirrorWorker
	if err := Read(lookup, &c); err != nil {
		return MirrorWorker{}, fmt.Errorf("reading mirror-worker's configuration from the COBRANCH_ variables: %w", err)
	}
	if c.RetryMin <= 0 || c.RetryMax < c.RetryMin {
		return MirrorWorker{}, fmt.Errorf("COBRANCH_MIRRORS_RETRY_MIN is %s and COBRANCH_MIRRORS_RETRY_MAX %s: a wait, and one at least as long", c.RetryMin, c.RetryMax)
	}
	if c.ReconcileInterval <= 0 {
		return MirrorWorker{}, fmt.Errorf("COBRANCH_MIRRORS_RECONCILE_INTERVAL is %s: how long a mirror waits for its next check", c.ReconcileInterval)
	}
	return c, nil
}

// Hook configures git-hook, a push's pre-receive hook, from what its Git server gives receive-pack.
type Hook struct {
	URL   string `envconfig:"HOOK_URL" required:"true"`
	Token string `envconfig:"HOOK_TOKEN" required:"true"`
}

// LoadHook reads git-hook's configuration through lookup.
func LoadHook(lookup Lookup) (Hook, error) {
	var c Hook
	if err := Read(lookup, &c); err != nil {
		return Hook{}, fmt.Errorf("reading git-hook's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// Agent configures agent, the harness that works one task in the task's pod, which the controller starts with these
// variables.
type Agent struct {
	// REST is the REST server's URL as the pod reaches it; the API is under its /v1/.
	REST URL `envconfig:"REST_URL"`
	// Git is the Git server's URL as the pod reaches it, which the harness clones the task's repository from; empty
	// when the installation gives its agents none, when it clones nothing.
	GitURL string `envconfig:"GIT_URL"`
	// MCPURL is the MCP server's URL as the pod reaches it, whose tools the harness offers; empty when the installation
	// runs none.
	MCPURL string `envconfig:"MCP_URL"`
	// TokenFile holds the task's token, which the controller renews in place.
	TokenFile string `envconfig:"TOKEN_FILE"`
	// ModelProvider and Model name the agent's model, and ModelKeyFile holds its provider's API key, which a proxy at
	// ModelURL adds in its place: the task's pod holds the key in its model proxy alone.
	ModelProvider string `envconfig:"MODEL_PROVIDER"`
	Model         string `envconfig:"MODEL"`
	ModelKeyFile  string `envconfig:"MODEL_KEY_FILE"`
	// ModelURL is where the provider's API is when not at its own address, such as a proxy; empty for its own.
	ModelURL URL `envconfig:"MODEL_URL"`
	// ModelMaxTokens is the most tokens a turn may take, for the providers that ask for it.
	ModelMaxTokens int `envconfig:"MODEL_MAX_TOKENS" default:"8192"`
	// Workspace is the directory the task works in.
	Workspace string `envconfig:"WORKSPACE" default:"/workspace"`
	// MaxTurns is the most turns of its model a task takes before it fails.
	MaxTurns int `envconfig:"MAX_TURNS" default:"200"`
	// ShellTimeout is the longest a shell command of the model's runs.
	ShellTimeout time.Duration `envconfig:"SHELL_TIMEOUT" default:"10m"`
}

// LoadAgent reads the agent's configuration through lookup.
func LoadAgent(lookup Lookup) (Agent, error) {
	var c Agent
	if err := Read(lookup, &c); err != nil {
		return Agent{}, fmt.Errorf("reading the agent's configuration from the COBRANCH_ variables: %w", err)
	}
	var missingVariables []string
	for name, value := range map[string]bool{"REST_URL": c.REST.URL != nil, "TOKEN_FILE": c.TokenFile != "", "MODEL_PROVIDER": c.ModelProvider != "",
		"MODEL": c.Model != "", "MODEL_KEY_FILE": c.ModelKeyFile != "" || c.ModelURL.URL != nil} {
		if !value {
			missingVariables = append(missingVariables, Prefix+"_"+name)
		}
	}
	if len(missingVariables) > 0 {
		slices.Sort(missingVariables)
		return Agent{}, fmt.Errorf("the agent takes %s", strings.Join(missingVariables, ", "))
	}
	if c.ModelMaxTokens < 1 || c.MaxTurns < 1 || c.ShellTimeout <= 0 {
		return Agent{}, errors.New("COBRANCH_MODEL_MAX_TOKENS, COBRANCH_MAX_TURNS and COBRANCH_SHELL_TIMEOUT are more than 0")
	}
	return c, nil
}

// ModelProxy configures model-proxy, which runs beside the harness in a task's pod and sends its model's requests on to
// the provider with the provider's key, so that the key stays out of the harness's container, and reports what each
// turn spent to the REST API as the task's token.
type ModelProxy struct {
	// HTTPAddr is where it listens: in the pod alone.
	HTTPAddr string `envconfig:"HTTP_ADDR" default:"127.0.0.1:8090"`
	// ModelProvider names the provider, Model the task's model, the one it sends turns of, and ModelKeyFile holds the
	// provider's API key.
	ModelProvider string `envconfig:"MODEL_PROVIDER" required:"true"`
	Model         string `envconfig:"MODEL" required:"true"`
	ModelKeyFile  string `envconfig:"MODEL_KEY_FILE" required:"true"`
	// REST is the REST server's URL as the pod reaches it, which it reports each turn's spend to, and TokenFile holds
	// the task's token it reports as, which the controller renews in place.
	REST      URL    `envconfig:"REST_URL" required:"true"`
	TokenFile string `envconfig:"TOKEN_FILE" required:"true"`
	// ModelURL is where the provider's API is when not at its own address; empty for its own.
	ModelURL URL `envconfig:"MODEL_URL"`
	// ShutdownTimeout is how long it finishes the requests in flight once told to stop.
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"5s"`
}

// LoadModelProxy reads the model proxy's configuration through lookup.
func LoadModelProxy(lookup Lookup) (ModelProxy, error) {
	var c ModelProxy
	if err := Read(lookup, &c); err != nil {
		return ModelProxy{}, fmt.Errorf("reading the model proxy's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// MCPServer configures mcp-server, which serves Cobranch to Model Context Protocol clients as a client of the REST
// API and the Admin API.
type MCPServer struct {
	// HTTPAddr is the address the server listens on.
	HTTPAddr string `envconfig:"HTTP_ADDR" default:":8080"`
	// REST is the REST server's URL as the server reaches it, which every tool but the Back-office's calls with its
	// caller's credential.
	REST URL `envconfig:"REST_URL" required:"true"`
	// Git is the Git server's public URL, which the server's instructions name as where code is written; empty in an
	// installation without a Git server.
	Git URL `envconfig:"GIT_URL"`
	// Public is the server's own public URL, which apps ask tokens for, and Auth the Auth server's, which issues them:
	// with both, a request without a credential is told where to sign in with OAuth.
	Public URL `envconfig:"MCP_URL"`
	Auth   URL `envconfig:"AUTH_URL"`
	// Admin is the Admin server's URL as the server reaches it, which the Back-office's tools call with their caller's
	// credential; empty in an installation without one, whose server offers no Back-office tools.
	Admin URL `envconfig:"ADMIN_URL"`
	// ShutdownTimeout bounds how long the server waits for requests in flight once asked to stop. It must end before
	// the pod's grace period does.
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
}

// LoadMCPServer reads the MCP server's configuration through lookup.
func LoadMCPServer(lookup Lookup) (MCPServer, error) {
	var c MCPServer
	if err := Read(lookup, &c); err != nil {
		return MCPServer{}, fmt.Errorf("reading the MCP server's configuration from the COBRANCH_ variables: %w", err)
	}
	if c.REST.URL == nil {
		return MCPServer{}, errors.New("COBRANCH_REST_URL is required")
	}
	return c, nil
}

// Size is a number of bytes, written as Kubernetes writes quantities: a number, with Ki, Mi, Gi or Ti after it.
type Size int64

// sizeUnits are the suffixes a Size may carry, and what each multiplies by.
var sizeUnits = []struct {
	suffix string
	factor int64
}{{"Ti", 1 << 40}, {"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10}}

// Decode reads value, such as 10Gi or 1048576.
func (s *Size) Decode(value string) error {
	number, factor := strings.TrimSpace(value), int64(1)
	for _, u := range sizeUnits {
		if trimmed, ok := strings.CutSuffix(number, u.suffix); ok {
			number, factor = trimmed, u.factor
			break
		}
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/factor {
		return fmt.Errorf("%q is not a size, such as 10Gi", value)
	}
	*s = Size(n * factor)
	return nil
}

// Quota is a limit in bytes, written as a Size or as 0, which caps nothing: Bytes is nil while its variable is unset.
type Quota struct {
	Bytes *int64
}

// Decode reads value, such as 1Gi, 1073741824 or 0.
func (q *Quota) Decode(value string) error {
	var n int64
	if strings.TrimSpace(value) != "0" {
		var s Size
		if s.Decode(value) != nil {
			return fmt.Errorf("%q is not a size, such as 1Gi, or 0", value)
		}
		n = int64(s)
	}
	q.Bytes = &n
	return nil
}
