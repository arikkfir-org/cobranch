package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// controllerEnv is what the chart renders for a controller, with changes; an empty value unsets its variable.
func controllerEnv(changes map[string]string) map[string]string {
	env := map[string]string{"COBRANCH_JOBS_SCRIPT_IMAGE": "cobranch:v1", "COBRANCH_JOBS_CHECKOUT_IMAGE": "cobranch:v1",
		"COBRANCH_JOBS_NAMESPACE_PREFIX": "cobranch-jobs-", "COBRANCH_JOBS_INSTALLATION": "cobranch-cobranch", "COBRANCH_JOBS_RELEASE_NAMESPACE": "cobranch",
		"COBRANCH_JOBS_SERVICE_ACCOUNT": "cobranch-controller", "COBRANCH_JOBS_RELEASE": "cobranch", "COBRANCH_JOBS_RUNNER_ROLE": "cobranch-cobranch-jobs-runner",
		"COBRANCH_JOBS_OWNER_ROLE": "cobranch-cobranch-controller"}
	maps.Copy(env, changes)
	maps.DeleteFunc(env, func(_, v string) bool { return v == "" })
	return env
}

// controllerCase is a test of LoadController: the environment, and what it reads from it or the error it names.
type controllerCase struct {
	name    string
	env     map[string]string
	check   func(Controller) bool
	wantErr string
}

func TestLoadController(t *testing.T) {
	checkControllers(t, []controllerCase{
		{name: "defaults", env: controllerEnv(nil), check: func(c Controller) bool {
			return c.PollInterval == 5*time.Second && c.SweepInterval == 5*time.Minute && c.PodsEnabled && c.Lease == 2*time.Minute &&
				c.Timeout == time.Hour && c.MaxTimeout == 24*time.Hour && c.LogsMaxBytes == 10<<20 && c.PodSecurity == "baseline" &&
				c.Quota.Value == nil && c.Affinity.Value == nil && c.OwnerRole == "cobranch-cobranch-controller" && c.Agents.Image == "cobranch:v1" &&
				c.Agents.Timeout == 24*time.Hour && c.Agents.IdleTimeout == 30*time.Minute && c.Agents.MaxTurns == 200 && c.Agents.ShellTimeout == 10*time.Minute &&
				c.Agents.MaxTokens == 8192 && c.Agents.Resources.Value.Limits == nil && len(c.InClusterRepositories.Value) == 0 &&
				c.RenderTimeout == 10*time.Minute && c.HealthInterval == 15*time.Second &&
				c.MaxKeptRenders == 10 && c.DriftInterval == 10*time.Minute && c.BackoffInitial == 30*time.Second && c.BackoffRetries == 5 && c.TeardownTimeout == 10*time.Minute && len(c.ClustersAllowedCIDRs) == 0 &&
				c.VersionRangeInterval == 30*time.Second
		}},
		{name: "the chart's maps and lists", env: controllerEnv(map[string]string{
			"COBRANCH_JOBS_NAMESPACE_LABELS": `{"example.com/team":"ci"}`, "COBRANCH_JOBS_EGRESS_EXCEPT": "10.0.0.0/8,fc00::/7",
			"COBRANCH_JOBS_EGRESS_DNS":     `[{"podSelector":{"matchLabels":{"k8s-app":"kube-dns"}},"namespaceSelector":{}}]`,
			"COBRANCH_JOBS_EGRESS_GATEWAY": `[{"to":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"traefik"}}}],"ports":[{"port":8443}]}]`,
			"COBRANCH_JOBS_RESOURCES":      `{"requests":{"cpu":"100m"},"limits":{"memory":"1Gi"}}`, "COBRANCH_JOBS_QUOTA": `{"pods":"10"}`,
			"COBRANCH_JOBS_TOLERATIONS": `[{"key":"pool","operator":"Equal","value":"ci","effect":"NoSchedule"}]`,
			"COBRANCH_JOBS_AFFINITY":    `{"nodeAffinity":{}}`, "COBRANCH_JOBS_IMAGE_PULL_SECRETS": "registry,mirror"}),
			check: func(c Controller) bool {
				return c.NamespaceLabels.Value["example.com/team"] == "ci" && len(c.EgressExcept) == 2 && len(c.EgressDNS.Value) == 1 &&
					len(c.EgressGateway.Value) == 1 && c.EgressGateway.Value[0].Ports[0].Port.IntValue() == 8443 &&
					c.Resources.Value.Limits.Memory().String() == "1Gi" && c.Quota.Value.Pods().String() == "10" &&
					len(c.Tolerations.Value) == 1 && c.Affinity.Value.NodeAffinity != nil &&
					slices.Equal(c.ImagePullSecrets, []string{"registry", "mirror"})
			}},
		{name: "no checkout image", env: controllerEnv(map[string]string{"COBRANCH_JOBS_CHECKOUT_IMAGE": ""}), wantErr: "JOBS_CHECKOUT_IMAGE"},
		{name: "no owner role", env: controllerEnv(map[string]string{"COBRANCH_JOBS_OWNER_ROLE": ""}), wantErr: "JOBS_OWNER_ROLE"},
		{name: "a gateway that isn't JSON", env: controllerEnv(map[string]string{"COBRANCH_JOBS_EGRESS_GATEWAY": "traefik:8443"}), wantErr: "JOBS_EGRESS_GATEWAY"},
		{name: "resources that aren't JSON", env: controllerEnv(map[string]string{"COBRANCH_JOBS_RESOURCES": "cpu=1"}), wantErr: "JOBS_RESOURCES"},
		{name: "a default beyond the most", env: controllerEnv(map[string]string{"COBRANCH_JOBS_TIMEOUT": "25h"}), wantErr: "within the most"},
		{name: "an artifact's default size beyond the most", env: controllerEnv(map[string]string{"COBRANCH_JOBS_ARTIFACTS_MAX_SIZE": "500Mi"}),
			wantErr: "an artifact's default size must be within the most"},
		{name: "no poll", env: controllerEnv(map[string]string{"COBRANCH_JOBS_POLL_INTERVAL": "0s"}), wantErr: "must be positive"},
	})
}

func TestLoadControllerAgents(t *testing.T) {
	checkControllers(t, []controllerCase{
		{name: "agents' own", env: controllerEnv(map[string]string{"COBRANCH_AGENTS_IMAGE": "tools:v2", "COBRANCH_AGENTS_TIMEOUT": "2h",
			"COBRANCH_AGENTS_IDLE_TIMEOUT": "5m", "COBRANCH_AGENTS_MAX_TURNS": "50", "COBRANCH_AGENTS_RESOURCES": `{"limits":{"memory":"4Gi"}}`}),
			check: func(c Controller) bool {
				return c.Agents.Image == "tools:v2" && c.Agents.Timeout == 2*time.Hour && c.Agents.IdleTimeout == 5*time.Minute && c.Agents.MaxTurns == 50 &&
					c.Agents.Resources.Value.Limits.Memory().String() == "4Gi"
			}},
		{name: "no turns", env: controllerEnv(map[string]string{"COBRANCH_AGENTS_MAX_TURNS": "0"}), wantErr: "COBRANCH_AGENTS_MAX_TURNS"},
		{name: "no idle time", env: controllerEnv(map[string]string{"COBRANCH_AGENTS_IDLE_TIMEOUT": "0s"}), wantErr: "COBRANCH_AGENTS_IDLE_TIMEOUT"},
		{name: "a provider's gateway", env: controllerEnv(map[string]string{"COBRANCH_AGENTS_PROVIDER_URLS": `{"anthropic":"https://gateway.example.com/anthropic"}`}),
			check: func(c Controller) bool {
				return c.Agents.ProviderURLs.Value["anthropic"] == "https://gateway.example.com/anthropic"
			}},
		{name: "a provider's gateway that isn't a URL", env: controllerEnv(map[string]string{"COBRANCH_AGENTS_PROVIDER_URLS": `{"anthropic":"gateway:8080"}`}),
			wantErr: "COBRANCH_AGENTS_PROVIDER_URLS names anthropic"},
	})
}

func TestLoadControllerDelivery(t *testing.T) {
	checkControllers(t, []controllerCase{
		{name: "renders' settings", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_RENDER_TIMEOUT": "5m", "COBRANCH_DELIVERY_RENDER_RESOURCES": `{"limits":{"memory":"512Mi"}}`}),
			check: func(c Controller) bool {
				return c.RenderTimeout == 5*time.Minute && c.RenderResources.Value.Limits.Memory().String() == "512Mi" && c.PodSecurity == "baseline"
			}},
		{name: "repositories that deliver into this cluster", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}]`,
			"COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE": "cobranch-cobranch-delivery-impersonation"}),
			check: func(c Controller) bool {
				listed := c.InClusterRepositories.Value
				return len(listed) == 1 && listed[0].ID.String() == "0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90" && c.InClusterPodSecurity == "restricted" &&
					c.InClusterAccountRole == "admin" && c.InClusterImpersonationRole == "cobranch-cobranch-delivery-impersonation"
			}},
		{name: "a Pod Security level of the operator's", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_POD_SECURITY": "baseline"}),
			check: func(c Controller) bool { return c.InClusterPodSecurity == "baseline" }},
		{name: "a Pod Security level Kubernetes doesn't know", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_POD_SECURITY": "strict"}),
			wantErr: "privileged, baseline or restricted"},
		{name: "a listed repository that names an account", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90","serviceAccount":{"namespace":"platform","name":"deliverer"}}]`,
			"COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE": "cobranch-cobranch-delivery-impersonation"}),
			wantErr: "an entry takes only id"},
		{name: "a listed repository that names an account per environment", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90","environments":{"production":{"serviceAccount":{"namespace":"site","name":"deliverer"}}}}]`,
			"COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE": "cobranch-cobranch-delivery-impersonation"}),
			wantErr: "an entry takes only id"},
		{name: "listed repositories without the impersonation role", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}]`}),
			wantErr: "COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE"},
		{name: "a listed repository without its ID", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{}]`,
			"COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE": "cobranch-cobranch-delivery-impersonation"}),
			wantErr: "entry 1 has no id"},
		{name: "a repository listed twice", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"},{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}]`,
			"COBRANCH_DELIVERY_IN_CLUSTER_IMPERSONATION_ROLE": "cobranch-cobranch-delivery-impersonation"}),
			wantErr: "twice"},
		{name: "listed repositories without pods", env: controllerEnv(map[string]string{"COBRANCH_JOBS_PODS_ENABLED": "false", "COBRANCH_DELIVERY_IN_CLUSTER_REPOSITORIES": `[{"id":"0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"}]`}),
			wantErr: "COBRANCH_JOBS_PODS_ENABLED"},
		{name: "no render timeout", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_RENDER_TIMEOUT": "0s"}), wantErr: "must be positive"},
		{name: "no Terraform timeout", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_TERRAFORM_TIMEOUT": "0s"}), wantErr: "must be positive"},
		{name: "no image timeout", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_IMAGE_TIMEOUT": "0s"}), wantErr: "must be positive"},
		{name: "other clusters", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_DRIFT_INTERVAL": "1h", "COBRANCH_DELIVERY_TEARDOWN_TIMEOUT": "30m",
			"COBRANCH_DELIVERY_CLUSTERS_ALLOWED_CIDRS": "10.20.0.0/16,fd00:20::/64"}),
			check: func(c Controller) bool {
				return c.DriftInterval == time.Hour && c.TeardownTimeout == 30*time.Minute && slices.Equal(c.ClustersAllowedCIDRs, []string{"10.20.0.0/16", "fd00:20::/64"})
			}},
		{name: "no drift interval", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_DRIFT_INTERVAL": "0s"}), wantErr: "COBRANCH_DELIVERY_DRIFT_INTERVAL"},
		{name: "a version range interval", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_VERSION_RANGE_INTERVAL": "2m"}),
			check: func(c Controller) bool { return c.VersionRangeInterval == 2*time.Minute }},
		{name: "no version range interval", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_VERSION_RANGE_INTERVAL": "0s"}),
			wantErr: "COBRANCH_DELIVERY_VERSION_RANGE_INTERVAL"},
		{name: "no backoff", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_BACKOFF_INITIAL": "0s"}), wantErr: "COBRANCH_DELIVERY_BACKOFF_INITIAL"},
		{name: "negative retries", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_BACKOFF_RETRIES": "-1"}), wantErr: "COBRANCH_DELIVERY_BACKOFF_RETRIES"},
		{name: "no teardown timeout", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_TEARDOWN_TIMEOUT": "-1m"}), wantErr: "COBRANCH_DELIVERY_TEARDOWN_TIMEOUT"},
		{name: "no renders kept", env: controllerEnv(map[string]string{"COBRANCH_DELIVERY_RENDERS_MAX_KEPT": "0"}), wantErr: "COBRANCH_DELIVERY_RENDERS_MAX_KEPT"},
	})
}

// checkControllers runs tests against LoadController.
func checkControllers(t *testing.T, tests []controllerCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			got, err := LoadController()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("LoadController() = %v, want an error naming %s", err, tt.wantErr)
				}
				return
			}
			if err != nil || !tt.check(got) {
				t.Errorf("LoadController() = %+v, %v", got, err)
			}
		})
	}
}

func TestLoadCheckout(t *testing.T) {
	clean(t, map[string]string{"COBRANCH_GIT_URL": "http://git/acme/api.git", "COBRANCH_TOKEN": "cbr_t", "COBRANCH_SHA": "abc"})
	if got, err := LoadCheckout(); err != nil || got != (Checkout{GitURL: "http://git/acme/api.git", Token: "cbr_t", SHA: "abc", Workspace: "/workspace"}) {
		t.Errorf("LoadCheckout() = %+v, %v", got, err)
	}
	clean(t, map[string]string{"COBRANCH_GIT_URL": "http://git/acme/api.git", "COBRANCH_SHA": "abc"})
	if _, err := LoadCheckout(); err == nil {
		t.Error("LoadCheckout() without a token succeeded")
	}
}

func TestLoadImage(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Image
		wantErr bool
	}{
		{name: "the pod's variables", env: map[string]string{"COBRANCH_IMAGE": `{"action":"publish"}`, "COBRANCH_IMAGE_REPORT_URL": "http://rest/image-roots", "COBRANCH_TOKEN": "cbd_t"},
			want: Image{Run: `{"action":"publish"}`, ReportURL: "http://rest/image-roots", Token: "cbd_t"}},
		{name: "a registry that takes an ID token", env: map[string]string{"COBRANCH_IMAGE": `{}`, "COBRANCH_IMAGE_REPORT_URL": "http://rest/image-roots", "COBRANCH_TOKEN": "cbd_t",
			"COBRANCH_ID_TOKEN_URL": "http://rest/id-token"},
			want: Image{Run: `{}`, ReportURL: "http://rest/image-roots", Token: "cbd_t", IDTokenURL: "http://rest/id-token"}},
		{name: "no run", env: map[string]string{"COBRANCH_IMAGE_REPORT_URL": "http://rest/image-roots", "COBRANCH_TOKEN": "cbd_t"}, wantErr: true},
		{name: "no token", env: map[string]string{"COBRANCH_IMAGE": `{}`, "COBRANCH_IMAGE_REPORT_URL": "http://rest/image-roots"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			if got, err := LoadImage(); (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("LoadImage() = %+v, %v, want %+v, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestLoadBucket(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Bucket
		wantErr bool
	}{
		{name: "the pod's variables", env: map[string]string{"COBRANCH_BUCKET": `{"action":"publish"}`, "COBRANCH_BUCKET_REPORT_URL": "http://rest/bucket-roots", "COBRANCH_TOKEN": "cbd_t"},
			want: Bucket{Run: `{"action":"publish"}`, ReportURL: "http://rest/bucket-roots", Token: "cbd_t"}},
		{name: "a bucket that takes an ID token", env: map[string]string{"COBRANCH_BUCKET": `{}`, "COBRANCH_BUCKET_REPORT_URL": "http://rest/bucket-roots", "COBRANCH_TOKEN": "cbd_t",
			"COBRANCH_ID_TOKEN_URL": "http://rest/id-token"},
			want: Bucket{Run: `{}`, ReportURL: "http://rest/bucket-roots", Token: "cbd_t", IDTokenURL: "http://rest/id-token"}},
		{name: "no run", env: map[string]string{"COBRANCH_BUCKET_REPORT_URL": "http://rest/bucket-roots", "COBRANCH_TOKEN": "cbd_t"}, wantErr: true},
		{name: "no token", env: map[string]string{"COBRANCH_BUCKET": `{}`, "COBRANCH_BUCKET_REPORT_URL": "http://rest/bucket-roots"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clean(t, tt.env)
			if got, err := LoadBucket(); (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("LoadBucket() = %+v, %v, want %+v, error %t", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
