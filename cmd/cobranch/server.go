package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/adminapi"
	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/adapters/graphql"
	"cobranch.dev/internal/adapters/jobcluster"
	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/adapters/models"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/rest"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/overview"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/reviewers"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// api is one of Cobranch's APIs, which a server of its own serves, so that the operator routes and scales each alone.
type api struct {
	// workload names the subcommand and its logs.
	workload string
	// pattern is where the server mounts the API.
	pattern string
	// pages picks the public URL of the pages that call the API, from the workloads': CORS lets them call it, and only
	// they may change something with the session cookie.
	pages func(config.URLs) config.URL
	// handler serves the API for a server built as version, over the domain's services, to pages from the origin
	// pages.
	handler func(version, pages string, s services) http.Handler
	// follows is whether the API follows chats, people's organizations and the Console's live pages, which takes a
	// connection of its own for each, listening for their changes.
	follows bool
	// servesLogs is whether the API reads runs' logs and artifacts that are files, which takes the object store and, for
	// the logs where runs execute pods, the cluster.
	servesLogs bool
}

// services are the domain's services an API serves: sign-in's for the viewer's sessions, the organizations', the
// repositories', their code's, their branches' chats, the organizations' agents, their secrets, webhooks and
// reviewers, the repositories' mirrors, publication checks and artifacts, the organizations' figures and the
// installation's administration.
type services struct {
	sessions       *auth.Service
	organizations  *orgs.Service
	repositories   *repos.Service
	code           *code.Service
	issues         *issues.Service
	chats          *chats.Service
	agents         *agents.Service
	secrets        *secrets.Service
	webhooks       *webhooks.Service
	reviewers      *reviewers.Service
	mirrors        *mirrors.Service
	publication    *publication.Service
	artifacts      *artifacts.Service
	overview       *overview.Service
	idTokens       *idtokens.Service
	administration *admin.Service
	// gitURL is the Git server's public URL, under which the REST API names each Git credential's repository; nil
	// makes none.
	gitURL *url.URL
	// consoleURL and gitSSHURL are where the Console and the Git server over SSH answer, which the REST API names as
	// the installation's; nil and empty name none.
	consoleURL *url.URL
	gitSSHURL  string
	// restURL is where the REST API answers, which it names as upload passwords' address; nil makes none.
	restURL *url.URL
}

func console(u config.URLs) config.URL    { return u.Console }
func backOffice(u config.URLs) config.URL { return u.BackOffice }

var (
	// restServer serves the REST API, at every path but the health endpoints: an unknown one answers a problem.
	restServer = api{workload: "rest-server", pattern: "/", pages: console, follows: true, servesLogs: true, handler: func(version, _ string, s services) http.Handler {
		return rest.NewHandler(version, s.sessions, s.organizations, s.repositories, s.code, s.issues, s.chats, s.agents, s.secrets, s.mirrors, s.publication,
			s.artifacts, s.overview, rest.WithIDTokens(s.idTokens), rest.WithWebhooks(s.webhooks),
			rest.WithReviewers(s.reviewers), rest.WithGitURL(s.gitURL), rest.WithConsoleURL(s.consoleURL), rest.WithGitSSHURL(s.gitSSHURL), rest.WithRESTURL(s.restURL))
	}}
	// graphqlServer serves GraphQL at the root path alone. Like every workload, it serves as if it were alone: the
	// operator mounts it at a host or at a path prefix that the route strips.
	graphqlServer = api{workload: "graphql-server", pattern: "/{$}", pages: console, follows: true, servesLogs: true, handler: func(version, pages string, s services) http.Handler {
		return graphql.NewHandler(version, pages, s.sessions, s.organizations, s.repositories, s.code, s.issues, s.chats, s.agents, s.secrets, s.mirrors, s.publication, s.artifacts, s.overview,
			graphql.WithWebhooks(s.webhooks), graphql.WithReviewers(s.reviewers))
	}}
	// adminServer serves the Admin API, which the Back-office's pages call, at every path but the health endpoints.
	adminServer = api{workload: "admin-server", pattern: "/", pages: backOffice, handler: func(version, _ string, s services) http.Handler {
		return adminapi.NewHandler(version, s.administration)
	}}
)

// runServer serves a and the health endpoints until ctx ends. The server answers its probes from the start and turns
// ready once its stores answer and the migrate Job has brought the schema to the version this build needs. Every
// request's session cookie is resolved first, so the API knows its viewer, and carries the address it came from, which
// a visitor's requests draw on (visitorLimits).
func runServer(ctx context.Context, lookup config.Lookup, logs io.Writer, a api) error {
	version := buildinfo.Version()
	flush, err := telemetry.Setup(ctx, lookup, logs, a.workload, version)
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadServer(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	cookie, err := sessionCookie(cfg.URLs)
	if err != nil {
		return err
	}
	pool, err := postgres.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to the database: %w", err)
	}
	defer pool.Close()
	schema, err := postgres.NewSchema(pool, migrations.FS, migrations.Go...)
	if err != nil {
		return fmt.Errorf("reading the schema's version: %w", err)
	}
	defer func() { _ = schema.Close() }() // holds nothing a server wrote
	domain, closeDomain, err := newServices(ctx, a, cfg, pool)
	if err != nil {
		return err
	}
	defer closeDomain()

	ln, err := server.Listen(ctx, cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}
	pagesOrigin := a.pages(cfg.URLs).Origin()
	handler := server.AllowOrigin([]string{pagesOrigin}, server.Handler(a.pattern,
		server.Authenticate(cookie.Name, domain.sessions, pagesOrigin, server.LimitVisitors(visitorLimits(cfg.Visitors),
			server.LimitStreams(server.NewStreamLimits(streamsPerCaller), a.handler(version, pagesOrigin, domain)))),
		map[string]server.Check{"schema": schema.Check, "database": postgres.Ping(pool)}))
	slog.InfoContext(ctx, "Starting the server", "schemaVersion", schema.Version(), "sessionCookie", cookie.Name)
	if err := server.Serve(ctx, ln, handler, cfg.ShutdownTimeout); err != nil {
		return fmt.Errorf("serving: %w", err)
	}
	return nil
}

// streamsPerCaller is how many streams a caller holds open at once on one replica, such as a running job's log.
const streamsPerCaller = 10

// visitorLimits are the limits v sets on what a visitor asks of the server, by their address.
func visitorLimits(v config.Visitors) *server.VisitorLimits {
	return server.NewVisitorLimits(v.RequestsPerMinute, v.CostlyReadsPerMinute, v.TrustedProxyCount)
}

// newServices builds the domain's services a serves over pool, as cfg configures them, and answers what closes what
// they hold beside pool.
func newServices(ctx context.Context, a api, cfg config.Server, pool *pgxpool.Pool) (services, func(), error) {
	// The servers only read sessions: no provider, and settings that matter at sign-in alone. The Admin server shows
	// the sign-up settings and providers the values give.
	authService := auth.NewService(postgres.NewAuthStore(pool), nil, auth.Settings{})
	orgStore := postgres.NewOrgStore(pool)
	authorizer := auth.NewAuthorizer(orgStore)
	administration, err := adminService(cfg, orgStore, authorizer)
	if err != nil {
		return services{}, nil, err
	}
	box, err := sealer(cfg.SecretsKey)
	if err != nil {
		return services{}, nil, fmt.Errorf("configuring: %w", err)
	}
	quotas := limitsService(pool, cfg.Limits)
	renderer := markdown.New(cfg.Console.URL, cfg.REST.URL).WithReferences(postgres.NewReferenceStore(pool))
	idTokens := idtokens.NewService(postgres.NewIDTokenKeyStore(pool), idTokenSealer(box)).WithIssuers(publicURL(cfg.REST))
	administration.SetIDTokenKeys(idTokens)
	administration.SetModelCatalog(modelCatalogService(cfg.ModelCatalogURL, pool))
	codeService := code.NewService(postgres.NewCodeStore(pool), objects(cfg), renderer, authorizer).WithIDTokens(idTokens)
	artifactService := artifacts.NewService(postgres.NewArtifactStore(pool), authorizer, renderer).WithLimits(quotas)
	closeStore := func() {}
	if a.servesLogs {
		if closeStore, err = withObjectStore(ctx, codeService, artifactService, cfg.RunLogs, pool, quotas); err != nil {
			return services{}, nil, err
		}
	}
	chatHub, orgHub, changeHub := hubs(ctx, a, pool)
	codeService.WithNotifier(changeHub)
	agentStore := postgres.NewAgentStore(pool)
	agentService := agents.NewService(agentStore, authorizer).WithProviders(models.Providers()...).WithNotifier(changeHub).WithMarkdown(renderer)
	mirrorStore := postgres.NewMirrorStore(pool)
	publicationService := publication.NewService(postgres.NewPublicationStore(pool), authorizer).WithNotifier(changeHub)
	issueService := issues.NewService(postgres.NewIssueStore(pool), renderer, authorizer).WithAgents(agentService, agentStore).WithNotifier(changeHub).WithFiles(artifactService).WithFileUploads(authService)
	return services{sessions: authService, organizations: orgs.NewService(orgStore, authorizer).WithLimits(quotas).WithNotifier(orgHub).WithChanges(changeHub).
		WithChecks(publicationService),
		repositories: repos.NewService(postgres.NewRepoStore(pool), authorizer).WithLimits(quotas).WithNotifier(changeHub).WithChecks(publicationService).
			WithGitCredentials(authService).WithIssues(issueService), code: codeService,
		issues:      issueService,
		chats:       chats.NewService(postgres.NewChatStore(pool), chatHub, renderer, authorizer).WithLines(codeService).WithAgents(agentService, agentStore).WithConsoleURL(publicURL(cfg.Console)),
		agents:      agentService,
		secrets:     secrets.NewService(postgres.NewSecretStore(pool), authorizer, box).WithNotifier(changeHub),
		webhooks:    webhooks.NewService(postgres.NewWebhookStore(pool), authorizer, box).WithNotifier(changeHub).WithRESTURL(publicURL(cfg.REST)),
		reviewers:   reviewers.NewService(postgres.NewReviewerStore(pool), authorizer).WithNotifier(changeHub),
		mirrors:     mirrors.NewService(mirrorStore, authorizer).WithChecks(publicationService).WithNotifier(changeHub).WithGitHub(mirrorStore, box, gitHubClient(gitHubServerWait)),
		publication: publicationService,
		artifacts:   artifactService.WithNotifier(changeHub),
		overview:    overview.NewService(postgres.NewOverviewStore(pool), authorizer).WithNotifier(changeHub),
		idTokens:    idTokens, administration: administration, gitURL: cfg.GitURL.URL,
		consoleURL: cfg.Console.URL, gitSSHURL: cfg.GitSSHURL, restURL: cfg.REST.URL}, closeStore, nil
}

// hubs are the hubs of the chats' followers, of the followers of people's organizations and of the followers of the
// Console's live pages when a follows them, each listening on a connection outside pool until ctx ends; nil
// otherwise, which no one follows through.
func hubs(ctx context.Context, a api, pool *pgxpool.Pool) (chats.Notifier, orgs.Notifier, live.Notifier) {
	if !a.follows {
		return nil, nil, nil
	}
	return postgres.ListenChats(ctx, pool), postgres.ListenOrganizations(ctx, pool), postgres.ListenChanges(ctx, pool)
}

// objects reads repositories' trees and files from the Git server's internal port, or nil, which answers that no Git
// server runs, when the configuration names none.
func objects(cfg config.Server) code.Objects {
	if cfg.GitInternalURL.URL == nil {
		return nil
	}
	return gitinternal.NewClient(cfg.GitInternalURL.URL)
}

// withObjectStore has svc read ended runs' logs from the object store and, where runs execute pods, running runs' from
// the cluster the server runs in, and answers what closes the store. svc keeps runs' artifacts in that store too, within
// quotas' limits, and files the artifacts that are files.
func withObjectStore(ctx context.Context, svc *code.Service, files *artifacts.Service, cfg config.RunLogs, pool *pgxpool.Pool, quotas code.ArtifactQuotas) (func(), error) {
	stores, err := blob.OpenStores(ctx, cfg.BlobURL, cfg.BlobMoveFromURL, pool)
	if err != nil {
		return nil, fmt.Errorf("opening the object store: %w", err)
	}
	bucket, closeStore := stores.Bucket, func() { _ = stores.Close() } // every write closed already
	files.WithFiles(blob.Files{Bucket: bucket})
	svc.WithRunArtifacts(blob.Artifacts{Bucket: bucket}, quotas, int64(cfg.JobsArtifactsMaxSize), cfg.JobsArtifactsRetention, cfg.MaxArtifactRetention())
	if !cfg.JobsPodsEnabled {
		svc.WithRunLogs(blob.Logs{Bucket: bucket}, nil, int64(cfg.JobsLogsMaxBytes))
		return closeStore, nil
	}
	client, err := inCluster()
	if err != nil {
		closeStore()
		return nil, fmt.Errorf("reading running runs' logs: %w", err)
	}
	cluster := jobcluster.New(client, jobcluster.Config{Prefix: cfg.JobsNamespacePrefix})
	svc.WithRunLogs(blob.Logs{Bucket: bucket}, cluster, int64(cfg.JobsLogsMaxBytes)).WithRootLogs(cluster)
	return closeStore, nil
}

// sessionCookie names the session cookie from the workloads' public URLs: host-only when they share one host (or
// none is set, as in development), otherwise for their nearest common parent domain.
func sessionCookie(urls config.URLs) (auth.Cookie, error) {
	all := urls.All()
	if len(all) == 0 {
		return auth.Cookie{Name: auth.HostCookie}, nil
	}
	cookie, err := auth.CookieScope(all...)
	if err != nil {
		return auth.Cookie{}, fmt.Errorf("naming the session cookie from the workloads' URLs: %w", err)
	}
	return cookie, nil
}
