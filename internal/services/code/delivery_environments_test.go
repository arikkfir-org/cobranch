package code_test

import (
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
    manifests:
      extra:
        path: deploy/extra
        substitute: true
    helm:
      chart:
        path: deploy/chart
        release: shop
        valuesFiles: ["values-${environment}.yaml"]
        values:
          replicas: 2
  environments:
    production:
      branches: [main]
      roots: [crds, chart, app]
      kubernetes:
        namespace: shop
        driftInterval: 1h
    preview:
      branches: ["feature/**"]
      roots: [crds, app, extra]
      kubernetes:
        clusterSecretID: 0190a3a5-1111-7000-8000-000000000001
        namespace: shop-${branch.slug}
        url: https://${branch.slug}.preview.example.com
        namespaceLabels:
          tier: web
`, want: code.DeliverySettings{
		Targets: []code.Target{
			{Name: "production", Branches: []string{"main"}, ClusterSecretID: &previewsCluster, Namespace: "shop",
				Roots: []string{"crds", "chart", "app"}, DriftInterval: time.Hour},
			{Name: "preview", Branches: []string{"feature/**"}, ClusterSecretID: &labelsCluster, Namespace: "shop-${branch.slug}",
				URL: "https://${branch.slug}.preview.example.com", NamespaceLabels: map[string]string{"tier": "web"},
				Roots: []string{"crds", "app", "extra"}, DriftInterval: 10 * time.Minute},
		},
		Roots: []code.Root{
			{Name: "crds", Path: "deploy/manifests/crds", Kustomize: &code.KustomizeRoot{}},
			{Name: "app", Path: "deploy/overlays/${environment}", Kustomize: &code.KustomizeRoot{}},
			{Name: "extra", Path: "deploy/extra", Substitute: true},
			{Name: "chart", Path: "deploy/chart", Helm: &code.HelmRoot{Release: "shop", ValuesFiles: []string{"values-${environment}.yaml"},
				Values: map[string]any{"replicas": 2}}},
		},
	}},
	{name: "roots alone, as a branch that declares no environment has them", settings: "delivery:\n  roots:\n    manifests:\n      app:\n        path: deploy\n",
		want: code.DeliverySettings{Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "no options", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app]\n      kubernetes: {namespace: shop}\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "production", Branches: []string{"main"}, Namespace: "shop", Roots: []string{"app"}}},
			Roots: []code.Root{{Name: "app", Path: "deploy"}}}},
	{name: "environments beside targets", settings: "delivery:\n  targets:\n    production: {branches: [main], namespace: shop}\n  environments:\n    preview: {}\n",
		wantErr: "/cobranch.yaml: line 5: delivery declares environments or targets, not both"},
	{name: "roots by name beside targets", settings: "delivery:\n  targets:\n    production: {branches: [main], namespace: shop}\n  roots:\n    manifests:\n      app: {path: deploy}\n",
		wantErr: "/cobranch.yaml: line 3: delivery declares environments or targets, not both"},
	{name: "a list of roots beside environments", settings: "delivery:\n  roots:\n    - path: deploy\n  environments:\n",
		wantErr: "/cobranch.yaml: line 3: with environments, roots map each kind (terraform, kustomize, manifests, helm) to its roots by name"},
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
	{name: "a named root without a path", settings: "delivery:\n  roots:\n    helm:\n      chart: {release: shop}\n", wantErr: "/cobranch.yaml: line 4: chart needs a path"},
	{name: "a named root of nothing", settings: "delivery:\n  roots:\n    helm:\n      chart:\n", wantErr: "/cobranch.yaml: line 4: chart needs a path"},
	{name: "a kustomization with a release", settings: "delivery:\n  roots:\n    kustomize:\n      app: {path: k, release: shop}\n",
		wantErr: `/cobranch.yaml: line 4: app takes no "release"`},
	{name: "a named root's unknown variable", settings: "delivery:\n  roots:\n    manifests:\n      app:\n        path: deploy/${env}\n",
		wantErr: "/cobranch.yaml: line 5: ${env} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
	{name: "environments as a list", settings: "delivery:\n  environments: [production]\n", wantErr: "/cobranch.yaml: line 2: environments must map environments' names to their settings"},
	{name: "an environment's bad name", settings: "delivery:\n  environments:\n    Production: {}\n",
		wantErr: "/cobranch.yaml: line 3: an environment's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"},
	{name: "an environment of nothing", settings: "delivery:\n  environments:\n    production:\n", wantErr: "/cobranch.yaml: line 3: production needs branches and roots"},
	{name: "an environment's unknown key", settings: "delivery:\n  environments:\n    production:\n      namespace: shop\n",
		wantErr: `/cobranch.yaml: line 4: production takes no "namespace"`},
	{name: "an environment without branches", settings: "delivery:\n  environments:\n    production:\n      roots: [app]\n",
		wantErr: "/cobranch.yaml: line 4: production needs branches"},
	{name: "an environment without roots", settings: "delivery:\n  environments:\n    production:\n      branches: [main]\n",
		wantErr: "/cobranch.yaml: line 4: production needs roots: the names of the roots it delivers, in order"},
	{name: "an environment of no roots", settings: "delivery:\n  environments:\n    production:\n      branches: [main]\n      roots: []\n",
		wantErr: "/cobranch.yaml: line 5: roots must list one or more roots' names"},
	{name: "a root listed twice", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app, app]\n",
		wantErr: `/cobranch.yaml: line 8: roots names "app" twice`},
	{name: "a root nothing declares", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app, chart]\n",
		wantErr: `/cobranch.yaml: line 8: production lists root "chart", which roots doesn't declare`},
	{name: "an environment without kubernetes", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app]\n",
		wantErr: "/cobranch.yaml: line 7: production needs kubernetes, with the namespace its roots deliver to"},
	{name: "an environment without a namespace", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app]\n      kubernetes: {driftInterval: 5m}\n",
		wantErr: "/cobranch.yaml: line 9: production needs a namespace"},
	{name: "namespace labels in the installation's cluster", settings: "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n      roots: [app]\n      kubernetes:\n        namespace: shop\n        namespaceLabels: {tier: web}\n",
		wantErr: "/cobranch.yaml: line 11: namespaceLabels needs a clusterSecretID: the installation's own cluster labels its namespaces itself"},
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
