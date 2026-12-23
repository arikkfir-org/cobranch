package cluster_test

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"

	"cobranch.dev/internal/adapters/cluster"
)

// settingsManifest is a release's manifest as Helm keeps it: one ConfigMap that names no namespace.
const settingsManifest = "---\n# Source: web/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web-settings\ndata:\n  greeting: hello\n"

// storeRevision stores revision of release name in f's namespace as Helm's Secrets driver does, with status and
// labels beside Helm's own.
func (f *fixture) storeRevision(t *testing.T, name string, revision int, status rcommon.Status, labels map[string]string) {
	t.Helper()
	client, err := kubernetes.NewForConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	r := &release.Release{Name: name, Namespace: f.env.Namespace, Version: revision, Info: &release.Info{Status: status},
		Manifest: settingsManifest, Labels: labels}
	if err := driver.NewSecrets(client.CoreV1().Secrets(f.env.Namespace)).Create("sh.helm.release.v1."+name+".v"+strconv.Itoa(revision), r); err != nil {
		t.Fatal(err)
	}
}

// TestReadHelmRelease reads the newest revision Helm keeps of a release, its status, manifest and the labels it
// carries beside Helm's own, and nothing of a release Helm keeps no revision of.
func TestReadHelmRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	if _, found, err := f.cluster.ReadHelmRelease(ctx, f.env.Namespace, "web"); found || err != nil {
		t.Fatalf("ReadHelmRelease() of no release = %t, %v, want none", found, err)
	}
	digests := map[string]string{cluster.ChartDigestLabel: "chart-2", cluster.ValuesDigestLabel: "values-2"}
	f.storeRevision(t, "web", 1, rcommon.StatusSuperseded, map[string]string{cluster.ChartDigestLabel: "chart-1"})
	f.storeRevision(t, "web", 2, rcommon.StatusDeployed, digests)
	f.storeRevision(t, "site", 3, rcommon.StatusFailed, nil)
	got, found, err := f.cluster.ReadHelmRelease(ctx, f.env.Namespace, "web")
	if err != nil || !found {
		t.Fatalf("ReadHelmRelease() = %t, %v, want release web", found, err)
	}
	want := cluster.HelmRelease{Revision: 2, Status: "deployed", Labels: digests, Manifest: settingsManifest}
	if got.Revision != want.Revision || got.Status != want.Status || got.Manifest != want.Manifest || !maps.Equal(got.Labels, want.Labels) {
		t.Errorf("ReadHelmRelease() = %+v, want %+v", got, want)
	}
}

// applyAsHelm applies ConfigMap name in f's namespace with greeting as Helm applies release owner's objects:
// server-side as Helm's field manager, with Helm's label and annotations.
func (f *fixture) applyAsHelm(t *testing.T, name, greeting, owner string) {
	t.Helper()
	cm := configMap(f.env.Namespace, name, map[string]any{"greeting": greeting}, map[string]string{cluster.ManagedByLabel: "Helm"})
	cm.SetAnnotations(map[string]string{"meta.helm.sh/release-name": owner, "meta.helm.sh/release-namespace": f.env.Namespace})
	opts := metav1.ApplyOptions{FieldManager: cluster.HelmFieldManager, Force: true}
	if _, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Apply(context.Background(), name, cm, opts); err != nil {
		t.Fatal(err)
	}
}

// TestReleaseDrift finds nothing while the cluster holds a release's manifest as Helm applied it, and names each
// object a hand edit changed or someone deleted, changing nothing.
func TestReleaseDrift(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	f.applyAsHelm(t, "web-settings", "hello", "web")
	steps := []struct {
		name   string
		change func()
		want   []string
	}{
		{name: "as Helm applied it"},
		{name: "a hand edit", change: func() { f.takeGreeting(t) }, want: []string{"ConfigMap/web-settings in namespace " + f.env.Namespace + " differs"}},
		{name: "deleted", change: func() {
			if err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Delete(ctx, "web-settings", metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"ConfigMap/web-settings in namespace " + f.env.Namespace + " is missing"}},
	}
	// The steps share the namespace and build on each other, so they run in order.
	for _, step := range steps {
		if step.change != nil {
			step.change()
		}
		got, err := f.cluster.ReleaseDrift(ctx, f.env.Namespace, "web", settingsManifest)
		if err != nil || !slices.Equal(got, step.want) {
			t.Errorf("%s: ReleaseDrift() = %q, %v, want %q", step.name, got, err, step.want)
		}
	}
	if got, err := f.cluster.ReleaseDrift(ctx, f.env.Namespace, "web", "kind: [\n"); err != nil || len(got) != 1 || !strings.HasPrefix(got[0], "its manifest doesn't decode") {
		t.Errorf("ReleaseDrift() of a manifest that doesn't decode = %q, %v, want it said", got, err)
	}
}

// takeGreeting edits ConfigMap web-settings's greeting as a person would, with kubectl.
func (f *fixture) takeGreeting(t *testing.T) {
	t.Helper()
	cm := configMap(f.env.Namespace, "web-settings", map[string]any{"greeting": "edited"}, nil)
	opts := metav1.ApplyOptions{FieldManager: "kubectl", Force: true}
	if _, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Apply(context.Background(), "web-settings", cm, opts); err != nil {
		t.Fatal(err)
	}
}

// TestDisown hands an object an environment's render applied, which a release then took, to the release: the
// environment's label goes, and what Helm applied stays. An object of no environment's, and one that is gone, are
// left alone.
func TestDisown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	refs, err := f.cluster.Apply(ctx, f.env, render(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web-settings\ndata:\n  greeting: rendered"))
	if err != nil {
		t.Fatal(err)
	}
	f.applyAsHelm(t, "web-settings", "hello", "web")
	f.create(t, configMap(f.env.Namespace, "plain", nil, map[string]string{"app": "plain"}))
	gone := cluster.Ref{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: "gone"}
	plain := cluster.Ref{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: "plain"}
	if err := f.cluster.Disown(ctx, f.env, append(refs, gone, plain)); err != nil {
		t.Fatalf("Disown() = %v", err)
	}
	cm, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(ctx, "web-settings", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	greeting, _, _ := unstructured.NestedString(cm.Object, "data", "greeting") // missing is "", which the test reports
	if _, labelled := cm.GetLabels()[cluster.EnvironmentLabel]; labelled || greeting != "hello" || cm.GetAnnotations()["meta.helm.sh/release-name"] != "web" {
		t.Errorf("ConfigMap/web-settings = labels %v, annotations %v, greeting %q; want no environment label and Helm's hello",
			cm.GetLabels(), cm.GetAnnotations(), greeting)
	}
	if got := f.labelsOf(t, "plain"); got["app"] != "plain" || len(got) != 1 {
		t.Errorf("ConfigMap/plain's labels = %v, want them left as they were", got)
	}
}

// labelsOf is ConfigMap name's labels.
func (f *fixture) labelsOf(t *testing.T, name string) map[string]string {
	t.Helper()
	cm, err := f.dyn.Resource(configMaps).Namespace(f.env.Namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return cm.GetLabels()
}

// TestReleaseObjects lists a release's objects from its manifest and its chart's CRDs: a namespaced object that names
// no namespace is in the release's, a cluster-scoped one in none, and one of a kind the cluster doesn't serve is left
// out.
func TestReleaseObjects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	manifest := settingsManifest + "---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: token\n  namespace: elsewhere\n" +
		"---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: web-reader\n" +
		"---\napiVersion: example.com/v1\nkind: Gadget\nmetadata:\n  name: unserved\n"
	crd := "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: gadgets.example.com\n"
	refs, err := f.cluster.ReleaseObjects(context.Background(), f.env.Namespace, manifest, crd)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		got = append(got, r.Kind+"/"+r.Namespace+"/"+r.Name)
	}
	want := []string{"ConfigMap/" + f.env.Namespace + "/web-settings", "Secret/elsewhere/token", "ClusterRole//web-reader",
		"CustomResourceDefinition//gadgets.example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("ReleaseObjects() = %q, want %q", got, want)
	}
}

// TestReleaseChanges says what a revision did to each object its manifests hold, by the revision before's: created
// what that one lacked, or everything for a release's first, configured what its manifest holds otherwise, and left
// the rest unchanged, an object that names no namespace being the one that names the release's.
func TestReleaseChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	secret := "---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: token\n"
	settings := "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: " + f.env.Namespace + "\ndata:\n  mode: "
	role := "---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: web-reader\n"
	current := []string{secret + settings + "second\n" + role}
	cases := []struct {
		name     string
		previous []string
		want     []string
	}{
		{"a release's first revision", nil, []string{"Secret/token created", "ConfigMap/settings created", "ClusterRole/web-reader created"}},
		{"a revision after another", []string{secret, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\ndata:\n  mode: first\n"},
			[]string{"Secret/token unchanged", "ConfigMap/settings configured", "ClusterRole/web-reader created"}},
		{"the same revision", current, []string{"Secret/token unchanged", "ConfigMap/settings unchanged", "ClusterRole/web-reader unchanged"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			refs, err := f.cluster.ReleaseChanges(context.Background(), f.env.Namespace, c.previous, current)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range refs {
				got = append(got, r.Kind+"/"+r.Name+" "+string(r.Action))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("ReleaseChanges() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestGone names the objects the cluster holds no more: those not found, and those of a kind it doesn't serve.
func TestGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, configMap(f.env.Namespace, "here", nil, nil))
	refs := []cluster.Ref{{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: "here"},
		{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: "gone"},
		{Group: "example.com", Version: "v1", Kind: "Gadget", Namespace: f.env.Namespace, Name: "unserved"}}
	got, err := f.cluster.Gone(context.Background(), refs)
	if err != nil || !slices.Equal(names(got), []string{"ConfigMap/gone", "Gadget/unserved"}) {
		t.Errorf("Gone() = %v, %v, want ConfigMap/gone and Gadget/unserved", names(got), err)
	}
}

// TestOtherReleasesObjects names the objects Helm's annotations give to another release, in another namespace too,
// and none that are the release's own, name no release, are gone or are of a kind the cluster doesn't serve.
func TestOtherReleasesObjects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.applyAsHelm(t, "own", "hello", "web")
	f.applyAsHelm(t, "taken", "hello", "site")
	f.create(t, configMap(f.env.Namespace, "plain", nil, nil))
	elsewhere := configMap(f.env.Namespace, "elsewhere", nil, nil)
	elsewhere.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "web", "meta.helm.sh/release-namespace": "other"})
	f.create(t, elsewhere)
	var refs []cluster.Ref
	for _, name := range []string{"own", "taken", "plain", "elsewhere", "gone"} {
		refs = append(refs, cluster.Ref{Version: "v1", Kind: "ConfigMap", Namespace: f.env.Namespace, Name: name})
	}
	refs = append(refs, cluster.Ref{Group: "example.com", Version: "v1", Kind: "Gadget", Namespace: f.env.Namespace, Name: "unserved"})
	got, err := f.cluster.OtherReleasesObjects(context.Background(), f.env.Namespace, "web", refs)
	if err != nil || !slices.Equal(names(got), []string{"ConfigMap/taken", "ConfigMap/elsewhere"}) {
		t.Errorf("OtherReleasesObjects() = %v, %v, want ConfigMap/taken and ConfigMap/elsewhere", names(got), err)
	}
}
