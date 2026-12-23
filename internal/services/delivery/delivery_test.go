package delivery_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

func TestTargetsOf(t *testing.T) {
	d := code.DeliverySettings{Targets: []code.Target{
		{Name: "production", Branches: []string{"main"}},
		{Name: "previews", Branches: []string{"feature/**", "main"}},
		{Name: "staging", Branches: []string{"release-*"}},
		{Name: "branches", Branches: []string{"**", "!main", "!release-*"}},
	}}
	tests := []struct {
		branch string
		want   []string
	}{
		{"main", []string{"production", "previews"}},
		{"feature/a/b", []string{"previews", "branches"}},
		{"release-2", []string{"staging"}},
		{"chore", []string{"branches"}},
	}
	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			var got []string
			for _, target := range delivery.TargetsOf(d, tt.branch) {
				got = append(got, target.Name)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("TargetsOf(%q) = %v, want %v", tt.branch, got, tt.want)
			}
		})
	}
}

func TestTarget(t *testing.T) {
	d := code.DeliverySettings{Targets: []code.Target{{Name: "production"}, {Name: "previews"}}}
	if got, err := delivery.Target(d, "previews"); err != nil || got.Name != "previews" {
		t.Errorf("Target(previews) = %+v, %v", got, err)
	}
	if _, err := delivery.Target(d, "staging"); !errors.Is(err, delivery.ErrInvalid) || err.Error() != "invalid delivery: no target staging" {
		t.Errorf("Target(staging) = %v, want ErrInvalid", err)
	}
}

func TestSlug(t *testing.T) {
	tests := []struct{ branch, want string }{
		{"main", "main"},
		{"feature/Login", "feature-login"},
		{"fix--this__now", "fix-this-now"},
		{"/leading/and/trailing/", "leading-and-trailing"},
		{"日本語", "branch"},
		{"", "branch"},
		{strings.Repeat("a", 40), strings.Repeat("a", 40)},
		{strings.Repeat("a", 45), strings.Repeat("a", 33) + "-52789e"},
		{strings.Repeat("a", 45) + "x", strings.Repeat("a", 33) + "-f032eb"},
		{strings.Repeat("a", 39) + "/b", strings.Repeat("a", 33) + "-5b0492"},
		{strings.Repeat("a", 32) + "/" + strings.Repeat("b", 20), strings.Repeat("a", 32) + "-ce811e"},
	}
	for _, tt := range tests {
		t.Run(tt.branch, func(t *testing.T) {
			if got := delivery.Slug(tt.branch); got != tt.want {
				t.Errorf("Slug(%q) = %q, want %q", tt.branch, got, tt.want)
			}
		})
	}
}

// planContext is the delivery the plans are for, and planVars its variables for target previews.
var planContext = delivery.Context{Branch: "feature/Login", Commit: "3b7d0c4e9f0a1b2c3d4e5f60718293a4b5c6d7e8", Repository: "shop", Organization: "acme"}
var planVars = map[string]string{"environment": "previews", "target": "previews", "branch": "feature/Login", "branch.slug": "feature-login",
	"commit": planContext.Commit, "commit.short": "3b7d0c4", "repository": "shop", "organization": "acme", "namespace": "shop-feature-login"}
var previews = code.Target{Name: "previews", Namespace: "${repository}-${branch.slug}"}
var planForTests = []struct {
	name        string
	roots       []code.Root
	target      code.Target
	planContext delivery.Context
	want        delivery.Plan
	wantErr     string
}{
	{name: "every kind", target: previews, planContext: planContext, roots: []code.Root{
		{Path: "deploy/chart/", Helm: &code.HelmRoot{ValuesFiles: []string{"values-${target}.yaml", "../shared.yaml"},
			Values: map[string]any{"image": map[string]any{"tag": "${commit.short}"}, "hosts": []any{"${branch.slug}.example.com"}, "replicas": 2}}},
		{Path: "deploy/overlays/${target}", Kustomize: &code.KustomizeRoot{}},
		{Path: "./deploy/extras", Substitute: true},
	}, want: delivery.Plan{Namespace: "shop-feature-login", Variables: planVars, Roots: []delivery.PlannedRoot{
		{Name: "1", Path: "deploy/chart", Kind: delivery.Helm, Release: "chart", ReleaseNamespace: "shop-feature-login", Timeout: code.DefaultHelmTimeout,
			ValuesFiles: []string{"deploy/chart/values-previews.yaml", "deploy/shared.yaml"},
			Values:      map[string]any{"image": map[string]any{"tag": "3b7d0c4"}, "hosts": []any{"feature-login.example.com"}, "replicas": 2}},
		{Name: "2", Path: "deploy/overlays/previews", Kind: delivery.Kustomize},
		{Name: "3", Path: "deploy/extras", Kind: delivery.Manifests, Substitute: true},
	}}},
	{name: "roots for other targets left out", target: code.Target{Name: "production", Namespace: "shop"}, planContext: planContext, roots: []code.Root{
		{Path: "a", Targets: []string{"previews"}},
		{Path: "b", Targets: []string{"previews", "production"}},
		{Path: "c"},
	}, want: delivery.Plan{Namespace: "shop", Variables: map[string]string{"environment": "production", "target": "production", "branch": "feature/Login", "branch.slug": "feature-login",
		"commit": planContext.Commit, "commit.short": "3b7d0c4", "repository": "shop", "organization": "acme", "namespace": "shop"},
		Roots: []delivery.PlannedRoot{{Name: "2", Path: "b", Kind: delivery.Manifests}, {Name: "3", Path: "c", Kind: delivery.Manifests}}}},
	{name: "a named release", target: previews, planContext: planContext, roots: []code.Root{{Path: "chart", Helm: &code.HelmRoot{Release: "shop-${branch.slug}"}}},
		want: delivery.Plan{Namespace: "shop-feature-login", Variables: planVars, Roots: []delivery.PlannedRoot{{Name: "1", Path: "chart", Kind: delivery.Helm,
			Release: "shop-feature-login", ReleaseNamespace: "shop-feature-login", Timeout: code.DefaultHelmTimeout}}}},
	{name: "a release of its own namespace", target: previews, planContext: planContext, roots: []code.Root{{Path: "chart", Helm: &code.HelmRoot{
		Namespace: "ingress-${branch.slug}", CreateNamespace: true, Timeout: 10 * time.Minute}}},
		want: delivery.Plan{Namespace: "shop-feature-login", Variables: planVars, Roots: []delivery.PlannedRoot{{Name: "1", Path: "chart", Kind: delivery.Helm,
			Release: "chart", ReleaseNamespace: "ingress-feature-login", CreateNamespace: true, Timeout: 10 * time.Minute}}}},
	{name: "two roots of one release", target: previews, planContext: planContext, roots: []code.Root{
		{Path: "services/a/chart", Helm: &code.HelmRoot{}}, {Path: "deploy"}, {Path: "services/b/chart", Helm: &code.HelmRoot{}}},
		wantErr: "invalid delivery: root 3: its release chart in namespace shop-feature-login is root 1's too"},
	{name: "one release name in two namespaces", target: previews, planContext: planContext, roots: []code.Root{
		{Path: "a/chart", Helm: &code.HelmRoot{}}, {Path: "b/chart", Helm: &code.HelmRoot{Namespace: "ingress"}}},
		want: delivery.Plan{Namespace: "shop-feature-login", Variables: planVars, Roots: []delivery.PlannedRoot{
			{Name: "1", Path: "a/chart", Kind: delivery.Helm, Release: "chart", ReleaseNamespace: "shop-feature-login", Timeout: code.DefaultHelmTimeout},
			{Name: "2", Path: "b/chart", Kind: delivery.Helm, Release: "chart", ReleaseNamespace: "ingress", Timeout: code.DefaultHelmTimeout}}}},
	{name: "a release namespace that isn't a DNS label", target: previews, planContext: planContext, roots: []code.Root{{Path: "chart",
		Helm: &code.HelmRoot{Namespace: "Ingress"}}}, wantErr: `invalid delivery: root 1: namespace "Ingress" is not a DNS label`},
	{name: "a short commit", target: code.Target{Name: "t", Namespace: "n-${commit.short}"}, planContext: delivery.Context{Branch: "main", Commit: "abc"},
		want: delivery.Plan{Namespace: "n-abc", Variables: map[string]string{"environment": "t", "target": "t", "branch": "main", "branch.slug": "main", "commit": "abc", "commit.short": "abc", "namespace": "n-abc"}}},
	{name: "a namespace naming what has no value", target: code.Target{Name: "t", Namespace: "${organization}-x"}, planContext: delivery.Context{Branch: "main"},
		wantErr: "invalid delivery: target t's namespace: unknown variable ${organization}"},
	{name: "a namespace that isn't a DNS label", target: code.Target{Name: "t", Namespace: "${branch}"}, planContext: planContext,
		wantErr: `invalid delivery: target t's namespace "feature/Login" is not a DNS label: 1 to 63 lowercase letters, digits and '-'`},
	{name: "a namespace too long", target: code.Target{Name: "t", Namespace: strings.Repeat("n", 30) + "-${branch.slug}-" + strings.Repeat("n", 30)}, planContext: planContext,
		wantErr: "is not a DNS label"},
	{name: "a path leaving the repository", target: previews, planContext: planContext, roots: []code.Root{{Path: "deploy/../../etc"}},
		wantErr: `invalid delivery: root 1: path "deploy/../../etc" must name a directory inside the repository`},
	{name: "an absolute path", target: previews, planContext: planContext, roots: []code.Root{{Path: "c"}, {Path: "/etc"}},
		wantErr: `invalid delivery: root 2: path "/etc" must name a directory inside the repository`},
	{name: "the repository's root", target: previews, planContext: planContext, roots: []code.Root{{Path: "deploy/.."}},
		wantErr: `invalid delivery: root 1: path "deploy/.." must name a directory inside the repository`},
	{name: "a values file leaving the repository", target: previews, planContext: planContext, roots: []code.Root{{Path: "chart", Helm: &code.HelmRoot{ValuesFiles: []string{"../../v.yaml"}}}},
		wantErr: `invalid delivery: root 1: values file ../../v.yaml: path "../v.yaml" must name a directory inside the repository`},
	{name: "a release Helm refuses", target: previews, planContext: planContext, roots: []code.Root{{Path: "Chart", Helm: &code.HelmRoot{}}},
		wantErr: `invalid delivery: root 1: release "Chart": at most 53 lowercase letters, digits, '-' and '.'`},
	{name: "a release too long", target: previews, planContext: planContext, roots: []code.Root{{Path: "c", Helm: &code.HelmRoot{Release: strings.Repeat("r", 54)}}},
		wantErr: "at most 53 lowercase letters"},
	{name: "a value naming what has no value", target: previews, planContext: delivery.Context{Branch: "main"}, roots: []code.Root{{Path: "c", Helm: &code.HelmRoot{Values: map[string]any{"a": []any{"${commit}"}}}}},
		wantErr: "invalid delivery: target previews's namespace: unknown variable ${repository}"},
	{name: "a value naming the commit it lacks", target: code.Target{Name: "t", Namespace: "n"}, planContext: delivery.Context{Branch: "main"},
		roots:   []code.Root{{Path: "c", Helm: &code.HelmRoot{Values: map[string]any{"a": []any{"${commit}"}}}}},
		wantErr: "invalid delivery: root 1: values.a[0]: unknown variable ${commit}"},
}

// namedRoots are roots as a file that declares environments has them.
var namedRoots = []code.Root{
	{Name: "crds", Path: "deploy/crds"},
	{Name: "app", DependsOn: []string{"crds"}, Path: "deploy/overlays/${environment}", Kustomize: &code.KustomizeRoot{}},
	{Name: "extra", Path: "deploy/extra", Substitute: true},
}

// TestPlanForEveryRoot plans every root of the commit for an environment, each with the roots it depends on, and
// one of them alone for the pod that renders it.
func TestPlanForEveryRoot(t *testing.T) {
	environment := previews
	environment.EveryRoot = true
	crds := delivery.PlannedRoot{Name: "crds", Path: "deploy/crds", Kind: delivery.Manifests}
	app := delivery.PlannedRoot{Name: "app", DependsOn: []string{"crds"}, Path: "deploy/overlays/previews", Kind: delivery.Kustomize}
	extra := delivery.PlannedRoot{Name: "extra", Path: "deploy/extra", Kind: delivery.Manifests, Substitute: true}
	tests := []struct {
		name    string
		root    string
		want    []delivery.PlannedRoot
		wantErr string
	}{
		{name: "every root, in the file's order", want: []delivery.PlannedRoot{crds, app, extra}},
		{name: "one root", root: "app", want: []delivery.PlannedRoot{app}},
		{name: "a root the commit doesn't declare", root: "chart",
			wantErr: "invalid delivery: target previews delivers no root chart in this commit's /cobranch.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := delivery.PlanFor(namedRoots, environment, planContext)
			if tt.root != "" {
				got, err = delivery.PlanRoot(namedRoots, environment, planContext, tt.root)
			}
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || err.Error() != tt.wantErr {
					t.Fatalf("plan = %v, want ErrInvalid %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Roots, tt.want) || got.Namespace != "shop-feature-login" {
				t.Errorf("plan = %+v in %q, want %+v in the environment's namespace", got.Roots, got.Namespace, tt.want)
			}
		})
	}
}

// TestPlanForCharts plans Helm roots that name a chart of a chart repository or a registry: they have no path, their
// release is the root's name unless they name one, and their values files are the repository's.
func TestPlanForCharts(t *testing.T) {
	environment := previews
	environment.EveryRoot = true
	proxy := code.Root{Name: "proxy", Helm: &code.HelmRoot{Chart: "traefik", Repository: "https://traefik.github.io/charts", Version: "42.0.0",
		ValuesFiles: []string{"deploy/traefik-${environment}.yaml"}}}
	metrics := code.Root{Name: "metrics", Helm: &code.HelmRoot{Chart: "oci://ghcr.io/example/charts/metrics", Version: "v1.2.3", Release: "edge-${branch.slug}"}}
	tests := []struct {
		name    string
		roots   []code.Root
		want    []delivery.PlannedRoot
		wantErr string
	}{
		{name: "a chart repository's and a registry's", roots: []code.Root{proxy, metrics}, want: []delivery.PlannedRoot{
			{Name: "proxy", Kind: delivery.Helm, Release: "proxy", ReleaseNamespace: "shop-feature-login", ValuesFiles: []string{"deploy/traefik-previews.yaml"},
				Timeout: code.DefaultHelmTimeout, Chart: "traefik", Repository: "https://traefik.github.io/charts", Version: "42.0.0"},
			{Name: "metrics", Kind: delivery.Helm, Release: "edge-feature-login", ReleaseNamespace: "shop-feature-login", Timeout: code.DefaultHelmTimeout,
				Chart: "oci://ghcr.io/example/charts/metrics", Version: "v1.2.3"},
		}},
		{name: "a chart's release that a chart of the commit has too", roots: []code.Root{proxy, {Name: "edge", Path: "deploy/proxy", Helm: &code.HelmRoot{}}},
			wantErr: "invalid delivery: root edge: its release proxy in namespace shop-feature-login is root proxy's too: give one of them a release of its own"},
		{name: "a values file leaving the repository", roots: []code.Root{{Name: "proxy", Helm: &code.HelmRoot{Chart: "traefik",
			Repository: "https://traefik.github.io/charts", Version: "42.0.0", ValuesFiles: []string{"../v.yaml"}}}},
			wantErr: `invalid delivery: root proxy: values file ../v.yaml: path "../v.yaml" must name a directory inside the repository`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := delivery.PlanFor(tt.roots, environment, planContext)
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || err.Error() != tt.wantErr {
					t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Roots, tt.want) {
				t.Errorf("PlanFor() = %+v, want %+v", got.Roots, tt.want)
			}
		})
	}
}

func TestPlanFor(t *testing.T) {
	for _, tt := range planForTests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := delivery.PlanFor(tt.roots, tt.target, tt.planContext)
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("PlanFor() =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestURLFor(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		c       delivery.Context
		want    string
		wantErr string
	}{
		{name: "none", url: "", c: planContext},
		{name: "a fixed address", url: "https://shop.example.com", c: planContext, want: "https://shop.example.com"},
		{name: "the branch and namespace", url: "https://${branch.slug}.${namespace}.${organization}.example.com/${repository}",
			c: planContext, want: "https://feature-login.shop-feature-login.acme.example.com/shop"},
		{name: "a variable without a value", url: "https://${repository}.example.com", c: delivery.Context{Branch: "main"},
			wantErr: "invalid delivery: target previews's URL: unknown variable ${repository}"},
		{name: "no host", url: "https:///${branch.slug}", c: planContext,
			wantErr: "invalid delivery: target previews's URL \"https:///feature-login\" is not an http or https address"},
		{name: "a host that breaks the address", url: "http://${branch}", c: delivery.Context{Branch: "a b/%zz"},
			wantErr: "is not an http or https address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := code.Target{Name: "previews", Namespace: "n", URL: tt.url}
			got, err := delivery.URLFor(target, tt.c, "shop-feature-login")
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("URLFor() = %q, %v, want ErrInvalid %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("URLFor() = %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestDefaultNamespace(t *testing.T) {
	long := strings.Repeat("a", 30)
	tests := []struct {
		name                                     string
		organization, repository, target, branch string
		want                                     string
	}{
		{name: "main", organization: "acme", repository: "shop", target: "production", branch: "main", want: "acme-shop-production-main"},
		{name: "a branch", organization: "acme", repository: "shop", target: "previews", branch: "feature/Login", want: "acme-shop-previews-feature-login"},
		{name: "a repository's dots and underscores", organization: "acme", repository: "my_shop.web", target: "production", branch: "main",
			want: "acme-my-shop-web-production-main"},
		{name: "past 63 characters", organization: "acme", repository: long, target: "previews", branch: long,
			want: "acme-" + long + "-previews-" + strings.Repeat("a", 11) + "-bdfb74"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := delivery.DefaultNamespace(tt.organization, tt.repository, tt.target, tt.branch)
			if got != tt.want || len(got) > 63 {
				t.Errorf("DefaultNamespace() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestServiceAccountOf(t *testing.T) {
	tests := []struct {
		name       string
		target     code.Target
		repository string
		want       string
	}{
		{name: "the target's", target: code.Target{ServiceAccount: "deliverer"}, repository: "shop", want: "deliverer"},
		{name: "the repository's slug", target: code.Target{}, repository: "shop", want: "shop"},
		{name: "a slug that isn't a name", target: code.Target{}, repository: "my_shop.web", want: "my-shop-web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := delivery.ServiceAccountOf(tt.target, tt.repository); got != tt.want {
				t.Errorf("ServiceAccountOf() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPlanForDefaultNamespace(t *testing.T) {
	target := code.Target{Name: "previews", NamespaceOmitted: true}
	roots := []code.Root{{Path: "deploy"}}
	got, err := delivery.PlanFor(roots, target, planContext)
	if err != nil {
		t.Fatal(err)
	}
	if got.Namespace != "acme-shop-previews-feature-login" || got.Variables["namespace"] != got.Namespace {
		t.Errorf("PlanFor() namespace = %q, variable %q, want acme-shop-previews-feature-login", got.Namespace, got.Variables["namespace"])
	}
	if _, err := delivery.PlanFor(roots, target, delivery.Context{Branch: "main"}); !errors.Is(err, delivery.ErrInvalid) {
		t.Errorf("PlanFor() without slugs = %v, want ErrInvalid", err)
	}
}
