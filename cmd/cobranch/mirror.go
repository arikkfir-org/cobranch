package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/adapters/githistory"
	"cobranch.dev/internal/adapters/github"
	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/mirrormetrics"
	"cobranch.dev/internal/adapters/mirrorremote"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/pushworker"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// remoteDialTimeout bounds how long the mirror worker waits to connect to a remote.
const remoteDialTimeout = 30 * time.Second

// runMirrorWorker syncs the mirrors that are due to their remotes, scans the publication checks that are due, and
// serves the health endpoints, until ctx ends
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "A sync";
// https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx, "The scan").
func runMirrorWorker(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "mirror-worker", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadMirrorWorker(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	pool, err := postgres.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to the database: %w", err)
	}
	defer pool.Close()
	stores, err := blob.OpenStores(ctx, cfg.BlobURL, cfg.BlobMoveFromURL, pool)
	if err != nil {
		return fmt.Errorf("opening the object store: %w", err)
	}
	defer func() { _ = stores.Close() }() // the worker uploads nothing
	schema, err := postgres.NewSchema(pool, migrations.FS, migrations.Go...)
	if err != nil {
		return fmt.Errorf("reading the schema's version: %w", err)
	}
	defer func() { _ = schema.Close() }() // holds nothing the worker wrote
	work, stop := context.WithCancel(ctx)
	defer stop()
	syncer, checker, err := mirrorWork(work, cfg, pool, stores)
	if err != nil {
		return err
	}
	var loops sync.WaitGroup
	loops.Go(func() { pushworker.Run(work, syncer, nil, cfg.PollInterval) })
	loops.Go(func() { pushworker.Run(work, checker, nil, cfg.PollInterval) })
	// The worker stops with the server, even one that failed before ctx ended, and the sync and the scan in hand are
	// recorded, or their leases left to end, before the pool closes.
	defer func() { stop(); loops.Wait() }()
	return serve(ctx, cfg.HTTPAddr, cfg.ShutdownTimeout, schema, server.Handler("/", http.NotFoundHandler(),
		map[string]server.Check{"schema": schema.Check, "database": postgres.Ping(pool), "objects": stores.Check}))
}

// mirrorWork is the mirror worker's domain over pool's database and the object store's packs: the syncer, which
// reaches remotes with the git CLI through a proxy that runs until ctx ends, and the publication checks' checker,
// which reads the same throwaway repositories, the repositories' rows, the logs kept of their runs and the stored
// secrets' values.
func mirrorWork(ctx context.Context, cfg config.MirrorWorker, pool *pgxpool.Pool, stores *blob.Stores) (*mirrors.Syncer, *publication.Checker, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, nil, fmt.Errorf("finding this binary, which SSH runs to connect: %w", err)
	}
	box, err := sealer(cfg.SecretsKey)
	if err != nil {
		return nil, nil, err
	}
	workspaces, err := gitserver.NewWorkspaces(cfg.DataDir, int64(cfg.CacheSize), stores.Bucket)
	if err != nil {
		return nil, nil, fmt.Errorf("preparing the repositories' directory: %w", err)
	}
	proxyAddr, err := mirrorremote.ServeProxy(ctx, cfg.EgressExcept, cfg.AllowedCIDRs, remoteDialTimeout)
	if err != nil {
		return nil, nil, fmt.Errorf("COBRANCH_JOBS_EGRESS_EXCEPT and COBRANCH_MIRRORS_ALLOWED_CIDRS: %w", err)
	}
	remotes := mirrorremote.New(mirrorremote.Config{Tunnel: []string{self, "tunnel"}, ProxyAddr: proxyAddr, ListTimeout: cfg.ListTimeout,
		PushTimeout: cfg.PushTimeout}, workspaces)
	credentials := secrets.NewService(postgres.NewSecretStore(pool), auth.NewAuthorizer(postgres.NewOrgStore(pool)), box)
	// A sync stops a tenth before its lease ends, which leaves it time for the longest push, a listing before and after
	// it, and a minute more; a push in steps that takes longer carries on in the next sync.
	lease := (2*cfg.ListTimeout + cfg.PushTimeout + time.Minute) * 10 / 9
	mirrorStore := postgres.NewMirrorStore(pool)
	store, err := mirrormetrics.Observe(nil, mirrorStore)
	if err != nil {
		return nil, nil, fmt.Errorf("setting up the mirrors' metrics: %w", err)
	}
	snapshots := gitservice(pool)
	syncer := mirrors.NewSyncer(store, snapshots, credentials, remotes,
		mirrors.SyncSettings{Lease: lease, RetryMin: cfg.RetryMin, RetryMax: cfg.RetryMax,
			ReconcileInterval: cfg.ReconcileInterval, ConsoleURL: textOf(cfg.ConsoleURL)}).WithGitHub(mirrorStore, box, gitHubClient(gitHubWorkerWait))
	checks := postgres.NewPublicationStore(pool)
	checker := publication.NewChecker(checks, publication.Readers{Snapshots: snapshots, History: githistory.New("", workspaces), Records: checks,
		Logs: blob.Logs{Bucket: stores.Bucket}, Files: blob.Files{Bucket: stores.Bucket}, Values: credentials}, publication.DefaultCheckerSettings)
	return syncer, checker, nil
}

// How long a call to GitHub waits out its rate limits and failures: a request to the REST or GraphQL server briefly,
// since a person waits on it, and a sync longer.
const (
	gitHubServerWait = 10 * time.Second
	gitHubWorkerWait = time.Minute
)

// gitHubTimeout bounds each request to GitHub.
const gitHubTimeout = 30 * time.Second

// gitHubClient reaches GitHub as the installation's GitHub App, waiting out its rate limits for maxWait at most.
func gitHubClient(maxWait time.Duration) *github.Client {
	return github.New(github.Config{HTTP: &http.Client{Timeout: gitHubTimeout}, MaxWait: maxWait})
}

// textOf is u as text, or "" for no URL.
func textOf(u config.URL) string {
	if u.URL == nil {
		return ""
	}
	return u.String()
}

// runTunnel connects its standard streams to a remote's host and port through the mirror worker's proxy, as the
// worker's SSH client asks (ProxyCommand): args are the proxy's address, the host and the port.
func runTunnel(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 3 {
		_, _ = fmt.Fprintln(stderr, "usage: cobranch tunnel <proxy> <host> <port>") // stderr is gone; nothing to tell
		return 2
	}
	if err := egress.Tunnel(ctx, args[0], net.JoinHostPort(args[1], args[2]), stdin, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "cobranch tunnel: %v\n", err) // stderr is gone; nothing to tell
		return 1
	}
	return 0
}
