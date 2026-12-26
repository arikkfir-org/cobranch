package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
)

// JSON is a variable whose value is a JSON document, as the chart renders a value of its own that is a map or a list.
type JSON[T any] struct {
	Value T
}

// Decode reads value as JSON; an empty value leaves T's zero.
func (j *JSON[T]) Decode(value string) error {
	if value == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(value), &j.Value); err != nil {
		return fmt.Errorf("reading JSON: %w", err)
	}
	return nil
}

// Controller configures controller, which runs the jobs' runs in the cluster it runs in
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "Where a run executes"), and
// delivers into it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "The chart").
type Controller struct {
	HTTPAddr        string        `envconfig:"HTTP_ADDR" default:":8080"`
	DatabaseURL     string        `envconfig:"DATABASE_URL"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"20s"`
	// BlobURL names the object store, as the Git server's: the controller keeps ended runs' logs there.
	BlobURL string `envconfig:"BLOB_URL"`
	// SecretsKey opens the secrets the runs' jobs receive; without one, a run of a job that names a secret fails.
	SecretsKey string `envconfig:"SECRETS_KEY"`
	// PollInterval is how often it starts queued runs and follows running ones; SweepInterval how often it cleans up
	// after runs that ended otherwise.
	PollInterval  time.Duration `envconfig:"JOBS_POLL_INTERVAL" default:"5s"`
	SweepInterval time.Duration `envconfig:"JOBS_SWEEP_INTERVAL" default:"5m"`
	// PublicRESTURL is the REST API's public URL, the chart's urls.rest, at which webhooks' events link what they name;
	// without one they link nothing.
	PublicRESTURL URL `envconfig:"REST_URL"`
	Jobs
	Agents Agents
	Delivery
}

// Agents are the installation's settings for agents' tasks, from the chart's agents values, in the COBRANCH_AGENTS_
// variables: their pods run in the job namespaces, as runs' do.
type Agents struct {
	// Image runs the harness, with the tools agents use; empty for Cobranch's own, CheckoutImage.
	Image string `envconfig:"IMAGE"`
	// Resources are the harness's requests and limits.
	Resources JSON[corev1.ResourceRequirements] `envconfig:"RESOURCES"`
	// Timeout is the longest a task may run.
	Timeout time.Duration `envconfig:"TIMEOUT" default:"24h"`
	// Idle is how long a task that waits for an answer keeps its pod.
	IdleTimeout time.Duration `envconfig:"IDLE_TIMEOUT" default:"30m"`
	// MaxTurns, ShellTimeout and MaxTokens bound the harness: its model's turns, a shell command, and a turn's tokens.
	MaxTurns     int           `envconfig:"MAX_TURNS" default:"200"`
	ShellTimeout time.Duration `envconfig:"SHELL_TIMEOUT" default:"10m"`
	MaxTokens    int           `envconfig:"MODEL_MAX_TOKENS" default:"8192"`
	// ProviderURLs are where the model proxy sends a provider's requests, by provider, when not to its own address: a
	// gateway of the operator's that speaks its protocol.
	ProviderURLs JSON[map[string]string] `envconfig:"PROVIDER_URLS"`
}

// InClusterRepository is a repository whose targets without a cluster deliver into this installation's cluster, each
// environment as the ServiceAccount Cobranch makes in the namespace it owns for it.
type InClusterRepository struct {
	// ID is the repository's.
	ID uuid.UUID `json:"id"`
}

// UnmarshalJSON reads an entry of the list, refusing any key but id: Cobranch makes each environment's account, so an
// entry names none.
func (r *InClusterRepository) UnmarshalJSON(data []byte) error {
	type entry InClusterRepository
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var e entry
	if err := decoder.Decode(&e); err != nil {
		return fmt.Errorf("an entry takes only id, the repository's, as Cobranch makes each environment's ServiceAccount: %w", err)
	}
	*r = InClusterRepository(e)
	return nil
}

// Delivery are the installation's settings for deliveries, from the chart's delivery values: each renders in a pod of
// its organization's job namespace, and those of targets without a cluster apply into this installation's only for
// the repositories its operator listed.
type Delivery struct {
	// InClusterRepositories are the repositories the operator lets deliver into this installation's cluster, each
	// environment into a namespace Cobranch owns, as a ServiceAccount Cobranch makes there: the chart's
	// delivery.inCluster.repositories.
	InClusterRepositories JSON[[]InClusterRepository] `envconfig:"DELIVERY_IN_CLUSTER_REPOSITORIES"`
	// InClusterPodSecurity is the Pod Security Standard level those namespaces enforce, InClusterAccountRole the
	// ClusterRole each environment's account gets in its namespace, and InClusterImpersonationRole the one that lets the
	// controller act as the namespace's accounts.
	InClusterPodSecurity       string `envconfig:"DELIVERY_IN_CLUSTER_POD_SECURITY" default:"restricted"`
	InClusterAccountRole       string `envconfig:"DELIVERY_IN_CLUSTER_ACCOUNT_ROLE" default:"admin"`
	InClusterImpersonationRole string `envconfig:"DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE"`
	// RenderTimeout is how long a render may take, and RenderResources its pod's container's requests and limits.
	RenderTimeout   time.Duration                     `envconfig:"DELIVERY_RENDER_TIMEOUT" default:"10m"`
	RenderResources JSON[corev1.ResourceRequirements] `envconfig:"DELIVERY_RENDER_RESOURCES"`
	// TerraformTimeout is how long one Terraform root may take, in its pod, and
	// TerraformResources the requests and limits of the container that runs them.
	TerraformTimeout   time.Duration                     `envconfig:"DELIVERY_TERRAFORM_TIMEOUT" default:"1h"`
	TerraformResources JSON[corev1.ResourceRequirements] `envconfig:"DELIVERY_TERRAFORM_RESOURCES"`
	// ImageTimeout is how long one image root's copy may take, in its pod.
	ImageTimeout time.Duration `envconfig:"DELIVERY_IMAGE_TIMEOUT" default:"30m"`
	// HealthInterval is how often a Progressing environment's health is read again.
	HealthInterval time.Duration `envconfig:"DELIVERY_HEALTH_INTERVAL" default:"15s"`
	// RendersKeep is how many renders each environment keeps; the controller's sweep deletes older ones.
	MaxKeptRenders int `envconfig:"DELIVERY_RENDERS_MAX_KEPT" default:"10"`
	// DriftInterval is how often each environment is compared with its cluster, where its /cobranch.yaml sets no
	// driftInterval; TeardownTimeout how long a teardown waits for what it deleted to go.
	DriftInterval   time.Duration `envconfig:"DELIVERY_DRIFT_INTERVAL" default:"10m"`
	TeardownTimeout time.Duration `envconfig:"DELIVERY_TEARDOWN_TIMEOUT" default:"10m"`
	// VersionRangeInterval is how often the controller reads the tags of each registry's chart a Helm root names by a
	// range of versions, apart from the drift look, so that a version pushed into the range delivers within it.
	VersionRangeInterval time.Duration `envconfig:"DELIVERY_VERSION_RANGE_INTERVAL" default:"30s"`
	// BackoffInitial is how long after a delivery fails its environment is delivered again, doubled for each failure
	// in a row; after BackoffRetries such tries the environment is in error, and nothing tries again.
	BackoffInitial time.Duration `envconfig:"DELIVERY_BACKOFF_INITIAL" default:"30s"`
	BackoffRetries int           `envconfig:"DELIVERY_BACKOFF_RETRIES" default:"5"`
	// ClustersAllowedCIDRs are ranges of the jobs' EgressExcept where other clusters' API servers may be all the same:
	// private clusters'.
	ClustersAllowedCIDRs []string `envconfig:"DELIVERY_CLUSTERS_ALLOWED_CIDRS"`
	// ClusterRouteAddr is where the controller serves the cluster route, through which Helm roots' pods reach their
	// environments' clusters.
	ClusterRouteAddr string `envconfig:"DELIVERY_CLUSTER_ROUTE_ADDR" default:":8090"`
	// ClusterRouteURL is the cluster route's URL, as Helm roots' pods reach it: the controller's Service. Empty, Helm
	// roots fail, saying the installation serves no route.
	ClusterRouteURL string `envconfig:"DELIVERY_CLUSTER_ROUTE_URL"`
}

// Jobs are the installation's settings for runs, from the chart's jobs values.
type Jobs struct {
	// Pods is whether runs execute pods at all.
	PodsEnabled bool `envconfig:"JOBS_PODS_ENABLED" default:"true"`
	// Lease is how long a claim holds a queued run; RoomRetry how long a run the quota refused waits.
	Lease     time.Duration `envconfig:"JOBS_LEASE" default:"2m"`
	RoomRetry time.Duration `envconfig:"JOBS_ROOM_RETRY" default:"30s"`
	// Timeout is a run's when its job names none; MaxTimeout the most any run's may be.
	Timeout    time.Duration `envconfig:"JOBS_TIMEOUT" default:"1h"`
	MaxTimeout time.Duration `envconfig:"JOBS_MAX_TIMEOUT" default:"24h"`
	// Vanished is how long a running run may show no pod before it fails.
	VanishGrace time.Duration `envconfig:"JOBS_VANISH_GRACE" default:"1m"`
	// ScriptImage runs a script whose job names no image; CheckoutImage, Cobranch's own, checks a run's commit out.
	ScriptImage   string `envconfig:"JOBS_SCRIPT_IMAGE" required:"true"`
	CheckoutImage string `envconfig:"JOBS_CHECKOUT_IMAGE" required:"true"`
	// RESTURL and GitURL are where runs reach the REST API and the Git server, and MCPURL where agents' tasks reach the
	// MCP server; empty for an installation without one.
	RESTURL string `envconfig:"JOBS_REST_URL"`
	GitURL  string `envconfig:"JOBS_GIT_URL"`
	MCPURL  string `envconfig:"JOBS_MCP_URL"`
	// LogsMaxBytes is the most of each container's log the controller keeps.
	LogsMaxBytes Size `envconfig:"JOBS_LOGS_MAX_BYTES" default:"10Mi"`
	// ArtifactsDefaultSize is the size of an artifact's volume when its job names none, ArtifactsMaxSize the most one
	// may ask, and ArtifactsStorageClass the volumes' StorageClass: the cluster's default when empty.
	ArtifactsDefaultSize  Size   `envconfig:"JOBS_ARTIFACTS_DEFAULT_SIZE" default:"1Gi"`
	ArtifactsMaxSize      Size   `envconfig:"JOBS_ARTIFACTS_MAX_SIZE" default:"10Gi"`
	ArtifactsStorageClass string `envconfig:"JOBS_ARTIFACTS_STORAGE_CLASS"`
	// WebhooksAllowedCIDRs are ranges of EgressExcept that webhooks may reach all the same: a private receiver's.
	WebhooksAllowedCIDRs []string `envconfig:"JOBS_WEBHOOKS_ALLOWED_CIDRS"`
	Namespaces
}

// Namespaces are the settings of the organizations' job namespaces and the pods in them.
type Namespaces struct {
	// NamespacePrefix starts every job namespace's name; Installation labels them as this installation's.
	NamespacePrefix string `envconfig:"JOBS_NAMESPACE_PREFIX" required:"true"`
	Installation    string `envconfig:"JOBS_INSTALLATION" required:"true"`
	// PodSecurity is the Pod Security Standard level they enforce.
	PodSecurity     string                  `envconfig:"JOBS_POD_SECURITY" default:"baseline"`
	NamespaceLabels JSON[map[string]string] `envconfig:"JOBS_NAMESPACE_LABELS"`
	// Home is the installation's namespace, ServiceAccount the controller's there, Release the chart's release, whose
	// servers runs may reach, RunnerRole the ClusterRole the controller binds itself to in each namespace, and
	// OwnerRole its own ClusterRole, which owns them.
	ReleaseNamespace string `envconfig:"JOBS_RELEASE_NAMESPACE" required:"true"`
	ServiceAccount   string `envconfig:"JOBS_SERVICE_ACCOUNT" required:"true"`
	Release          string `envconfig:"JOBS_RELEASE" required:"true"`
	RunnerRole       string `envconfig:"JOBS_RUNNER_ROLE" required:"true"`
	OwnerRole        string `envconfig:"JOBS_OWNER_ROLE" required:"true"`
	// LogsRole is the ClusterRole it binds the servers' ServiceAccount, LogsReader, to in each namespace, so that the
	// REST and GraphQL servers read the runs' logs; none without it.
	LogsRole   string `envconfig:"JOBS_LOGS_ROLE"`
	LogsReader string `envconfig:"JOBS_LOGS_READER"`
	// EgressExcept are the address ranges runs may not reach; EgressDNS the NetworkPolicy peers they may ask DNS, on
	// port 53, any address without them; EgressGateway the egress rules to the operator's ingress or gateway, which
	// serves the installation's public URLs.
	EgressExcept  []string                                     `envconfig:"JOBS_EGRESS_EXCEPT"`
	EgressDNS     JSON[[]networkingv1.NetworkPolicyPeer]       `envconfig:"JOBS_EGRESS_DNS"`
	EgressGateway JSON[[]networkingv1.NetworkPolicyEgressRule] `envconfig:"JOBS_EGRESS_GATEWAY"`
	// Resources are a container's defaults; Quota the most one organization's runs take at once.
	Resources JSON[corev1.ResourceRequirements] `envconfig:"JOBS_RESOURCES"`
	Quota     JSON[corev1.ResourceList]         `envconfig:"JOBS_QUOTA"`
	// NodeSelector, Tolerations and Affinity place the runs' pods.
	NodeSelector JSON[map[string]string]   `envconfig:"JOBS_NODE_SELECTOR"`
	Tolerations  JSON[[]corev1.Toleration] `envconfig:"JOBS_TOLERATIONS"`
	Affinity     JSON[*corev1.Affinity]    `envconfig:"JOBS_AFFINITY"`
	// ImagePullSecrets name the Secrets in Home that pull the images the agents' tasks run, which the controller copies
	// into every job namespace.
	ImagePullSecrets []string `envconfig:"JOBS_IMAGE_PULL_SECRETS"`
}

// LoadController reads controller's configuration through lookup.
func LoadController(lookup Lookup) (Controller, error) {
	var c Controller
	if err := Read(lookup, &c); err != nil {
		return Controller{}, fmt.Errorf("reading controller's configuration from the COBRANCH_ variables: %w", err)
	}
	switch {
	case c.PollInterval <= 0 || c.SweepInterval <= 0 || c.Lease <= 0 || c.RoomRetry <= 0:
		return Controller{}, errors.New("the controller's intervals, lease and retry must be positive")
	case c.Timeout <= 0 || c.MaxTimeout < c.Timeout:
		return Controller{}, fmt.Errorf("COBRANCH_JOBS_TIMEOUT is %s and COBRANCH_JOBS_MAX_TIMEOUT %s: a run's default must be positive and within the most", c.Timeout, c.MaxTimeout)
	case c.ArtifactsMaxSize < c.ArtifactsDefaultSize:
		return Controller{}, fmt.Errorf("COBRANCH_JOBS_ARTIFACTS_DEFAULT_SIZE is %d bytes and COBRANCH_JOBS_ARTIFACTS_MAX_SIZE %d: an artifact's default size must be within the most", c.ArtifactsDefaultSize, c.ArtifactsMaxSize)
	case c.LogsMaxBytes <= 0:
		return Controller{}, errors.New("COBRANCH_JOBS_LOGS_MAX_BYTES must be positive")
	case c.Agents.Timeout <= 0 || c.Agents.IdleTimeout <= 0 || c.Agents.MaxTurns <= 0 || c.Agents.ShellTimeout <= 0 || c.Agents.MaxTokens <= 0:
		return Controller{}, errors.New("COBRANCH_AGENTS_TIMEOUT, COBRANCH_AGENTS_IDLE_TIMEOUT, COBRANCH_AGENTS_MAX_TURNS, COBRANCH_AGENTS_SHELL_TIMEOUT and COBRANCH_AGENTS_MODEL_MAX_TOKENS must be positive")
	case c.RenderTimeout <= 0 || c.HealthInterval <= 0 || c.DriftInterval <= 0 || c.TeardownTimeout <= 0 || c.BackoffInitial <= 0 ||
		c.TerraformTimeout <= 0 || c.ImageTimeout <= 0 || c.VersionRangeInterval <= 0:
		return Controller{}, errors.New("COBRANCH_DELIVERY_RENDER_TIMEOUT, COBRANCH_DELIVERY_HEALTH_INTERVAL, COBRANCH_DELIVERY_DRIFT_INTERVAL, " +
			"COBRANCH_DELIVERY_TEARDOWN_TIMEOUT, COBRANCH_DELIVERY_BACKOFF_INITIAL, COBRANCH_DELIVERY_TERRAFORM_TIMEOUT, COBRANCH_DELIVERY_IMAGE_TIMEOUT " +
			"and COBRANCH_DELIVERY_VERSION_RANGE_INTERVAL must be positive")
	case c.BackoffRetries < 0:
		return Controller{}, errors.New("COBRANCH_DELIVERY_BACKOFF_RETRIES must not be negative: 0 puts an environment in error on its first failed delivery")
	case c.MaxKeptRenders < 1:
		return Controller{}, errors.New("COBRANCH_DELIVERY_RENDERS_MAX_KEPT must be positive: an environment keeps the render it delivered")
	}
	if err := checkInClusterRepositories(c); err != nil {
		return Controller{}, err
	}
	if c.Agents.Image == "" {
		c.Agents.Image = c.CheckoutImage
	}
	for provider, raw := range c.Agents.ProviderURLs.Value {
		var u URL
		if err := u.Decode(raw); err != nil || u.URL == nil {
			return Controller{}, fmt.Errorf("COBRANCH_AGENTS_PROVIDER_URLS names %s at %q, not an absolute http or https URL", provider, raw)
		}
	}
	return c, nil
}

// checkInClusterRepositories refuses a list of the repositories that deliver into this installation's cluster that
// names a repository twice or without its ID, or that an installation without pods, or without the impersonation
// role, has; and a Pod Security level Kubernetes doesn't know.
func checkInClusterRepositories(c Controller) error {
	const name = "COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES"
	listed := c.InClusterRepositories.Value
	switch {
	case len(listed) > 0 && !c.PodsEnabled:
		return errors.New(name + " needs COBRANCH_JOBS_PODS_ENABLED: a delivery renders in a pod")
	case len(listed) > 0 && (c.InClusterImpersonationRole == "" || c.InClusterAccountRole == ""):
		return errors.New(name + " needs COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE and COBRANCH_DELIVERY_IN_CLUSTER_ACCOUNT_ROLE")
	case !slices.Contains([]string{"privileged", "baseline", "restricted"}, c.InClusterPodSecurity):
		return fmt.Errorf("COBRANCH_DELIVERY_IN_CLUSTER_POD_SECURITY is %q: privileged, baseline or restricted", c.InClusterPodSecurity)
	}
	seen := map[uuid.UUID]bool{}
	for i, r := range listed {
		switch {
		case r.ID == uuid.Nil:
			return fmt.Errorf("%s: entry %d has no id, a repository's ID", name, i+1)
		case seen[r.ID]:
			return fmt.Errorf("%s names repository %s twice", name, r.ID)
		}
		seen[r.ID] = true
	}
	return nil
}

// Checkout configures checkout, which fetches a run's commit into its workspace, from the run's variables.
type Checkout struct {
	GitURL string `envconfig:"GIT_URL" required:"true"`
	Token  string `envconfig:"TOKEN" required:"true"`
	SHA    string `envconfig:"SHA" required:"true"`
	// Workspace is the directory the commit is checked out in.
	Workspace string `envconfig:"WORKSPACE" default:"/workspace"`
}

// LoadCheckout reads checkout's configuration through lookup, the variables every container of a run gets.
func LoadCheckout(lookup Lookup) (Checkout, error) {
	var c Checkout
	if err := Read(lookup, &c); err != nil {
		return Checkout{}, fmt.Errorf("reading checkout's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// Artifacts configures `cobranch artifacts` and its like, which keep and restore a run's artifacts in its pod, from
// the run's variables.
type Artifacts struct {
	// Artifacts are the artifacts the run keeps, and Takes those it takes: JSON lists, each for its own command.
	Artifacts string `envconfig:"ARTIFACTS"`
	Takes     string `envconfig:"TAKES"`
	URL       string `envconfig:"URL" required:"true"`
	Org       string `envconfig:"ORG" required:"true"`
	Repo      string `envconfig:"REPO" required:"true"`
	Run       string `envconfig:"RUN" required:"true"`
	Token     string `envconfig:"TOKEN" required:"true"`
}

// LoadArtifacts reads artifacts' configuration through lookup.
func LoadArtifacts(lookup Lookup) (Artifacts, error) {
	var a Artifacts
	if err := Read(lookup, &a); err != nil {
		return Artifacts{}, fmt.Errorf("reading artifacts' configuration from the COBRANCH_ variables: %w", err)
	}
	return a, nil
}

// Cloud configures `cobranch cloud` and `cobranch cloud-sign-in`, which sign a run's pod in to its job's clouds, from
// the run's variables.
type Cloud struct {
	// Cloud is the job's clouds, as JSON.
	Cloud      string `envconfig:"CLOUD" required:"true"`
	IDTokenURL string `envconfig:"ID_TOKEN_URL" required:"true"`
	Token      string `envconfig:"TOKEN" required:"true"`
}

// LoadCloud reads cloud's configuration through lookup.
func LoadCloud(lookup Lookup) (Cloud, error) {
	var c Cloud
	if err := Read(lookup, &c); err != nil {
		return Cloud{}, fmt.Errorf("reading cloud's configuration from the COBRANCH_ variables: %w", err)
	}
	return c, nil
}

// Render configures `cobranch render` in a delivery's render pod: where it uploads the render, and the delivery's
// token it uploads with. Without a URL, it prints the render.
type Render struct {
	URL   string `envconfig:"UPLOAD_URL"`
	Token string `envconfig:"TOKEN"`
}

// LoadRender reads render's configuration through lookup, the variables a render pod's containers get.
func LoadRender(lookup Lookup) (Render, error) {
	var r Render
	if err := Read(lookup, &r); err != nil {
		return Render{}, fmt.Errorf("reading render's configuration from the COBRANCH_ variables: %w", err)
	}
	if r.URL != "" && r.Token == "" {
		return Render{}, errors.New("COBRANCH_UPLOAD_URL needs COBRANCH_TOKEN, the delivery's token")
	}
	return r, nil
}

// Release configures `cobranch release` in a Helm root's pod: the cluster route through which it reaches the
// environment's cluster, where it reports its release, and the delivery's token, which both take.
type Release struct {
	ClusterURL string `envconfig:"CLUSTER_URL" required:"true"`
	ReportURL  string `envconfig:"RELEASE_REPORT_URL" required:"true"`
	Token      string `envconfig:"TOKEN" required:"true"`
}

// LoadRelease reads release's configuration through lookup, the variables a Helm root's pod's container gets.
func LoadRelease(lookup Lookup) (Release, error) {
	var r Release
	if err := Read(lookup, &r); err != nil {
		return Release{}, fmt.Errorf("reading release's configuration from the COBRANCH_ variables: %w", err)
	}
	return r, nil
}

// Terraform configures `cobranch terraform` in a delivery's pod: what it runs, where it reports each root, the
// delivery's token it reports with, and the checkout it runs in.
type Terraform struct {
	// Run is the run, a JSON document: what to do, the command, the workspace and the roots.
	Run       string `envconfig:"TERRAFORM" required:"true"`
	ReportURL string `envconfig:"TERRAFORM_REPORT_URL" required:"true"`
	Token     string `envconfig:"TOKEN" required:"true"`
	Workspace string `envconfig:"WORKSPACE" default:"/workspace"`
}

// TerraformVariables are the variables of a delivery's pod that its Terraform command, and the providers it runs,
// never get: the run itself, which holds every root's environment. They do get the delivery's token and
// COBRANCH_ID_TOKEN_URL, as a job's run gets its own, to ask for the ID tokens they prove themselves to clouds with.
var TerraformVariables = []string{Prefix + "_TERRAFORM"}

// LoadTerraform reads terraform's configuration through lookup, the variables a delivery's pod's Terraform
// container gets.
func LoadTerraform(lookup Lookup) (Terraform, error) {
	var t Terraform
	if err := Read(lookup, &t); err != nil {
		return Terraform{}, fmt.Errorf("reading terraform's configuration from the COBRANCH_ variables: %w", err)
	}
	return t, nil
}

// Image configures `cobranch image` in the pod of a delivery's image root: what it copies, where it reports the root,
// and the delivery's token it reports with.
type Image struct {
	// Run is the run, a JSON document: what to do, the source, the destinations and how to sign in to each side.
	Run       string `envconfig:"IMAGE" required:"true"`
	ReportURL string `envconfig:"IMAGE_REPORT_URL" required:"true"`
	Token     string `envconfig:"TOKEN" required:"true"`
	// IDTokenURL is where the pod asks for the delivery's ID tokens, set when a registry takes one.
	IDTokenURL string `envconfig:"ID_TOKEN_URL"`
}

// LoadImage reads image's configuration through lookup, the variables an image root's pod's container gets.
func LoadImage(lookup Lookup) (Image, error) {
	var i Image
	if err := Read(lookup, &i); err != nil {
		return Image{}, fmt.Errorf("reading image's configuration from the COBRANCH_ variables: %w", err)
	}
	return i, nil
}

// Bucket configures `cobranch bucket` in the pod of a delivery's bucket root: what it publishes, where it reports
// the root, and the delivery's token it reports with.
type Bucket struct {
	// Run is the run, a JSON document: what to do, the artifact, the bucket, the rules and how to sign in.
	Run       string `envconfig:"BUCKET" required:"true"`
	ReportURL string `envconfig:"BUCKET_REPORT_URL" required:"true"`
	Token     string `envconfig:"TOKEN" required:"true"`
	// IDTokenURL is where the pod asks for the delivery's ID tokens, set when the bucket takes one.
	IDTokenURL string `envconfig:"ID_TOKEN_URL"`
}

// LoadBucket reads bucket's configuration through lookup, the variables a bucket root's pod's container gets.
func LoadBucket(lookup Lookup) (Bucket, error) {
	var b Bucket
	if err := Read(lookup, &b); err != nil {
		return Bucket{}, fmt.Errorf("reading bucket's configuration from the COBRANCH_ variables: %w", err)
	}
	return b, nil
}

// Install configures `cobranch install`, which copies Cobranch's own binary into ToolsDir, a volume a delivery's pod
// shares with the container that runs the repository's image.
type Install struct {
	ToolsDir string `envconfig:"TOOLS_DIR" default:"/cobranch-tools"`
}

// LoadInstall reads install's configuration through lookup.
func LoadInstall(lookup Lookup) (Install, error) {
	var i Install
	if err := Read(lookup, &i); err != nil {
		return Install{}, fmt.Errorf("reading install's configuration from the COBRANCH_ variables: %w", err)
	}
	return i, nil
}
