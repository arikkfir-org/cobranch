package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/adapters/blob"
	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/adapters/checkout"
	"cobranch.dev/internal/adapters/clusterroute"
	"cobranch.dev/internal/adapters/controller"
	"cobranch.dev/internal/adapters/incluster"
	"cobranch.dev/internal/adapters/jobcluster"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/adapters/remote"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/adapters/webhook"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/services/taskrunner"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// runController runs the jobs' runs and the agents' tasks in the cluster it runs in, delivers the deliveries, and
// serves the health endpoints and, with pods, the cluster route, until ctx ends.
func runController(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "controller", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadController(lookup)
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
	defer func() { _ = schema.Close() }() // holds nothing the controller wrote
	loops, deliveries, closeLoops, err := controllerLoops(ctx, cfg, pool)
	if err != nil {
		return err
	}
	defer closeLoops()
	work, stop := context.WithCancel(ctx)
	var loopGroup sync.WaitGroup
	for what, r := range loops {
		loopGroup.Go(func() { controller.Run(work, what, r, cfg.PollInterval, cfg.SweepInterval) })
	}
	// Version ranges are looked at in a loop of their own, at an interval of their own: a slow registry holds up no
	// delivery.
	loopGroup.Go(func() {
		controller.Run(work, "version ranges", controller.Follower(deliveries.FollowRanges), cfg.VersionRangeInterval, cfg.SweepInterval)
	})
	// The loops stop with the server, even one that failed before ctx ended, and the run, task or delivery in hand
	// finishes its step before the pool closes.
	defer func() { stop(); loopGroup.Wait() }()
	health := server.Handler("/", http.NotFoundHandler(), map[string]server.Check{"schema": schema.Check, "database": postgres.Ping(pool)})
	servers := []func(context.Context) error{
		func(ctx context.Context) error { return serve(ctx, cfg.HTTPAddr, cfg.ShutdownTimeout, schema, health) },
	}
	// Helm roots' pods reach their environments' clusters through the cluster route, on a port of its own: the only
	// one of the controller's the job namespaces may reach.
	if cfg.PodsEnabled {
		route := otelhttp.NewHandler(clusterroute.New(deliveries, clusterroute.DefaultLimits), "cluster-route")
		servers = append(servers, func(ctx context.Context) error {
			return serve(ctx, cfg.ClusterRouteAddr, cfg.ShutdownTimeout, schema, route)
		})
	}
	return serveTogether(ctx, servers...)
}

// controllerLoops are the runs' domain, the agents' tasks', the deliveries', the ID token keys' rotation and the webhooks'
// deliveries over pool's database, the cluster the controller runs in and the others targets' kubeconfigs reach, the
// secrets the key opens, the object store, which the returned func closes, and the webhooks' receivers, by what each
// works through; and the deliveries' domain, which also opens the cluster route.
func controllerLoops(ctx context.Context, cfg config.Controller, pool *pgxpool.Pool) (map[string]controller.Runner, *deliverer.Service, func(), error) {
	c, err := clusterOf(cfg)
	if err != nil {
		return nil, nil, nil, err
	}
	j, d := cfg.Jobs, cfg.Delivery
	poster, err := webhook.New(j.EgressExcept, j.WebhooksAllowedCIDRs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("configuring the webhooks: %w", err)
	}
	box, err := sealer(cfg.SecretsKey)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("configuring: %w", err)
	}
	bucket, err := blob.Open(ctx, cfg.BlobURL, pool)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("opening the object store: %w", err)
	}
	authz := auth.NewAuthorizer(postgres.NewOrgStore(pool))
	vault := secrets.NewService(postgres.NewSecretStore(pool), authz, box)
	archive := blob.Logs{Bucket: bucket}
	runService := runner.NewService(postgres.NewRunStore(pool), c.runs, vault, archive, poster, authz, runner.Settings{RunsPods: j.PodsEnabled, Lease: j.Lease,
		RoomRetry: j.RoomRetry, DefaultTimeout: j.Timeout, MaxTimeout: j.MaxTimeout, ScriptImage: j.ScriptImage, RESTURL: j.RESTURL,
		GitURL: j.GitURL, LogLimit: int64(j.LogsMaxBytes), VanishGrace: j.VanishGrace,
		ArtifactSize: int64(j.ArtifactsDefaultSize), MaxArtifactSize: int64(j.ArtifactsMaxSize)}).
		WithLogScanner(publication.NewLogScanner(postgres.NewRepoStore(pool), vault, postgres.NewPublicationStore(pool))).
		WithArtifacts(postgres.NewRunStore(pool), blob.Artifacts{Bucket: bucket})
	a := cfg.Agents
	taskService := taskrunner.NewService(postgres.NewTaskPodStore(pool), c.tasks, vault, taskrunner.Settings{RunsPods: j.PodsEnabled, Lease: j.Lease,
		RoomRetry: j.RoomRetry, Timeout: a.Timeout, IdleTimeout: a.IdleTimeout, VanishGrace: j.VanishGrace, RESTURL: j.RESTURL, GitURL: j.GitURL, MCPURL: j.MCPURL, MaxTurns: a.MaxTurns,
		ShellTimeout: a.ShellTimeout, MaxTokens: a.MaxTokens})
	clusters, err := remote.New(j.Installation, j.EgressExcept, d.ClustersAllowedCIDRs)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("configuring other clusters: %w", err)
	}
	look, err := charts.NewLook(j.EgressExcept, nil)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("configuring the look at Helm roots' charts: %w", err)
	}
	deliveryService := deliverer.NewService(deliverer.Ports{Store: postgres.NewDeliveryStore(pool, deliverer.Backoff{Initial: d.BackoffInitial, Retries: d.BackoffRetries}), Pods: c.renders, Own: c.own,
		Clusters: clusters, Secrets: vault, Archive: archive, Charts: look, Artifacts: postgres.NewRunStore(pool)}, deliverer.Settings{RunsPods: j.PodsEnabled, Lease: j.Lease,
		Timeout: d.RenderTimeout, TerraformTimeout: d.TerraformTimeout, ImageTimeout: d.ImageTimeout, RESTURL: j.RESTURL, GitURL: j.GitURL, ClusterRouteURL: d.ClusterRouteURL,
		ClusterRouteCutTimeout: clusterroute.DefaultLimits.CutTimeout(), LogLimit: int64(j.LogsMaxBytes),
		VanishGrace: j.VanishGrace, HealthEvery: d.HealthInterval, KeepRenders: d.MaxKeptRenders, DriftInterval: d.DriftInterval, TeardownTimeout: d.TeardownTimeout,
		VersionRangeInterval: d.VersionRangeInterval})
	// A store closed as the controller exits has nothing left to flush.
	idTokenKeys := controller.Sweeper(idtokens.NewService(postgres.NewIDTokenKeyStore(pool), idTokenSealer(box)).Rotate)
	webhookDeliveries := webhooks.NewDeliverer(postgres.NewWebhookStore(pool), poster, box,
		webhooks.DeliverySettings{Lease: j.Lease, RESTURL: publicURL(cfg.PublicRESTURL)})
	return map[string]controller.Runner{"runs": runService, "tasks": taskService, "deliveries": deliveryService, "ID token keys": idTokenKeys,
			"webhook deliveries": webhookDeliveries}, deliveryService,
		func() { _ = bucket.Close() }, nil
}

// kube is what the controller reaches the cluster it runs in through: the job namespaces, where runs, agents' tasks
// and renders execute, and the cluster as each repository the operator listed delivers into it.
type kube struct {
	runs    runner.Cluster
	tasks   taskrunner.Cluster
	renders deliverer.Pods
	own     deliverer.OwnCluster
}

// clusterOf is the cluster the controller runs in, through its pod's token, or, for an installation that runs no
// pods, whose controller mounts no token, none. Only the repositories the operator listed deliver into it.
func clusterOf(cfg config.Controller) (kube, error) {
	j := cfg.Jobs
	if !j.PodsEnabled {
		return kube{runs: runner.NoPods{}, tasks: taskrunner.NoPods{}, renders: deliverer.NoPods{}}, nil
	}
	rc, client, err := inClusterConfig()
	if err != nil {
		return kube{}, err
	}
	jobs := jobcluster.New(client, jobcluster.Config{Prefix: j.NamespacePrefix, Installation: j.Installation,
		PodSecurity: j.PodSecurity, Labels: j.NamespaceLabels.Value, Home: j.ReleaseNamespace, Controller: j.ServiceAccount, Release: j.Release,
		RunnerRole: j.RunnerRole, OwnerRole: j.OwnerRole, LogsRole: j.LogsRole, LogsReader: j.LogsReader, EgressExcept: j.EgressExcept,
		DNS: j.EgressDNS.Value, Gateway: j.EgressGateway.Value, Resources: j.Resources.Value, Quota: j.Quota.Value, NodeSelector: j.NodeSelector.Value,
		Tolerations: j.Tolerations.Value, Affinity: j.Affinity.Value, CheckoutImage: j.CheckoutImage,
		ArtifactStorageClass: j.ArtifactsStorageClass,
		RenderResources:      cfg.RenderResources.Value, TerraformResources: cfg.TerraformResources.Value,
		AgentImage: cfg.Agents.Image, AgentResources: cfg.Agents.Resources.Value,
		ImagePullSecrets: j.ImagePullSecrets, ProviderURLs: cfg.Agents.ProviderURLs.Value})
	k := kube{runs: jobs, tasks: jobs, renders: jobs}
	if listed := cfg.InClusterRepositories.Value; len(listed) > 0 {
		repositories := make([]uuid.UUID, 0, len(listed))
		for _, r := range listed {
			repositories = append(repositories, r.ID)
		}
		own, err := incluster.New(rc, incluster.Config{Installation: j.Installation, JobsPrefix: j.NamespacePrefix,
			PodSecurity: cfg.InClusterPodSecurity, Home: j.ReleaseNamespace, Controller: j.ServiceAccount,
			ImpersonationRole: cfg.InClusterImpersonationRole, AccountRole: cfg.InClusterAccountRole, Repositories: repositories})
		if err != nil {
			return kube{}, fmt.Errorf("delivering into this installation's cluster: %w", err)
		}
		k.own = own
	}
	return k, nil
}

// inCluster is a client of the cluster the workload runs in, as its pod's ServiceAccount.
func inCluster() (kubernetes.Interface, error) {
	_, client, err := inClusterConfig()
	return client, err
}

// inClusterConfig is the configuration of a client of the cluster the workload runs in, as its pod's ServiceAccount,
// and that client.
func inClusterConfig() (*rest.Config, kubernetes.Interface, error) {
	restConfig, err := rest.InClusterConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("reaching the cluster from its pod: %w", err)
	}
	client, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("making the cluster's client: %w", err)
	}
	return restConfig, client, nil
}

// runCheckout fetches a run's commit into its workspace, the first container of a run's pod, from the run's
// variables, with git's output on stderr.
func runCheckout(ctx context.Context, lookup config.Lookup, stderr io.Writer) error {
	cfg, err := config.LoadCheckout(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	if err := checkout.Run(ctx, checkout.Commit{URL: cfg.GitURL, Token: cfg.Token, SHA: cfg.SHA, Dir: cfg.Workspace}, stderr); err != nil {
		return fmt.Errorf("checking %s out: %w", cfg.SHA, err)
	}
	return nil
}
