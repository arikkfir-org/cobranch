package helmrelease_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"cobranch.dev/internal/adapters/helmrelease"
	"cobranch.dev/internal/services/code"
)

// assetsEnv names the variable that holds the directory with the etcd and kube-apiserver binaries the tests start a
// throwaway API server from. CI sets it; without it, the tests that need one are skipped, except in CI, where they
// fail.
const assetsEnv = "COBRANCH_TEST_KUBE_ASSETS"

// server is the throwaway API server's client configuration, nil without assetsEnv.
var server *rest.Config

var (
	configMaps = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	namespaces = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
	secrets    = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
	crds       = schema.GroupVersionResource{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
)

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
	server = cfg
	return m.Run()
}

// fixture is the throwaway API server with a namespace of the test's own, and a chart.
type fixture struct {
	client helmrelease.Client
	dyn    dynamic.Interface
	ns     string
	chart  *chart.Chart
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
	dyn, err := dynamic.NewForConfig(server)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{client: helmrelease.Client{Config: server}, dyn: dyn, ns: "release-" + uuid.NewString()[:8], chart: loadChart(t)}
	ns := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": f.ns}}}
	if _, err := dyn.Resource(namespaces).Create(context.Background(), ns, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return f
}

// loadChart is chart web 0.1.0, with a CRD, a hook, a ConfigMap that holds its greeting and NOTES.txt.
func loadChart(t *testing.T) *chart.Chart {
	t.Helper()
	return chartAt("web", "0.1.0", "")(t)
}

// chartAt is loadChart's chart as chart name at version, its README the readme given.
func chartAt(name, version, readme string) func(t *testing.T) *chart.Chart {
	return func(t *testing.T) *chart.Chart {
		t.Helper()
		return writeChart(t, map[string]string{"Chart.yaml": "apiVersion: v2\nname: " + name + "\nversion: " + version + "\n", "README.md": readme})
	}
}

// writeChart loads the chart of loadChart's files, files laid over them, an empty one left out.
func writeChart(t *testing.T, files map[string]string) *chart.Chart {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{
		"Chart.yaml":          "apiVersion: v2\nname: web\nversion: 0.1.0\n",
		"values.yaml":         "greeting: hello\n",
		"templates/cm.yaml":   "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-settings\ndata:\n  greeting: {{ .Values.greeting | quote }}\n",
		"templates/hook.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-hook\n  annotations:\n    helm.sh/hook: pre-install,pre-upgrade\n    helm.sh/hook-delete-policy: before-hook-creation\n",
		"templates/NOTES.txt": "Installed {{ .Release.Name }}.\n",
		"crds/widget.yaml": `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names: {kind: Widget, plural: widgets, singular: widget, listKind: WidgetList}
  scope: Namespaced
  versions:
    - name: v1
      served: true
      storage: true
      schema:
        openAPIV3Schema: {type: object}
`,
	}
	maps.Copy(all, files)
	for name, content := range all {
		if content == "" {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	chrt, err := loader.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return chrt
}

// greeting is what the release's ConfigMap holds, or "" when it is gone.
func (f *fixture) greeting(t *testing.T) string {
	t.Helper()
	cm, err := f.dyn.Resource(configMaps).Namespace(f.ns).Get(context.Background(), "web-settings", metav1.GetOptions{})
	if err != nil {
		return ""
	}
	greeting, _, _ := unstructured.NestedString(cm.Object, "data", "greeting")
	return greeting
}

// revisions counts the revisions Helm keeps of release web.
func (f *fixture) revisions(t *testing.T) int {
	t.Helper()
	list, err := f.dyn.Resource(secrets).Namespace(f.ns).List(context.Background(), metav1.ListOptions{LabelSelector: "owner=helm,name=web"})
	if err != nil {
		t.Fatal(err)
	}
	return len(list.Items)
}

// releaseStep is one delivery of release web in a scenario, and what it should report and leave.
type releaseStep struct {
	name                       string
	chart                      func(t *testing.T) *chart.Chart
	values                     map[string]any
	revision                   int
	dryRun, uninstall          bool
	before                     func(t *testing.T, f *fixture)
	wantRevision               int
	wantStatus                 string
	wantChart, wantNotes       string
	wantChanges                []string
	wantGreeting               string
	wantRevisions, wantObjects int
	// wantActions is what the revision, or the uninstall, did to the release's objects, sorted; empty where the report
	// says none.
	wantActions []code.ObjectAction
}

// TestDeliver says what a dry run of a first install would do, installs a release, leaves it as it is while nothing
// differs, upgrades it when its values change or the cluster drifts from it, says what it would do in a dry run, and
// uninstalls it, leaving its CRD.
func TestDeliver(t *testing.T) {
	f := newFixture(t)
	hello, hi := map[string]any{"greeting": "hello"}, map[string]any{"greeting": "hi"}
	steps := []releaseStep{
		{name: "a dry run of the first install", values: hello, dryRun: true, wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantChanges: []string{"would be installed, as it isn't installed"}},
		{name: "the first install", values: hello, wantRevision: 1, wantStatus: "deployed", wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantGreeting: "hello", wantRevisions: 1, wantObjects: 2, wantActions: []code.ObjectAction{code.ActionCreated, code.ActionCreated}},
		{name: "nothing differs", values: hello, revision: 1, wantRevision: 1, wantStatus: "deployed", wantChart: "web 0.1.0",
			wantNotes: "Installed web.", wantGreeting: "hello", wantRevisions: 1, wantObjects: 2, wantActions: []code.ObjectAction{code.ActionUnchanged, code.ActionUnchanged}},
		{name: "a dry run of new values", values: hi, revision: 1, dryRun: true, wantRevision: 1, wantStatus: "deployed", wantChart: "web 0.1.0",
			wantNotes: "Installed web.", wantChanges: []string{"would be upgraded from revision 1, as its values changed"}, wantGreeting: "hello",
			wantRevisions: 1},
		{name: "new values", values: hi, revision: 1, wantRevision: 2, wantStatus: "deployed", wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantGreeting: "hi", wantRevisions: 2, wantObjects: 2, wantActions: []code.ObjectAction{code.ActionConfigured, code.ActionUnchanged}},
		{name: "a dry run of its chart's new version", chart: chartAt("web", "0.2.0", ""), values: hi, revision: 2, dryRun: true, wantRevision: 2,
			wantStatus: "deployed", wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantChanges: []string{"would be upgraded from revision 2, as its chart web changed from version 0.1.0 to 0.2.0"}, wantGreeting: "hi", wantRevisions: 2},
		{name: "a dry run of its chart changed without a new version", chart: chartAt("web", "0.1.0", "# edited\n"), values: hi, revision: 2, dryRun: true,
			wantRevision: 2, wantStatus: "deployed", wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantChanges: []string{"would be upgraded from revision 2, as its chart web 0.1.0 changed without a new version"}, wantGreeting: "hi", wantRevisions: 2},
		{name: "a dry run of another chart", chart: chartAt("site", "1.0.0", ""), values: hi, revision: 2, dryRun: true, wantRevision: 2,
			wantStatus: "deployed", wantChart: "web 0.1.0", wantNotes: "Installed web.",
			wantChanges: []string{"would be upgraded from revision 2, as its chart changed from web 0.1.0 to site 1.0.0"}, wantGreeting: "hi", wantRevisions: 2},
		{name: "a hand edit of an object", values: hi, revision: 2, before: handEdit, wantRevision: 3, wantStatus: "deployed",
			wantChart: "web 0.1.0", wantNotes: "Installed web.", wantGreeting: "hi", wantRevisions: 3, wantObjects: 2,
			// The manifest is the revision before's: Helm applies it again, and the report compares manifests.
			wantActions: []code.ObjectAction{code.ActionUnchanged, code.ActionUnchanged}},
		{name: "a dry uninstall", uninstall: true, dryRun: true, wantRevision: 3, wantStatus: "deployed", wantChart: "web 0.1.0",
			wantChanges: []string{"would be uninstalled, with what Helm owns of the 2 objects it holds"}, wantGreeting: "hi", wantRevisions: 3},
		// It deletes the ConfigMap, and leaves the CRD.
		{name: "the uninstall", uninstall: true, wantRevision: 3, wantStatus: "uninstalled", wantChart: "web 0.1.0", wantObjects: 2,
			wantActions: []code.ObjectAction{code.ActionPruned}},
		{name: "an uninstall of nothing", uninstall: true},
	}
	for _, s := range steps {
		if !t.Run(s.name, func(t *testing.T) { f.step(t, s) }) {
			return
		}
	}
	if _, err := f.dyn.Resource(crds).Get(context.Background(), "widgets.example.com", metav1.GetOptions{}); err != nil {
		t.Errorf("the chart's CRD after the uninstall: %v, want it left", err)
	}
}

// handEdit changes the release's ConfigMap as a person would, with kubectl.
func handEdit(t *testing.T, f *fixture) {
	t.Helper()
	cm := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "web-settings", "namespace": f.ns}, "data": map[string]any{"greeting": "edited"}}}
	force := true
	if _, err := f.dyn.Resource(configMaps).Namespace(f.ns).Apply(context.Background(), "web-settings", cm,
		metav1.ApplyOptions{FieldManager: "kubectl", Force: force}); err != nil {
		t.Fatal(err)
	}
}

// step runs one step and checks what it reported and left.
func (f *fixture) step(t *testing.T, s releaseStep) {
	if s.before != nil {
		s.before(t, f)
	}
	chrt := f.chart
	if s.chart != nil {
		chrt = s.chart(t)
	}
	req := helmrelease.Request{Name: "web", Namespace: f.ns, Timeout: time.Minute, Revision: s.revision, DryRun: s.dryRun}
	var (
		report code.ReleaseReport
		err    error
	)
	if s.uninstall {
		report, err = f.client.Uninstall(context.Background(), req)
	} else {
		report, err = f.client.Deliver(context.Background(), req, chrt, s.values)
	}
	if err != nil {
		t.Fatal(err)
	}
	if report.Revision != s.wantRevision || report.Status != s.wantStatus || !slices.Equal(report.Changes, s.wantChanges) ||
		len(report.Objects) != s.wantObjects {
		t.Errorf("report = %+v, want revision %d, %q, changes %q and %d objects", report, s.wantRevision, s.wantStatus, s.wantChanges, s.wantObjects)
	}
	var did []code.ObjectAction
	for _, o := range report.Objects {
		if o.Action != "" {
			did = append(did, o.Action)
		}
	}
	slices.Sort(did)
	if !slices.Equal(did, s.wantActions) {
		t.Errorf("report's objects' actions = %v, want %v", did, s.wantActions)
	}
	if chart := strings.TrimSpace(report.Chart + " " + report.ChartVersion); chart != s.wantChart || strings.TrimSpace(report.Notes) != s.wantNotes {
		t.Errorf("report's chart = %q with notes %q, want %q with %q", chart, report.Notes, s.wantChart, s.wantNotes)
	}
	if !s.uninstall && (report.ChartDigest != helmrelease.ChartDigest(chrt) || report.ValuesDigest != helmrelease.ValuesDigest(s.values)) {
		t.Errorf("report's digests = %s and %s, want the chart's and the values'", report.ChartDigest, report.ValuesDigest)
	}
	if got := f.greeting(t); got != s.wantGreeting {
		t.Errorf("greeting = %q, want %q", got, s.wantGreeting)
	}
	if got := f.revisions(t); got != s.wantRevisions {
		t.Errorf("Helm keeps %d revisions, want %d", got, s.wantRevisions)
	}
}

// TestDeliverAdopts installs a release over an object that exists without it only when the request adopts.
func TestDeliverAdopts(t *testing.T) {
	f := newFixture(t)
	cm := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "web-settings", "namespace": f.ns}, "data": map[string]any{"greeting": "rendered"}}}
	if _, err := f.dyn.Resource(configMaps).Namespace(f.ns).Apply(context.Background(), "web-settings", cm, metav1.ApplyOptions{FieldManager: "cobranch"}); err != nil {
		t.Fatal(err)
	}
	req := helmrelease.Request{Name: "web", Namespace: f.ns, Timeout: time.Minute}
	if _, err := f.client.Deliver(context.Background(), req, f.chart, nil); err == nil || !strings.Contains(err.Error(), "exists and cannot be imported") {
		t.Fatalf("Deliver() without adopting = %v, want Helm's refusal of the object that exists", err)
	}
	req.Adopt = true
	report, err := f.client.Deliver(context.Background(), req, f.chart, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "deployed" || f.greeting(t) != "hello" {
		t.Errorf("report = %+v, greeting %q, want the release deployed over the object, saying hello", report, f.greeting(t))
	}
}

// TestUninstallLeavesTakenObjects uninstalls a release one of whose objects another release took: Helm leaves that
// object to the other release, and the report leaves it out, so the environment keeps it as the other's.
func TestUninstallLeavesTakenObjects(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	req := helmrelease.Request{Name: "web", Namespace: f.ns, Timeout: time.Minute}
	if _, err := f.client.Deliver(ctx, req, f.chart, nil); err != nil {
		t.Fatal(err)
	}
	taken := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{
		"name": "web-settings", "namespace": f.ns, "annotations": map[string]any{"meta.helm.sh/release-name": "site"}}}}
	if _, err := f.dyn.Resource(configMaps).Namespace(f.ns).Apply(ctx, "web-settings", taken, metav1.ApplyOptions{FieldManager: "site", Force: true}); err != nil {
		t.Fatal(err)
	}
	report, err := f.client.Uninstall(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, o := range report.Objects {
		names = append(names, o.Kind+"/"+o.Name)
	}
	if want := []string{"CustomResourceDefinition/widgets.example.com"}; report.Status != "uninstalled" || !slices.Equal(names, want) {
		t.Errorf("report = %s, objects %v, want uninstalled, letting go of %v alone", report.Status, names, want)
	}
	if got := f.greeting(t); got != "hello" {
		t.Errorf("greeting after the uninstall = %q, want release site's ConfigMap left, saying hello", got)
	}
}

// TestUninstallPrunesWhatItDeleted reports pruned the objects Helm's uninstall deleted, and with no action those it
// left: the CRD, and an object a resource policy names, whatever the policy, as Helm leaves every one but keeps only
// what it reads as keep.
func TestUninstallPrunesWhatItDeleted(t *testing.T) {
	cases := []struct {
		name, policy string
		wantLeft     bool
	}{
		{name: "no policy"},
		{name: "keep", policy: "keep", wantLeft: true},
		{name: "keep as Helm reads it", policy: " Keep ", wantLeft: true},
		{name: "another policy", policy: "delete", wantLeft: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, left := uninstalledWithPolicy(t, c.policy)
			want := map[string]code.ObjectAction{"ConfigMap/web-settings": code.ActionPruned, "ConfigMap/extra": code.ActionPruned,
				"CustomResourceDefinition/widgets.example.com": ""}
			if c.wantLeft {
				want["ConfigMap/extra"] = ""
			}
			if !maps.Equal(got, want) {
				t.Errorf("report's objects = %v, want %v", got, want)
			}
			if left != c.wantLeft {
				t.Errorf("ConfigMap extra left after the uninstall = %v, want %v", left, c.wantLeft)
			}
		})
	}
}

// uninstalledWithPolicy installs release web with a ConfigMap extra that names resource policy policy, or none, and
// uninstalls it: it answers what the uninstall's report did to each object, and whether extra is left.
func uninstalledWithPolicy(t *testing.T, policy string) (map[string]code.ObjectAction, bool) {
	t.Helper()
	f := newFixture(t)
	ctx := context.Background()
	extra := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: extra\n"
	if policy != "" {
		extra += "  annotations:\n    helm.sh/resource-policy: " + strconv.Quote(policy) + "\n"
	}
	req := helmrelease.Request{Name: "web", Namespace: f.ns, Timeout: time.Minute}
	if _, err := f.client.Deliver(ctx, req, writeChart(t, map[string]string{"templates/extra.yaml": extra}), nil); err != nil {
		t.Fatal(err)
	}
	report, err := f.client.Uninstall(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]code.ObjectAction{}
	for _, o := range report.Objects {
		got[o.Kind+"/"+o.Name] = o.Action
	}
	_, err = f.dyn.Resource(configMaps).Namespace(f.ns).Get(ctx, "extra", metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return got, err == nil
}

// TestDeliverAfterStoppedHelm takes a release on from a revision a Helm that Cobranch stopped left pending, once every
// earlier Helm root of it could no longer reach the cluster, and refuses one another Helm may still be at work on.
func TestDeliverAfterStoppedHelm(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	hello, hi := map[string]any{"greeting": "hello"}, map[string]any{"greeting": "hi"}
	req := helmrelease.Request{Name: "web", Namespace: f.ns, Timeout: time.Minute}
	if _, err := f.client.Deliver(ctx, req, f.chart, hello); err != nil {
		t.Fatal(err)
	}
	req.Revision = 1
	if _, err := f.client.Deliver(ctx, req, f.chart, hi); err != nil {
		t.Fatal(err)
	}
	began := time.Now().Add(-5 * time.Second)
	f.stopMidUpgrade(t, 2, began)
	req.Revision = 2
	for _, stoppedBy := range []time.Time{{}, began.Add(-time.Second)} {
		req.EarlierStoppedBy = stoppedBy
		if _, err := f.client.Deliver(ctx, req, f.chart, hi); err == nil || !strings.Contains(err.Error(), "another Helm is at work on it") {
			t.Errorf("Deliver() with earlier roots stopped by %s = %v, want another Helm at work", stoppedBy, err)
		}
	}
	req.EarlierStoppedBy = time.Now().Add(time.Second)
	report, err := f.client.Deliver(ctx, req, f.chart, hi)
	if err != nil {
		t.Fatalf("Deliver() once the earlier roots stopped = %v", err)
	}
	if time.Now().Before(req.EarlierStoppedBy) || report.Revision != 3 || report.Status != "deployed" || f.greeting(t) != "hi" {
		t.Errorf("report = %+v at %s, greeting %q, want revision 3 deployed, saying hi, once %s passed", report, time.Now(), f.greeting(t),
			req.EarlierStoppedBy)
	}
}

// stopMidUpgrade leaves release web's revision as a Helm stopped mid-upgrade leaves it: pending-upgrade since began.
func (f *fixture) stopMidUpgrade(t *testing.T, revision int, began time.Time) {
	t.Helper()
	ctx := context.Background()
	stored, err := f.dyn.Resource(secrets).Namespace(f.ns).Get(ctx, fmt.Sprintf("sh.helm.release.v1.web.v%d", revision), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The Secret holds the release as Helm writes it: JSON, gzipped, in base64.
	data, _, _ := unstructured.NestedString(stored.Object, "data", "release")
	text, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil {
		t.Fatal(err)
	}
	r, err := gzip.NewReader(bytes.NewReader(zipped))
	if err != nil {
		t.Fatal(err)
	}
	var rel map[string]any
	if err := json.NewDecoder(r).Decode(&rel); err != nil {
		t.Fatal(err)
	}
	info, _ := rel["info"].(map[string]any)
	info["status"], info["last_deployed"] = "pending-upgrade", began.Format(time.RFC3339Nano)
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if err := errors.Join(json.NewEncoder(w).Encode(rel), w.Close()); err != nil {
		t.Fatal(err)
	}
	text = []byte(base64.StdEncoding.EncodeToString(out.Bytes()))
	if err := errors.Join(unstructured.SetNestedField(stored.Object, base64.StdEncoding.EncodeToString(text), "data", "release"),
		unstructured.SetNestedField(stored.Object, "pending-upgrade", "metadata", "labels", "status")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.dyn.Resource(secrets).Namespace(f.ns).Update(ctx, stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}
