package code_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"cobranch.dev/internal/services/code"
)

var parseEnvironmentsTests = []struct {
	name     string
	settings string
	want     code.DeliverySettings
	wantErr  string
}{
	{name: "the design's example", settings: `delivery:
  options:
    kubernetes:
      clusterSecretID: 6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b
      driftInterval: 10m
  roots:
    kustomize:
      crds:
        path: deploy/manifests/crds
      app:
        path: deploy/overlays/${environment}
        dependsOn: [crds, chart]
    manifests:
      extra:
        path: deploy/extra
        substitute: true
        adopt: true
    helm:
      chart:
        path: deploy/chart
        dependsOn: [crds]
        release: shop
        valuesFiles: ["values-${environment}.yaml"]
        values:
          replicas: 2
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
        driftInterval: 1h
    preview:
      branches: ["feature/**"]
      kubernetes:
        clusterSecretID: 0190a3a5-1111-7000-8000-000000000001
        namespace: shop-${branch.slug}
        url: https://${branch.slug}.preview.example.com
        namespaceLabels:
          tier: web
`, want: code.DeliverySettings{
		Targets: []code.Target{
			{Name: "production", Branches: []string{"main"}, ClusterSecretID: &previewsCluster, Namespace: "shop",
				EveryRoot: true, DriftInterval: time.Hour},
			{Name: "preview", Branches: []string{"feature/**"}, ClusterSecretID: &labelsCluster, Namespace: "shop-${branch.slug}",
				URL: "https://${branch.slug}.preview.example.com", NamespaceLabels: map[string]string{"tier": "web"},
				EveryRoot: true, DriftInterval: 10 * time.Minute},
		},
		Roots: []code.Root{
			{Name: "crds", Path: "deploy/manifests/crds", Kustomize: &code.KustomizeRoot{}},
			{Name: "app", DependsOn: []string{"crds", "chart"}, Path: "deploy/overlays/${environment}", Kustomize: &code.KustomizeRoot{}},
			{Name: "extra", Path: "deploy/extra", Substitute: true, Adopt: true},
			{Name: "chart", DependsOn: []string{"crds"}, Path: "deploy/chart", Helm: &code.HelmRoot{Release: "shop", ValuesFiles: []string{"values-${environment}.yaml"},
				Values: map[string]any{"replicas": 2}}},
		},
	}},
	{name: "roots alone, as a branch that declares no environment has them", settings: "delivery:\n  roots:\n    manifests:\n      app:\n        path: deploy\n",
		want: code.DeliverySettings{Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "no options", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      kubernetes: {namespace: shop}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true}},
			Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "an environment in dry mode", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      dryRun: true\n      kubernetes: {namespace: shop}\n    preview:\n      branches: [\"feature/**\"]\n      dryRun: false\n      kubernetes: {namespace: \"shop-${branch.slug}\"}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true, DryRun: true},
			{Name: "preview", Branches: []string{"feature/**"}, Namespace: "shop-${branch.slug}", EveryRoot: true}},
			Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "a dry mode written with a capital", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      dryRun: True\n      kubernetes: {namespace: shop}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true, DryRun: true}},
			Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "an environment of every branch but main", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    preview:\n      branches: [\"**\", \"!main\"]\n      kubernetes: {namespace: \"shop-${branch.slug}\"}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "preview", Branches: []string{"**", "!main"}, Namespace: "shop-${branch.slug}", EveryRoot: true}},
			Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "an environment's bare exclusion", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    preview:\n      branches: [\"!\"]\n      kubernetes: {namespace: shop}\n",
		wantErr: `/cobranch.yaml: line 7: branches lists a bare !, which excludes nothing: write the pattern it excludes after it, such as "!main"`},
	{name: "a dry mode that is no boolean", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      dryRun: plan\n      kubernetes: {namespace: shop}\n",
		wantErr: "/cobranch.yaml: line 8: production's dryRun must be true or false"},
	{name: "environments beside targets", settings: "delivery:\n  targets:\n    production: {branches: [main], namespace: shop}\n  environments:\n    preview: {}\n",
		wantErr: "/cobranch.yaml: line 5: delivery declares environments or targets, not both"},
	{name: "roots by name beside targets", settings: "delivery:\n  targets:\n    production: {branches: [main], namespace: shop}\n  roots:\n    manifests:\n      app: {path: deploy}\n",
		wantErr: "/cobranch.yaml: line 3: delivery declares environments or targets, not both"},
	{name: "a list of roots beside environments", settings: "delivery:\n  roots:\n    - path: deploy\n  environments:\n",
		wantErr: "/cobranch.yaml: line 3: with environments, roots map each kind (terraform, image, bucket, kustomize, manifests, helm) to its roots by name"},
	{name: "an unknown option", settings: "delivery:\n  options:\n    docker: {}\n", wantErr: `/cobranch.yaml: line 3: options takes no "docker"`},
	{name: "an unknown Kubernetes option", settings: "delivery:\n  options:\n    kubernetes:\n      namespace: shop\n",
		wantErr: `/cobranch.yaml: line 4: kubernetes takes no "namespace"`},
	{name: "a drift interval that is no duration", settings: "delivery:\n  options:\n    kubernetes:\n      driftInterval: often\n",
		wantErr: "/cobranch.yaml: line 4: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
	{name: "a drift interval too short", settings: "delivery:\n  options:\n    kubernetes:\n      driftInterval: 10s\n",
		wantErr: "/cobranch.yaml: line 4: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
	{name: "a drift interval too long", settings: "delivery:\n  options:\n    kubernetes:\n      driftInterval: 48h\n",
		wantErr: "/cobranch.yaml: line 4: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
	{name: "an unknown kind of root", settings: "delivery:\n  roots:\n    docker:\n      app: {path: deploy}\n", wantErr: `/cobranch.yaml: line 3: roots takes no "docker"`},
	{name: "a kind as a list", settings: "delivery:\n  roots:\n    helm: [chart]\n", wantErr: "/cobranch.yaml: line 3: helm must map roots' names to their settings"},
	{name: "a root's bad name", settings: "delivery:\n  roots:\n    helm:\n      Chart: {path: c}\n",
		wantErr: "/cobranch.yaml: line 4: a root's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"},
	{name: "a name of two kinds", settings: "delivery:\n  roots:\n    kustomize:\n      app: {path: k}\n    helm:\n      app: {path: c}\n",
		wantErr: `/cobranch.yaml: line 6: roots names "app" twice: a name is one root's, whatever its kind`},
	{name: "a named root without a path", settings: "delivery:\n  roots:\n    helm:\n      chart: {release: shop}\n", wantErr: "/cobranch.yaml: line 4: chart needs a path, or a chart"},
	{name: "a named root of nothing", settings: "delivery:\n  roots:\n    helm:\n      chart:\n", wantErr: "/cobranch.yaml: line 4: chart needs a path, or a chart"},
	{name: "a kustomization without a path", settings: "delivery:\n  roots:\n    kustomize:\n      app: {dependsOn: []}\n", wantErr: "/cobranch.yaml: line 4: app needs a path"},
	{name: "a kustomization with a release", settings: "delivery:\n  roots:\n    kustomize:\n      app: {path: k, release: shop}\n",
		wantErr: `/cobranch.yaml: line 4: app takes no "release"`},
	{name: "a named root's unknown variable", settings: "delivery:\n  roots:\n    manifests:\n      app:\n        path: deploy/${env}\n",
		wantErr: "/cobranch.yaml: line 5: ${env} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
	{name: "environments as a list", settings: "delivery:\n  environments: [production]\n", wantErr: "/cobranch.yaml: line 2: environments must map environments' names to their settings"},
	{name: "an environment's bad name", settings: "delivery:\n  environments:\n    Production: {}\n",
		wantErr: "/cobranch.yaml: line 3: an environment's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"},
	{name: "an environment of nothing", settings: "delivery:\n  environments:\n    production:\n", wantErr: "/cobranch.yaml: line 3: production needs branches, or tags"},
	{name: "an environment's unknown key", settings: "delivery:\n  environments:\n    production:\n      namespace: shop\n",
		wantErr: `/cobranch.yaml: line 4: production takes no "namespace"`},
	{name: "an environment without branches", settings: "delivery:\n  environments:\n    production:\n      kubernetes: {namespace: shop}\n",
		wantErr: "/cobranch.yaml: line 4: production needs branches, or tags"},
	{name: "an environment that lists roots", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app]\n      kubernetes: {namespace: shop}\n",
		wantErr: "/cobranch.yaml: line 8: production lists roots, and an environment delivers every root: order them with their dependsOn"},
	{name: "an environment without kubernetes", settings: "delivery:\n  options:\n    kubernetes: {driftInterval: 5m}\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, NamespaceOmitted: true, EveryRoot: true,
			DriftInterval: 5 * time.Minute}}, Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "an environment without a namespace", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      kubernetes: {driftInterval: 5m, serviceAccount: deliverer}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, NamespaceOmitted: true, ServiceAccount: "deliverer",
			EveryRoot: true, DriftInterval: 5 * time.Minute}}, Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "an account in another cluster", settings: "delivery:\n  options:\n    kubernetes: {clusterSecretID: 6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b}\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      kubernetes: {serviceAccount: deliverer}\n",
		wantErr: "/cobranch.yaml: line 10: serviceAccount is for this installation's own cluster: a target with a clusterSecretID delivers as its kubeconfig's identity"},
	{name: "kubernetes without a Kubernetes root", settings: "delivery:\n  environments:\n    production:\n      branches: [main]\n      kubernetes: {namespace: shop}\n",
		wantErr: "/cobranch.yaml: line 5: roots declares no Kubernetes root, so production takes no kubernetes"},
	{name: "a root that depends on one nothing declares", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy, dependsOn: [crds]}\n",
		wantErr: `/cobranch.yaml: line 3: app depends on root "crds", which roots doesn't declare`},
	{name: "a root that depends on itself", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy, dependsOn: [app]}\n",
		wantErr: "/cobranch.yaml: line 4: app depends on itself"},
	{name: "a root that depends on one twice", settings: "delivery:\n  roots:\n    manifests:\n      crds: {path: crds}\n      app: {path: deploy, dependsOn: [crds, crds]}\n",
		wantErr: `/cobranch.yaml: line 5: dependsOn names "crds" twice`},
	{name: "dependsOn that is no list", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy, dependsOn: crds}\n",
		wantErr: "/cobranch.yaml: line 4: dependsOn must list one or more roots' names"},
	{name: "roots that depend on each other in a circle, across kinds", settings: "delivery:\n  roots:\n    terraform:\n      cloud: {path: infra, dependsOn: [app]}\n    kustomize:\n      crds: {path: crds, dependsOn: [cloud]}\n    manifests:\n      app: {path: deploy, dependsOn: [crds]}\n",
		wantErr: "/cobranch.yaml: line 3: roots depend on each other in a circle: cloud, then app, then crds, then cloud"},
}

func TestParseSettingsEnvironments(t *testing.T) {
	for _, tt := range parseEnvironmentsTests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := settings.Delivery; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseSettings().Delivery = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestTargetRecorded reads a target as a push recorded it: an environment recorded while environments listed their
// roots delivers every root, as one recorded since does, and a target that never was an environment doesn't.
func TestTargetRecorded(t *testing.T) {
	tests := []struct {
		name     string
		recorded string
		want     code.Target
	}{
		{name: "an environment that listed its roots", recorded: `{"name":"production","branches":["main"],"namespace":"shop","roots":["crds","app"]}`,
			want: code.Target{Name: "production", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true}},
		{name: "an environment", recorded: `{"name":"production","branches":["main"],"namespace":"shop","everyRoot":true}`,
			want: code.Target{Name: "production", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true}},
		{name: "a target", recorded: `{"name":"production","branches":["main"],"namespace":"shop"}`,
			want: code.Target{Name: "production", Branches: []string{"main"}, Namespace: "shop"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got code.Target
			if err := json.Unmarshal([]byte(tt.recorded), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("target = %+v, want %+v", got, tt.want)
			}
		})
	}
}
