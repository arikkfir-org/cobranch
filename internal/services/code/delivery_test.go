package code_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

var previewsCluster = uuid.MustParse("6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b")
var parseDeliveryTests = []struct {
	name     string
	settings string
	want     code.DeliverySettings
	wantErr  string
}{
	{name: "an empty file", settings: ""},
	{name: "no delivery", settings: "branches:\n  main:\n"},
	{name: "a delivery of nothing", settings: "delivery:\n"},
	{name: "the design's example", settings: `delivery:
  targets:
    production:
      branches: [main]
      namespace: shop
    previews:
      branches: ["feature/**", "fix-*"]
      clusterSecretID: 6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b
      namespace: shop-${branch.slug}
  roots:
    - path: deploy/chart
      helm:
        release: shop
        valuesFiles: ["values-${target}.yaml"]
        values:
          image:
            tag: ${commit.short}
          replicas: 2
    - path: deploy/overlays/${target}
      kustomize: {}
    - path: deploy/extras
      targets: [previews]
      substitute: true
      adopt: true
`, want: code.DeliverySettings{
		Targets: []code.Target{
			{Name: "production", Branches: []string{"main"}, Namespace: "shop"},
			{Name: "previews", Branches: []string{"feature/**", "fix-*"}, ClusterSecretID: &previewsCluster, Namespace: "shop-${branch.slug}"},
		},
		Roots: []code.Root{
			{Path: "deploy/chart", Helm: &code.HelmRoot{Release: "shop", ValuesFiles: []string{"values-${target}.yaml"},
				Values: map[string]any{"image": map[string]any{"tag": "${commit.short}"}, "replicas": 2}}},
			{Path: "deploy/overlays/${target}", Kustomize: &code.KustomizeRoot{}},
			{Path: "deploy/extras", Targets: []string{"previews"}, Substitute: true, Adopt: true},
		},
	}},
	{name: "a chart with nothing set", settings: "delivery:\n  roots:\n    - path: chart\n      helm:\n",
		want: code.DeliverySettings{Roots: []code.Root{{Path: "chart", Helm: &code.HelmRoot{}}}}},
	{name: "a kustomization of null", settings: "delivery:\n  roots:\n    - path: k\n      kustomize:\n",
		want: code.DeliverySettings{Roots: []code.Root{{Path: "k", Kustomize: &code.KustomizeRoot{}}}}},
	{name: "an escaped variable", settings: "delivery:\n  roots:\n    - path: $${dir}\n",
		want: code.DeliverySettings{Roots: []code.Root{{Path: "$${dir}"}}}},
	{name: "beside other keys", settings: "branches:\n  main:\ndelivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: prod\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "prod", Branches: []string{"main"}, Namespace: "prod"}}}},
	{name: "not a mapping", settings: "- delivery\n", wantErr: "/cobranch.yaml: line 1: the settings must be a mapping"},
	{name: "delivery twice", settings: "delivery:\ndelivery:\n", wantErr: `/cobranch.yaml: line 2: the settings names "delivery" twice`},
	{name: "delivery as a list", settings: "delivery: [prod]\n", wantErr: "/cobranch.yaml: line 1: delivery must be a mapping"},
	{name: "an unknown key", settings: "delivery:\n  clusters: {}\n", wantErr: `/cobranch.yaml: line 2: delivery takes no "clusters"`},
	{name: "targets as a list", settings: "delivery:\n  targets: [prod]\n", wantErr: "/cobranch.yaml: line 2: targets must map targets' names to their settings"},
	{name: "a target's bad name", settings: "delivery:\n  targets:\n    Prod:\n      branches: [main]\n      namespace: p\n",
		wantErr: "/cobranch.yaml: line 3: a target's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"},
	{name: "a target twice", settings: "delivery:\n  targets:\n    prod:\n    prod:\n", wantErr: `/cobranch.yaml: line 4: targets names "prod" twice`},
	{name: "a target of nothing", settings: "delivery:\n  targets:\n    prod:\n", wantErr: "/cobranch.yaml: line 3: prod needs branches"},
	{name: "a target's unknown key", settings: "delivery:\n  targets:\n    prod:\n      branch: main\n", wantErr: `/cobranch.yaml: line 4: prod takes no "branch"`},
	{name: "a target without branches", settings: "delivery:\n  targets:\n    prod:\n      namespace: p\n", wantErr: "/cobranch.yaml: line 4: prod needs branches"},
	{name: "branches as a string", settings: "delivery:\n  targets:\n    prod:\n      branches: main\n      namespace: p\n",
		wantErr: "/cobranch.yaml: line 4: branches must list one or more branch patterns"},
	{name: "no branches", settings: "delivery:\n  targets:\n    prod:\n      branches: []\n      namespace: p\n",
		wantErr: "/cobranch.yaml: line 4: branches must list one or more branch patterns"},
	{name: "every branch but main", settings: "delivery:\n  targets:\n    preview:\n      branches: [\"**\", \"!main\"]\n      namespace: p\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "preview", Branches: []string{"**", "!main"}, Namespace: "p"}}}},
	{name: "a bare exclusion", settings: "delivery:\n  targets:\n    preview:\n      branches: [\"**\", \"!\"]\n      namespace: p\n",
		wantErr: `/cobranch.yaml: line 4: branches lists a bare !, which excludes nothing: write the pattern it excludes after it, such as "!main"`},
	{name: "an unquoted exclusion", settings: "delivery:\n  targets:\n    preview:\n      branches:\n        - \"**\"\n        - !main\n      namespace: p\n",
		wantErr: `/cobranch.yaml: line 6: branches: quote a pattern that starts with !, such as "!main"`},
	{name: "a cluster that isn't an ID", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      clusterSecretID: production\n      namespace: p\n",
		wantErr: "/cobranch.yaml: line 5: clusterSecretID must be the ID of the secret that holds its kubeconfig"},
	{name: "a target without a namespace", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "prod", Branches: []string{"main"}, NamespaceOmitted: true}}}},
	{name: "a target's account", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      serviceAccount: deliverer\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "prod", Branches: []string{"main"}, NamespaceOmitted: true, ServiceAccount: "deliverer"}}}},
	{name: "an account that isn't a name", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      serviceAccount: Deliverer_1\n",
		wantErr: "/cobranch.yaml: line 5: serviceAccount must be a ServiceAccount's name: 1 to 63 lowercase letters, digits and '-', starting and ending with a letter or digit"},
	{name: "an account naming a variable", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      serviceAccount: d-${branch.slug}\n",
		wantErr: "/cobranch.yaml: line 5: serviceAccount must be a ServiceAccount's name: 1 to 63 lowercase letters, digits and '-', starting and ending with a letter or digit"},
	{name: "an account in another cluster", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      clusterSecretID: 6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b\n      serviceAccount: deliverer\n",
		wantErr: "/cobranch.yaml: line 6: serviceAccount is for this installation's own cluster: a target with a clusterSecretID delivers as its kubeconfig's identity"},
	{name: "a namespace that is a number", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: 42\n",
		wantErr: "/cobranch.yaml: line 5: namespace must be a string"},
	{name: "a namespace naming itself", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: x-${namespace}\n",
		wantErr: "/cobranch.yaml: line 5: a namespace takes no ${namespace}: an environment keeps one namespace"},
	{name: "a namespace naming the commit", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: x-${commit.short}\n",
		wantErr: "/cobranch.yaml: line 5: a namespace takes no ${commit.short}: an environment keeps one namespace"},
	{name: "an unknown variable", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: x-${env}\n",
		wantErr: "/cobranch.yaml: line 5: ${env} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
	{name: "a URL", settings: "delivery:\n  targets:\n    preview:\n      branches: [\"feature/**\"]\n      namespace: p-${branch.slug}\n      url: https://${branch.slug}.${namespace}.example.com\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "preview", Branches: []string{"feature/**"}, Namespace: "p-${branch.slug}",
			URL: "https://${branch.slug}.${namespace}.example.com"}}}},
	{name: "a URL naming the commit", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: p\n      url: https://${commit.short}.example.com\n",
		wantErr: "/cobranch.yaml: line 6: a URL takes no ${commit.short}: an environment keeps one URL"},
	{name: "a URL that is no address", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: p\n      url: example.com\n",
		wantErr: "/cobranch.yaml: line 6: a URL starts with https:// or http://"},
	{name: "namespace labels", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        pod-security.kubernetes.io/enforce: restricted\n        team: web\n        empty: \"\"\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "preview", Branches: []string{"main"}, ClusterSecretID: &labelsCluster, Namespace: "p",
			NamespaceLabels: map[string]string{"pod-security.kubernetes.io/enforce": "restricted", "team": "web", "empty": ""}}}}},
	{name: "namespace labels on the installation's cluster", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: p\n      namespaceLabels:\n        team: web\n",
		want: code.DeliverySettings{Targets: []code.Target{{Name: "prod", Branches: []string{"main"}, Namespace: "p", NamespaceLabels: map[string]string{"team": "web"}}}}},
	{name: "namespace labels as a list", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        - team\n",
		wantErr: "/cobranch.yaml: line 8: namespaceLabels must map one or more label keys to their values"},
	{name: "a label that is no key", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        team web: x\n",
		wantErr: `/cobranch.yaml: line 8: "team web" is not a label key`},
	{name: "a label of Cobranch's", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        cobranch.dev/environment: x\n",
		wantErr: `/cobranch.yaml: line 8: label "cobranch.dev/environment" is Cobranch's or Kubernetes' own`},
	{name: "a label under Cobranch's subdomain", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        jobs.cobranch.dev/x: y\n",
		wantErr: `/cobranch.yaml: line 8: label "jobs.cobranch.dev/x" is Cobranch's or Kubernetes' own`},
	{name: "a label of Kubernetes'", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        kubernetes.io/metadata.name: other\n",
		wantErr: `/cobranch.yaml: line 8: label "kubernetes.io/metadata.name" is Cobranch's or Kubernetes' own`},
	{name: "the manager's label", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        app.kubernetes.io/managed-by: me\n",
		wantErr: `/cobranch.yaml: line 8: label "app.kubernetes.io/managed-by" is Cobranch's or Kubernetes' own`},
	{name: "a label's value as a number", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        tier: 1\n",
		wantErr: "/cobranch.yaml: line 8: label tier's value must be a string of up to 63 letters, digits, '-', '_' and '.', starting and ending with a letter or digit"},
	{name: "a label's bad value", settings: "delivery:\n  targets:\n    preview:\n      branches: [main]\n      clusterSecretID: 0190a3a5-1111-7000-8000-000000000001\n      namespace: p\n      namespaceLabels:\n        tier: -web\n",
		wantErr: "/cobranch.yaml: line 8: label tier's value must be a string of up to 63 letters, digits, '-', '_' and '.', starting and ending with a letter or digit"},
	{name: "roots as a string", settings: "delivery:\n  roots: chart\n", wantErr: "/cobranch.yaml: line 2: roots must be a list of directories to render"},
	{name: "a root as a path", settings: "delivery:\n  roots: [chart]\n", wantErr: "/cobranch.yaml: line 2: a root must be a mapping"},
	{name: "a root's unknown key", settings: "delivery:\n  roots:\n    - path: c\n      chart: {}\n", wantErr: `/cobranch.yaml: line 4: a root takes no "chart"`},
	{name: "a root without a path", settings: "delivery:\n  roots:\n    - helm: {}\n", wantErr: "/cobranch.yaml: line 3: a root needs a path"},
	{name: "a root of both", settings: "delivery:\n  roots:\n    - path: c\n      helm: {}\n      kustomize: {}\n",
		wantErr: "/cobranch.yaml: line 5: a root renders with helm or kustomize, not both"},
	{name: "a kustomization with settings", settings: "delivery:\n  roots:\n    - path: k\n      kustomize:\n        prune: true\n",
		wantErr: `/cobranch.yaml: line 5: kustomize takes no "prune"`},
	{name: "a chart's unknown key", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        version: 1.0.0\n",
		wantErr: `/cobranch.yaml: line 5: helm takes no "version"`},
	{name: "a release that is a number", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        release: 7\n",
		wantErr: "/cobranch.yaml: line 5: release must be a string"},
	{name: "values files as a string", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        valuesFiles: values.yaml\n",
		wantErr: "/cobranch.yaml: line 5: valuesFiles must list one or more files"},
	{name: "a values file's unknown variable", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        valuesFiles:\n          - values-${env}.yaml\n",
		wantErr: "/cobranch.yaml: line 6: ${env} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
	{name: "values as a list", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        values: [a]\n",
		wantErr: "/cobranch.yaml: line 5: values must be a mapping"},
	{name: "a value's unknown variable", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        values:\n          image:\n            tag: ${sha}\n",
		wantErr: "/cobranch.yaml: line 7: ${sha} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
	{name: "a value's key naming a variable", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        values:\n          hosts:\n            ${target}: on\n",
		wantErr: `/cobranch.yaml: line 7: values' keys take no variables: "${target}"`},
	{name: "a value's key writing a variable", settings: "delivery:\n  roots:\n    - path: c\n      helm:\n        values:\n          $${target}: on\n",
		wantErr: `/cobranch.yaml: line 6: values' keys take no variables: "$${target}"`},
	{name: "a root's targets as a name", settings: "delivery:\n  roots:\n    - path: c\n      targets: prod\n",
		wantErr: "/cobranch.yaml: line 4: targets must list one or more targets' names"},
	{name: "a root's target twice", settings: "delivery:\n  roots:\n    - path: c\n      targets:\n        - prod\n        - prod\n",
		wantErr: "/cobranch.yaml: line 6: targets names \"prod\" twice"},
	{name: "a root's bad target", settings: "delivery:\n  roots:\n    - path: c\n      targets: [Prod]\n",
		wantErr: "/cobranch.yaml: line 4: targets must list one or more targets' names"},
	{name: "adopt as a string", settings: "delivery:\n  roots:\n    - path: c\n      adopt: \"yes\"\n",
		wantErr: "/cobranch.yaml: line 4: adopt must be true or false"},
	{name: "substitute as a string", settings: "delivery:\n  roots:\n    - path: c\n      substitute: \"yes\"\n",
		wantErr: "/cobranch.yaml: line 4: substitute must be true or false"},
	{name: "not YAML", settings: "delivery: [\n", wantErr: "/cobranch.yaml: line 1: did not find expected node content"},
}

// labelsCluster is the cluster of the namespace labels' tests.
var labelsCluster = uuid.MustParse("0190a3a5-1111-7000-8000-000000000001")

func TestParseSettingsDelivery(t *testing.T) {
	for _, tt := range parseDeliveryTests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			got := settings.Delivery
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
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseSettings().Delivery = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestExpand(t *testing.T) {
	values := map[string]string{"branch": "feature/login", "commit.short": "3b7d0c4"}
	tests := []struct {
		name, s, want string
		wantErr       bool
	}{
		{name: "nothing to expand", s: "shop", want: "shop"},
		{name: "one variable", s: "api-${branch}", want: "api-feature/login"},
		{name: "two variables", s: "${branch}@${commit.short}", want: "feature/login@3b7d0c4"},
		{name: "an escape", s: "$${branch} is ${branch}", want: "${branch} is feature/login"},
		{name: "a lone dollar", s: "cost: $5", want: "cost: $5"},
		{name: "a variable without a value", s: "${namespace}", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := code.Expand(tt.s, values)
			if tt.wantErr {
				if !errors.Is(err, code.ErrUnknownVariable) {
					t.Fatalf("Expand() = %q, %v, want ErrUnknownVariable", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Expand() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
