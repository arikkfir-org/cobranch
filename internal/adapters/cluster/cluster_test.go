package cluster_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/services/code"
)

var (
	configMaps   = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	namespaces   = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	deployments  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	crds         = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
	clusterRoles = schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"}
)

// assetsEnv names the variable that holds the directory with the etcd and kube-apiserver binaries the tests start a
// throwaway API server from. CI sets it; without it, the tests that need one are skipped, except in CI, where they
// fail.
const assetsEnv = "COBRANCH_TEST_KUBE_ASSETS"

// server is the throwaway API server's client configuration, nil without assetsEnv, and stranger a user's it grants
// nothing: one who may discover its APIs and read nothing else.
var server, stranger *rest.Config

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run starts the throwaway API server when assetsEnv names its binaries, and runs the tests.
func run(m *testing.M) int {
	assets := os.Getenv(assetsEnv)
	if assets == "" {
		return m.Run()
	}
	env := &envtest.Environment{BinaryAssetsDirectory: assets}
	cfg, err := env.Start()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "starting the API server:", err) // stderr is gone; nothing to tell
		return 1
	}
	defer func() {
		if err := env.Stop(); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "stopping the API server:", err) // the run is over; nothing to tell
		}
	}()
	user, err := env.AddUser(envtest.User{Name: "stranger"}, nil)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "adding a user:", err) // stderr is gone; nothing to tell
		return 1
	}
	server, stranger = cfg, user.Config()
	return m.Run()
}

// fixture is the throwaway API server, with a namespace of the test's own and an environment there.
type fixture struct {
	cluster *cluster.Cluster
	dyn     dynamic.Interface
	env     cluster.Environment
}

// newFixture is a fixture, or skips the test without an API server, except in CI.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	if server == nil {
		if os.Getenv("CI") != "" {
			t.Fatal(assetsEnv + " is not set, and CI must run the tests that need an API server")
		}
		t.Skip(assetsEnv + " is not set")
	}
	c, err := cluster.New(server)
	if err != nil {
		t.Fatal(err)
	}
	dyn, err := dynamic.NewForConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{cluster: c, dyn: dyn, env: cluster.Environment{ID: uuid.NewString(), Namespace: "delivery-" + uuid.NewString()[:8]}}
	ns := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": f.env.Namespace}}}
	if _, err := dyn.Resource(namespaces).Create(context.Background(), ns, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return f
}

// asStranger is the cluster as stranger.
func asStranger(t *testing.T) *cluster.Cluster {
	t.Helper()
	c, err := cluster.New(stranger)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// configMap is ConfigMap name in namespace, holding data, with labels.
func configMap(namespace, name string, data map[string]any, labels map[string]string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": name}, "data": data}}
	u.SetNamespace(namespace)
	u.SetLabels(labels)
	return u
}

// render is a render's stream of objects, as the controller downloads it.
func render(t *testing.T, docs ...string) []*unstructured.Unstructured {
	t.Helper()
	objs, err := cluster.Decode([]byte("---\n" + strings.Join(docs, "\n---\n")))
	if err != nil {
		t.Fatal(err)
	}
	return objs
}

// actions is what an apply did to each of refs, in order.
func actions(refs []cluster.Ref) []code.ObjectAction {
	out := make([]code.ObjectAction, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Action)
	}
	return out
}

// names is refs' kind/name, in order.
func names(refs []cluster.Ref) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Kind+"/"+r.Name)
	}
	return out
}

// configMapsIn is the names of the ConfigMaps in f's namespace.
func (f *fixture) configMapsIn(t *testing.T) []string {
	t.Helper()
	list, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, u := range list.Items {
		if u.GetName() != "kube-root-ca.crt" {
			out = append(out, u.GetName())
		}
	}
	slices.Sort(out)
	return out
}

// takeMode sets ConfigMap name's data.mode as another field manager, forcing it.
func (f *fixture) takeMode(t *testing.T, name string) {
	t.Helper()
	theirs := configMap(f.env.Namespace, name, map[string]any{"mode": "theirs"}, nil)
	opts := metav1.ApplyOptions{FieldManager: "someone", Force: true}
	if _, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Apply(context.Background(), name, theirs, opts); err != nil {
		t.Fatal(err)
	}
}

// mode is ConfigMap name's data.mode.
func (f *fixture) mode(t *testing.T, name string) string {
	t.Helper()
	u, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mode, _, _ := unstructured.NestedString(u.Object, "data", "mode") // missing is "", which the test reports
	return mode
}

// create creates ConfigMap u in f's namespace.
func (f *fixture) create(t *testing.T, u *unstructured.Unstructured) {
	t.Helper()
	if _, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Create(context.Background(), u, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// recreate deletes ConfigMap name and creates it again with the environment's label, as someone other than Cobranch.
func (f *fixture) recreate(t *testing.T, name string) {
	t.Helper()
	if err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	f.create(t, configMap(f.env.Namespace, name, nil, map[string]string{cluster.EnvironmentLabel: f.env.ID}))
}

// checkApplied checks what TestApplyPruneAndHealth's first apply applied: ConfigMap/c, the inventory's third, carries
// the environment's label beside its own and the inventory's UID, and every object is Healthy, and Unknown to a
// stranger, who may not read them.
func (f *fixture) checkApplied(t *testing.T, first []cluster.Ref) {
	t.Helper()
	ctx := context.Background()
	c, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(ctx, "c", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.GetLabels(); got[cluster.EnvironmentLabel] != f.env.ID || got["app"] != "shop" || string(c.GetUID()) != first[2].UID {
		t.Errorf("ConfigMap/c = labels %v, UID %s; want the environment's label and the inventory's UID", got, c.GetUID())
	}
	objects, health, err := f.cluster.Health(ctx, first)
	if err != nil || health != cluster.Healthy || len(objects) != 3 {
		t.Fatalf("Health() = %v, %s, %v, want 3 Healthy", objects, health, err)
	}
	if o := objects[2]; o.CreatedAt == nil || !o.CreatedAt.Equal(c.GetCreationTimestamp().Time) || o.Ready != "" {
		t.Errorf("Health() of ConfigMap/c = created %v, ready %q; want its creation time and no ready count", o.CreatedAt, o.Ready)
	}
	if objects, health, err := asStranger(t).Health(ctx, first); err != nil || health != cluster.Unknown || !strings.Contains(objects[0].Message, "forbidden") {
		t.Errorf("Health() as a stranger = %v, %s, %v, want Unknown, since it may not read them", objects, health, err)
	}
}

// checkUnchanged applies docs, which the environment holds as they are, and checks that the apply says it left each
// unchanged.
func (f *fixture) checkUnchanged(t *testing.T, docs ...string) {
	t.Helper()
	again, err := f.cluster.Apply(context.Background(), f.env, render(t, docs...))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range again {
		if r.Action != code.ActionUnchanged {
			t.Errorf("the same Apply() again did %v, want every object unchanged", actions(again))
			return
		}
	}
}

func TestApplyPruneAndHealth(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	first, err := f.cluster.Apply(ctx, f.env, render(t,
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  mode: first",
		"apiVersion: v1\nkind: Secret\nmetadata:\n  name: b\nstringData:\n  token: s",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  labels:\n    app: shop"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(first), []string{"Secret/b", "ConfigMap/a", "ConfigMap/c"}; !slices.Equal(got, want) {
		t.Fatalf("Apply() = %v, want %v", got, want)
	}
	if got, want := actions(first), []code.ObjectAction{code.ActionCreated, code.ActionCreated, code.ActionCreated}; !slices.Equal(got, want) {
		t.Errorf("Apply() did %v, want %v", got, want)
	}
	f.checkApplied(t, first)

	f.takeMode(t, "a") // someone else takes a field, and the next apply takes it back
	second, err := f.cluster.Apply(ctx, f.env, render(t,
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  mode: second",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: d"))
	if err != nil {
		t.Fatal(err)
	}
	if mode := f.mode(t, "a"); mode != "second" {
		t.Errorf("ConfigMap/a's mode = %q, want second", mode)
	}
	if got, want := actions(second), []code.ObjectAction{code.ActionConfigured, code.ActionCreated}; !slices.Equal(got, want) {
		t.Errorf("the second Apply() did %v, want %v", got, want)
	}
	f.checkUnchanged(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  mode: second",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: d")

	// An object the inventory names but someone else now owns stays, and so does one recreated since it was applied,
	// though it carries the environment's label.
	f.create(t, configMap(f.env.Namespace, "x", nil, nil))
	f.recreate(t, "c")
	stale := append(slices.Clone(first), cluster.Ref{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: "x", UID: "gone"})
	pruned, err := f.cluster.Prune(ctx, f.env, stale, second)
	if err != nil {
		t.Fatal(err)
	}
	// What it left to someone else, or found recreated, it didn't prune.
	if got, want := names(pruned), []string{"Secret/b"}; !slices.Equal(got, want) {
		t.Errorf("Prune() = %v, want %v", got, want)
	}
	if got, want := f.configMapsIn(t), []string{"a", "c", "d", "x"}; !slices.Equal(got, want) {
		t.Errorf("after the prune, ConfigMaps = %v, want %v", got, want)
	}

	// A teardown deletes the rest, and is safe to repeat.
	for range 2 {
		if _, err := f.cluster.Prune(ctx, f.env, second, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := f.configMapsIn(t), []string{"c", "x"}; !slices.Equal(got, want) {
		t.Errorf("after the teardown, ConfigMaps = %v, want %v", got, want)
	}
	if _, health, err := f.cluster.Health(ctx, second); err != nil || health != cluster.Missing {
		t.Errorf("Health() after the teardown = %s, %v, want Missing", health, err)
	}
}

// unservedCRD defines Widget of group unserved.example.com, serving v1 and not v2.
const unservedCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.unserved.example.com
spec:
  group: unserved.example.com
  scope: Namespaced
  names: {kind: Widget, plural: widgets}
  versions:
    - {name: v1, served: true, storage: true, schema: {openAPIV3Schema: {type: object}}}
    - {name: v2, served: false, storage: false, schema: {openAPIV3Schema: {type: object}}}`

func TestApplyRefuses(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	other := uuid.NewString()
	f.create(t, configMap(f.env.Namespace, "theirs", nil, nil))
	f.create(t, configMap(f.env.Namespace, "another", nil, map[string]string{cluster.EnvironmentLabel: other}))
	tests := []struct {
		name     string
		stranger bool
		docs     []string
		want     string
	}{
		{name: "an object Cobranch didn't create", docs: []string{"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fresh",
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: theirs"},
			want: "refused: ConfigMap/theirs in namespace " + f.env.Namespace + ": it already exists, and Cobranch didn't create it: a root that sets adopt takes it"},
		{name: "another environment's object, in a root that adopts",
			docs: []string{"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: another\n  annotations:\n    cobranch.dev/adopt: \"true\""},
			want: "refused: ConfigMap/another in namespace " + f.env.Namespace + ": it belongs to another environment, " + other},
		{name: "another environment's object", docs: []string{"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: another"},
			want: "refused: ConfigMap/another in namespace " + f.env.Namespace + ": it belongs to another environment, " + other},
		{name: "a kind the cluster doesn't serve", docs: []string{"apiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w"},
			want: "refused: Widget/w: the cluster serves no example.com/v1, Kind=Widget"},
		{name: "a version the render's CRD doesn't serve", docs: []string{unservedCRD, "apiVersion: unserved.example.com/v2\nkind: Widget\nmetadata:\n  name: w"},
			want: "refused: Widget/w: the cluster serves no unserved.example.com/v2, Kind=Widget"},
		{name: "an object the credentials may not read", stranger: true, docs: []string{"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fresh"},
			want: "refused: ConfigMap/fresh in namespace " + f.env.Namespace + ": the delivery's credentials may not read it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, c := f.env, f.cluster
			if tt.stranger {
				c = asStranger(t)
			}
			refs, err := c.Apply(ctx, env, render(t, tt.docs...))
			if !errors.Is(err, cluster.ErrRefused) || err.Error() != tt.want || refs != nil {
				t.Fatalf("Apply() = %v, %v, want ErrRefused %q", refs, err, tt.want)
			}
		})
	}
	if got, want := f.configMapsIn(t), []string{"another", "theirs"}; !slices.Equal(got, want) {
		t.Errorf("after the refusals, ConfigMaps = %v, want %v: a refused render applies nothing", got, want)
	}
}

func TestApplyFailsPartway(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	refs, err := f.cluster.Apply(context.Background(), f.env, render(t,
		"apiVersion: v1\nkind: Service\nmetadata:\n  name: s\nspec:\n  selector:\n    app: shop", // without ports, the API server refuses it
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a"))
	if err == nil || errors.Is(err, cluster.ErrRefused) || !strings.HasPrefix(err.Error(), "applying Service/s in namespace "+f.env.Namespace+": ") {
		t.Fatalf("Apply() = %v, want Service/s's apply to fail", err)
	}
	if got, want := names(refs), []string{"ConfigMap/a"}; !slices.Equal(got, want) {
		t.Errorf("Apply() = %v, want %v: what it applied before it failed", got, want)
	}
	if got, want := f.configMapsIn(t), []string{"a"}; !slices.Equal(got, want) {
		t.Errorf("ConfigMaps = %v, want %v", got, want)
	}
}

func TestApplyCRDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	group := strings.TrimPrefix(f.env.Namespace, "delivery-") + ".example.com"
	crd := fmt.Sprintf(`apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.%[1]s
spec:
  group: %[1]s
  scope: Namespaced
  names: {kind: Widget, plural: widgets, singular: widget, listKind: WidgetList}
  versions:
    - name: v1
      served: true
      storage: true
      schema:
        openAPIV3Schema:
          type: object
          x-kubernetes-preserve-unknown-fields: true`, group)
	t.Cleanup(func() {
		_ = f.dyn.Resource(crds).Delete(context.Background(), "widgets."+group, metav1.DeleteOptions{}) // the cluster is the test's to throw away
	})
	f.cluster.Establish = 30 * time.Second
	refs, err := f.cluster.Apply(ctx, f.env, render(t, "apiVersion: "+group+"/v1\nkind: Widget\nmetadata:\n  name: w\nspec:\n  size: 3", crd))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(refs), []string{"CustomResourceDefinition/widgets." + group, "Widget/w"}; !slices.Equal(got, want) {
		t.Fatalf("Apply() = %v, want %v", got, want)
	}
	if _, err := f.cluster.Prune(ctx, f.env, refs, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.dyn.Resource(crds).Get(ctx, "widgets."+group, metav1.GetOptions{}); err != nil {
		t.Errorf("the teardown deleted the CRD: %v", err)
	}
	widgets := schema.GroupVersionResource{Group: group, Version: "v1", Resource: "widgets"}
	if _, err := f.dyn.Resource(widgets).Namespace(f.env.Namespace).Get(ctx, "w", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("after the teardown, Widget/w = %v, want gone", err)
	}
}

func TestCapabilities(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	version, apis, err := f.cluster.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(version, "v1.") {
		t.Errorf("version = %q, want v1.x", version)
	}
	for _, want := range []string{"v1", "v1/ConfigMap", "apps/v1", "apps/v1/Deployment"} {
		if !slices.Contains(apis, want) {
			t.Errorf("API versions lack %s", want)
		}
	}
	if slices.ContainsFunc(apis, func(s string) bool { return strings.HasSuffix(s, "/status") }) {
		t.Error("API versions hold subresources")
	}
}

func TestDrift(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	// The API server is every test's, so the cluster-scoped object takes a name of this test's own.
	clusterRoleName := "reader-" + f.env.Namespace
	rendered := func() []*unstructured.Unstructured {
		return render(t,
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\ndata:\n  mode: first",
			"apiVersion: v1\nkind: Secret\nmetadata:\n  name: b\nstringData:\n  token: s",
			"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: "+clusterRoleName+"\nrules:\n"+
				"  - {apiGroups: [\"\"], resources: [configmaps], verbs: [get]}",
			"apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  selector:\n    matchLabels: {app: web}\n"+
				"  template:\n    metadata:\n      labels: {app: web}\n    spec:\n      containers:\n        - {name: web, image: example.com/web:1}")
	}
	if _, err := f.cluster.Apply(ctx, f.env, rendered()); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name   string
		change func()
		want   []string
	}{
		{name: "as applied, the cluster's own defaults included"},
		{name: "a field someone else took", change: func() { f.takeMode(t, "a") }, want: []string{"ConfigMap/a in namespace " + f.env.Namespace + " differs"}},
		{name: "a namespaced object deleted too", change: func() {
			if err := f.dyn.Resource(deployments).Namespace(f.env.Namespace).Delete(ctx, "web", metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"ConfigMap/a in namespace " + f.env.Namespace + " differs", "Deployment/web in namespace " + f.env.Namespace + " is missing"}},
		{name: "a cluster-scoped object deleted too", change: func() {
			if err := f.dyn.Resource(clusterRoles).Delete(ctx, clusterRoleName, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"ConfigMap/a in namespace " + f.env.Namespace + " differs", "ClusterRole/" + clusterRoleName + " is missing",
			"Deployment/web in namespace " + f.env.Namespace + " is missing"}},
	}
	// The steps share the namespace and build on each other, so they run in order.
	for _, step := range steps {
		if step.change != nil {
			step.change()
		}
		got, err := f.cluster.Drift(ctx, f.env, rendered())
		if err != nil {
			t.Fatalf("%s: Drift() = %v", step.name, err)
		}
		if !slices.Equal(got, step.want) {
			t.Errorf("%s: Drift() = %v, want %v", step.name, got, step.want)
		}
	}
	if mode := f.mode(t, "a"); mode != "theirs" {
		t.Errorf("after Drift, ConfigMap/a's mode = %q, want it left as theirs", mode)
	}
	again, err := f.cluster.Apply(ctx, f.env, rendered())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.cluster.Drift(ctx, f.env, rendered()); err != nil || len(got) != 0 {
		t.Errorf("Drift() after applying %d objects again = %v, %v, want nothing", len(again), got, err)
	}
}

// roundTripper is a function that makes an HTTP request, as an http.RoundTripper.
type roundTripper func(*http.Request) (*http.Response, error)

// RoundTrip makes r.
func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// counted is the cluster as server's credentials, with the number of requests its client made, by method and path.
// Its client calls before, unless nil, with each request before it sends it.
func counted(t *testing.T, before func(*http.Request)) (*cluster.Cluster, func() map[string]int) {
	t.Helper()
	var mu sync.Mutex
	counts := map[string]int{}
	cfg := rest.CopyConfig(server)
	cfg.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return roundTripper(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			counts[r.Method+" "+r.URL.Path]++
			mu.Unlock()
			if before != nil {
				before(r)
			}
			return next.RoundTrip(r)
		})
	})
	c, err := cluster.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(counts)
	}
}

// TestDriftReadsOnce lets a look read each object once and dry-run its apply once. It reads and dry-runs an object
// again only when the object changed after the first read, or the first read found nothing. An object changed after
// the first read still differs.
func TestDriftReadsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	objectNames := []string{"same", "changed", "deleted", "late"}
	var docs []string
	for _, name := range objectNames {
		docs = append(docs, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "+name+"\ndata:\n  mode: first")
	}
	if _, err := f.cluster.Apply(ctx, f.env, render(t, docs...)); err != nil {
		t.Fatal(err)
	}
	f.takeMode(t, "changed")
	if err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Delete(ctx, "deleted", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	pathOf := func(name string) string { return "/api/v1/namespaces/" + f.env.Namespace + "/configmaps/" + name }
	// ConfigMap/late changes after the look read it, just before its first dry run.
	lateChanged := false
	c, requests := counted(t, func(r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == pathOf("late") && !lateChanged {
			lateChanged = true
			f.takeMode(t, "late")
		}
	})
	got, err := c.Drift(ctx, f.env, render(t, docs...))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ConfigMap/changed in namespace " + f.env.Namespace + " differs", "ConfigMap/deleted in namespace " +
		f.env.Namespace + " is missing", "ConfigMap/late in namespace " + f.env.Namespace + " differs"}; !slices.Equal(got, want) {
		t.Errorf("Drift() = %v, want %v", got, want)
	}
	counts := requests()
	for _, tt := range []struct {
		name              string
		reads, dryApplies int
	}{{"same", 1, 1}, {"changed", 1, 1}, {"deleted", 2, 0}, {"late", 2, 2}} {
		if reads, dryApplies := counts["GET "+pathOf(tt.name)], counts["PATCH "+pathOf(tt.name)]; reads != tt.reads || dryApplies != tt.dryApplies {
			t.Errorf("ConfigMap/%s: %d reads and %d dry applies, want %d and %d", tt.name, reads, dryApplies, tt.reads, tt.dryApplies)
		}
	}
}

// TestAdopt lets a root that adopts take an object that exists and is no environment's: a dry look says so and what
// of it would change, the apply makes it the environment's without recreating it or passing the render's mark on, and
// a later apply that drops it prunes it.
func TestAdopt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, configMap(f.env.Namespace, "theirs", map[string]any{"mode": "theirs", "kept": "yes"}, map[string]string{"app": "shop"}))
	before, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(ctx, "theirs", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	adopting := func() []*unstructured.Unstructured {
		return render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: theirs\n  annotations:\n    cobranch.dev/adopt: \"true\"\ndata:\n  mode: ours",
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fresh\n  annotations:\n    cobranch.dev/adopt: \"true\"")
	}
	in := " in namespace " + f.env.Namespace
	differences, err := f.cluster.Drift(ctx, f.env, adopting())
	if want := []string{"ConfigMap/theirs" + in + " would be adopted, changing data.mode", "ConfigMap/fresh" + in + " is missing"}; err != nil || !slices.Equal(differences, want) {
		t.Fatalf("Drift() = %v, %v, want %v", differences, err, want)
	}
	if mode := f.mode(t, "theirs"); mode != "theirs" {
		t.Fatalf("after Drift, ConfigMap/theirs's mode = %q, want it left alone", mode)
	}
	f.create(t, configMap(f.env.Namespace, "bare", map[string]any{"mode": "theirs"}, nil))
	bare := render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: bare\n  annotations:\n    cobranch.dev/adopt: \"true\"\ndata:\n  mode: theirs")
	differences, err = f.cluster.Drift(ctx, f.env, bare)
	if want := []string{"ConfigMap/bare" + in + " would be adopted, unchanged otherwise"}; err != nil || !slices.Equal(differences, want) {
		t.Fatalf("Drift() of an object without labels = %v, %v, want %v", differences, err, want)
	}
	if err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Delete(ctx, "bare", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	refs, err := f.cluster.Apply(ctx, f.env, adopting())
	if err != nil || len(refs) != 2 {
		t.Fatalf("Apply() = %v, %v, want both applied", refs, err)
	}
	after, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(ctx, "theirs", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	kept, _, _ := unstructured.NestedString(after.Object, "data", "kept") // missing is "", which the test reports
	if after.GetUID() != before.GetUID() || after.GetLabels()[cluster.EnvironmentLabel] != f.env.ID || after.GetLabels()["app"] != "shop" ||
		f.mode(t, "theirs") != "ours" || kept != "yes" {
		t.Errorf("ConfigMap/theirs = UID %s, labels %v, data %v; want the same object, the environment's, its mode ours and the rest kept",
			after.GetUID(), after.GetLabels(), after.Object["data"])
	}
	if _, marked := after.GetAnnotations()["cobranch.dev/adopt"]; marked {
		t.Error("ConfigMap/theirs carries the render's mark, which the cluster never sees")
	}
	if differences, err := f.cluster.Drift(ctx, f.env, adopting()); err != nil || len(differences) != 0 {
		t.Errorf("Drift() once adopted = %v, %v, want nothing", differences, err)
	}
	current, err := f.cluster.Apply(ctx, f.env, render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: fresh"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.cluster.Prune(ctx, f.env, refs, current); err != nil {
		t.Fatal(err)
	}
	if got, want := f.configMapsIn(t), []string{"fresh"}; !slices.Equal(got, want) {
		t.Errorf("after pruning, ConfigMaps = %v, want %v: what a delivery adopted is the environment's to prune", got, want)
	}
}

// TestApplyBeyondTheNamespace applies whatever the delivery's credentials may: a Namespace, an object in it, an object
// of a namespace other than the environment's and a cluster-scoped object, each the environment's.
func TestApplyBeyondTheNamespace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	extra := f.env.Namespace + "-extra"
	refs, err := f.cluster.Apply(ctx, f.env, render(t,
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: there\n  namespace: "+extra,
		"apiVersion: v1\nkind: Namespace\nmetadata:\n  name: "+extra,
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: elsewhere\n  namespace: default",
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: reader-"+f.env.Namespace))
	if err != nil || len(refs) != 4 || refs[0].Kind != "Namespace" {
		t.Fatalf("Apply() = %v, %v, want all four applied, the Namespace first", refs, err)
	}
	ns, err := f.dyn.Resource(namespaces).Get(ctx, extra, metav1.GetOptions{})
	if err != nil || ns.GetLabels()[cluster.EnvironmentLabel] != f.env.ID {
		t.Errorf("Namespace/%s = %v, %v, want it the environment's", extra, ns, err)
	}
	if _, err := f.cluster.Prune(ctx, f.env, refs, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.dyn.Resource(configMaps).Namespace("default").Get(ctx, "elsewhere", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("ConfigMap/elsewhere after pruning = %v, want it gone", err)
	}
}

// TestApplyAsksTheCluster refuses a render, and applies none of it, when the delivery's credentials may read its
// objects and may not apply one of them: the cluster's RBAC says what a delivery holds.
func TestApplyAsksTheCluster(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	ns := f.env.Namespace
	role := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
		"metadata": map[string]any{"name": "limited"}, "rules": []any{
			map[string]any{"apiGroups": []any{""}, "resources": []any{"configmaps"}, "verbs": []any{"get", "create", "patch"}},
			map[string]any{"apiGroups": []any{""}, "resources": []any{"secrets"}, "verbs": []any{"get"}}}}}
	binding := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
		"metadata": map[string]any{"name": "limited"},
		"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "limited"},
		"subjects": []any{map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "User", "name": "stranger"}}}}
	rbac := schema.GroupVersion{Group: "rbac.authorization.k8s.io", Version: "v1"}
	if _, err := f.dyn.Resource(rbac.WithResource("roles")).Namespace(ns).Create(ctx, role, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.dyn.Resource(rbac.WithResource("rolebindings")).Namespace(ns).Create(ctx, binding, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	refs, err := asStranger(t).Apply(ctx, f.env, render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: allowed",
		"apiVersion: v1\nkind: Secret\nmetadata:\n  name: denied"))
	if want := "refused: Secret/denied in namespace " + ns + ": the delivery's credentials may not apply it: "; !errors.Is(err, cluster.ErrRefused) ||
		!strings.HasPrefix(err.Error(), want) || refs != nil {
		t.Fatalf("Apply() = %v, %v, want ErrRefused starting %q", refs, err, want)
	}
	if got := f.configMapsIn(t); len(got) != 0 {
		t.Errorf("after the refusal, ConfigMaps = %v, want none: a refused render applies nothing", got)
	}
	if refs, err := asStranger(t).Apply(ctx, f.env, render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: allowed")); err != nil || len(refs) != 1 {
		t.Errorf("Apply(what it may) = %v, %v, want it applied", refs, err)
	}
}
