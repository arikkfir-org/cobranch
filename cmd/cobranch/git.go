package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	gocloudblob "gocloud.dev/blob"
	"golang.org/x/crypto/ssh"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/models"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/pushworker"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// autoMergeSweep is how often the Git server looks for queued auto-merges without a notification, in case one was lost.
const autoMergeSweep = time.Minute

// iconSweep is how often the Git server looks for repositories whose icons are due without a push's notification, in
// case one was lost or a pass left some for the next.
const iconSweep = 5 * time.Minute

// runGitServer serves Git's smart HTTP protocol, SSH given an address, the internal call and the health endpoints
// until ctx ends, and makes the merges branches' auto-merges queue. Its pushes' hook runs this binary as git-hook. It turns ready once its stores answer and the schema
// is at this build's version.
func runGitServer(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "git-server", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadGitServer(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding this binary, which the hook runs: %w", err)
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
	defer func() { _ = stores.Close() }() // every upload closed already
	schema, err := postgres.NewSchema(pool, migrations.FS, migrations.Go...)
	if err != nil {
		return fmt.Errorf("reading the schema's version: %w", err)
	}
	defer func() { _ = schema.Close() }() // holds nothing the server wrote
	box, err := sealer(cfg.SecretsKey)
	if err != nil {
		return err
	}
	orgStore := postgres.NewOrgStore(pool)
	secretsService := secrets.NewService(postgres.NewSecretStore(pool), auth.NewAuthorizer(orgStore), box)
	gitServer, err := newGitServer(ctx, cfg, self, pool, orgStore, secretsService, stores.Bucket)
	if err != nil {
		return err
	}
	defer func() { _ = gitServer.Close() }() // no push runs once the server stopped
	handler := server.Handler("/", gitServer.Handler(), map[string]server.Check{"schema": schema.Check, "database": postgres.Ping(pool), "objects": stores.Check})
	internal := server.Handler(gitinternal.ReposPath, gitServer.InternalHandler(), nil)
	servers := []func(context.Context) error{
		func(ctx context.Context) error { return serve(ctx, cfg.HTTPAddr, cfg.ShutdownTimeout, schema, handler) },
		func(ctx context.Context) error {
			return serve(ctx, cfg.InternalAddr, cfg.ShutdownTimeout, schema, internal)
		},
	}
	servers = append(servers, gitWorkers(pool, gitServer, secretsService)...)
	if cfg.SSHAddr != "" {
		ssh, err := sshServer(ctx, cfg, gitServer)
		if err != nil {
			return err
		}
		servers = append(servers, ssh)
	}
	return serveTogether(ctx, servers...)
}

// gitWorkers returns what runs beside the Git server until its context ends: the merge queues, and the repository
// icons that are due, whose model keys secretsService opens.
func gitWorkers(pool *pgxpool.Pool, gitServer *gitserver.Server, secretsService *secrets.Service) []func(context.Context) error {
	codeStore := postgres.NewCodeStore(pool)
	mergeQueuer := code.NewMergeQueuer(codeStore, gitServer)
	icons := code.NewService(codeStore, nil, nil, nil).WithIcons(gitServer, secretsService, models.Asker{})
	return []func(context.Context) error{
		func(ctx context.Context) error {
			gitserver.RunMergeQueues(ctx, mergeQueuer, postgres.ListenAutoMerges(ctx, pool), autoMergeSweep)
			return nil
		},
		func(ctx context.Context) error {
			gitserver.RunIcons(ctx, icons, postgres.ListenPushes(ctx, pool), iconSweep)
			return nil
		},
	}
}

// newGitServer prepares the Git server over pool and bucket, whose pushes' hook runs self, and whose guard searches
// pushes to public repositories for the organization's stored secrets, which secretsService opens.
func newGitServer(ctx context.Context, cfg config.GitServer, self string, pool *pgxpool.Pool, orgStore *postgres.OrgStore,
	secretsService *secrets.Service, bucket *gocloudblob.Bucket) (*gitserver.Server, error) {
	guard := publication.NewGuard(secretsService)
	gitServer, err := gitserver.New(ctx, gitserver.Config{DataDir: cfg.DataDir, CacheSize: int64(cfg.CacheSize), MaxPushSize: int64(cfg.MaxPushSize), Hook: []string{self, "git-hook"},
		MaxArtifactRetention: cfg.MaxArtifactRetention()},
		auth.NewService(postgres.NewAuthStore(pool), nil, auth.Settings{}), orgs.NewService(orgStore, auth.NewAuthorizer(orgStore)),
		repos.NewService(postgres.NewRepoStore(pool), auth.NewAuthorizer(orgStore)),
		gitservice(pool), gitservice(pool).WithQuotas(limitsService(pool, cfg.Limits)), guard, bucket)
	if err != nil {
		return nil, fmt.Errorf("preparing the Git server: %w", err)
	}
	return gitServer, nil
}

// sshServer listens for Git over SSH at cfg.SSHAddr, and returns what serves it until its context ends.
func sshServer(ctx context.Context, cfg config.GitServer, gitServer *gitserver.Server) (func(context.Context) error, error) {
	hostKey, err := ssh.ParsePrivateKey([]byte(cfg.SSHHostKey))
	if err != nil {
		return nil, fmt.Errorf("reading COBRANCH_GIT_SSH_HOST_KEY: %w", err)
	}
	ln, err := server.Listen(ctx, cfg.SSHAddr)
	if err != nil {
		return nil, fmt.Errorf("listening for SSH: %w", err)
	}
	return func(ctx context.Context) error {
		if err := gitServer.ServeSSH(ctx, ln, hostKey, cfg.ShutdownTimeout); err != nil {
			return fmt.Errorf("serving SSH: %w", err)
		}
		return nil
	}, nil
}

// serveTogether runs servers until ctx ends or one of them fails, which stops the others, and returns their errors.
func serveTogether(ctx context.Context, servers ...func(context.Context) error) error {
	work, stop := context.WithCancel(ctx)
	defer stop()
	serveErrs := make(chan error, len(servers))
	for _, run := range servers {
		go func() {
			defer stop()
			serveErrs <- run(work)
		}()
	}
	errs := make([]error, 0, len(servers))
	for range servers {
		errs = append(errs, <-serveErrs)
	}
	return errors.Join(errs...)
}

// runPushWorker processes the pushes the Git server recorded, archiving the branches each merged that their
// repository's policy archives at once, and serves the health endpoints, until ctx ends.
func runPushWorker(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "push-worker", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadPushWorker(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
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
	defer func() { _ = schema.Close() }() // holds nothing the worker wrote
	work, stop := context.WithCancel(ctx)
	loopsDone := make(chan struct{})
	go func() {
		defer close(loopsDone)
		store := postgres.NewGitStore(pool)
		pushworker.Run(work, git.NewService(store).WithArchiving(store), postgres.ListenPushes(work, pool), cfg.PollInterval)
	}()
	// The worker stops with the server, even one that failed before ctx ended, and the push in hand commits or rolls
	// back before the pool closes.
	defer func() { stop(); <-loopsDone }()
	return serve(ctx, cfg.HTTPAddr, cfg.ShutdownTimeout, schema, server.Handler("/", http.NotFoundHandler(),
		map[string]server.Check{"schema": schema.Check, "database": postgres.Ping(pool)}))
}

// gitservice is Git hosting's domain over pool's database.
func gitservice(pool *pgxpool.Pool) *git.Service {
	return git.NewService(postgres.NewGitStore(pool))
}

// limitsService works out the limits over pool's database, under those the values set.
func limitsService(pool *pgxpool.Pool, values config.Limits) *limits.Service {
	return limits.NewService(postgres.NewLimitStore(pool), limitValues(values))
}

// limitValues are the limits the values set, as the services take them.
func limitValues(values config.Limits) limits.Settings {
	return limits.Settings{OrganizationsPerUser: values.OrganizationsPerUser, RepositoriesPerOrganization: values.RepositoriesPerOrganization,
		GitDataPerOrganization: values.GitDataPerOrganization.Bytes, RunArtifactsPerOrganization: values.RunArtifactsPerOrganization.Bytes,
		RunArtifactsTotal: values.RunArtifactsTotal.Bytes, ArtifactsPerOrganization: values.ArtifactsPerOrganization.Bytes,
		ArtifactFileSize: values.ArtifactFileSize.Bytes}
}

// serve listens on addr and serves handler until ctx ends, then waits up to timeout for requests in flight.
func serve(ctx context.Context, addr string, timeout time.Duration, schema *postgres.Schema, handler http.Handler) error {
	ln, err := server.Listen(ctx, addr)
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}
	slog.InfoContext(ctx, "Starting the server", "schemaVersion", schema.Version())
	if err := server.Serve(ctx, ln, handler, timeout); err != nil {
		return fmt.Errorf("serving: %w", err)
	}
	return nil
}

// runGitHook is a push's pre-receive hook, which Git runs and which calls the Git server that started the push. Its
// exit code accepts the push or refuses it.
func runGitHook(ctx context.Context, lookup config.Lookup, stdin io.Reader, stderr io.Writer) int {
	cfg, err := config.LoadHook(lookup)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, git.MessageNotRecorded) // stderr is the client's; nothing else to tell
		return 1
	}
	return gitserver.RunHook(ctx, gitserver.HookEnv{URL: cfg.URL, Token: cfg.Token, Quarantine: os.Getenv("GIT_QUARANTINE_PATH"),
		ObjectDirectory: os.Getenv("GIT_OBJECT_DIRECTORY"), Alternates: os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES")}, stdin, stderr)
}
