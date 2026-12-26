package jobcluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

var (
	org = uuid.MustParse("0193a8c0-0000-7000-8000-000000000001")
	run = uuid.MustParse("0193a8c0-0000-7000-8000-0000000000aa")
	ns  = "cobranch-jobs-" + org.String()
)

// config is an installation's jobs settings, with a quota.
func config() Config {
	return Config{Prefix: "cobranch-jobs-", Installation: "cobranch-cobranch", PodSecurity: "restricted",
		Labels: map[string]string{"example.com/team": "ci"}, Home: "cobranch", Controller: "cobranch-controller", Release: "cobranch",
		RunnerRole: "cobranch-cobranch-jobs-runner", OwnerRole: "cobranch-cobranch-controller", LogsRole: "cobranch-cobranch-jobs-logs", LogsReader: "cobranch-server", EgressExcept: []string{"10.0.0.0/8", "169.254.169.254/32", "fc00::/7"},
		Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}},
		Quota: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")},
		DNS: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{},
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}}}},
		NodeSelector: map[string]string{"pool": "ci"}, Tolerations: []corev1.Toleration{{Key: "pool", Operator: corev1.TolerationOpEqual, Value: "ci"}},
		CheckoutImage: "cobranch:v1"}
}

// ownerUID is the UID of the installation's controller ClusterRole, which owns the job namespaces.
const ownerUID = types.UID("6a1e7c52-0000-4000-8000-000000000001")

// installed is a cluster where the installation's controller ClusterRole exists, with objects.
func installed(objects ...runtime.Object) *fake.Clientset {
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "cobranch-cobranch-controller", UID: ownerUID}}
	return fake.NewClientset(append([]runtime.Object{role}, objects...)...)
}

// writes counts the client's actions that change something.
func writes(client *fake.Clientset) int {
	n := 0
	for _, a := range client.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" && a.GetVerb() != "watch" {
			n++
		}
	}
	return n
}

func TestPrepare(t *testing.T) {
	ctx := context.Background()
	client := installed()
	c := New(client, config())
	if err := c.Prepare(ctx, org); err != nil {
		t.Fatalf("Prepare() = %v", err)
	}
	got, err := client.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"example.com/team": "ci", labelManagedBy: "cobranch", labelInstallation: "cobranch-cobranch",
		labelOrganization: org.String(), "pod-security.kubernetes.io/enforce": "restricted", "pod-security.kubernetes.io/enforce-version": "latest"}
	if !maps.Equal(got.Labels, want) {
		t.Errorf("namespace labels = %v, want %v", got.Labels, want)
	}
	owner := metav1.OwnerReference{APIVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole", Name: "cobranch-cobranch-controller", UID: ownerUID}
	if !slices.EqualFunc(got.OwnerReferences, []metav1.OwnerReference{owner}, ownerEqual) {
		t.Errorf("namespace owners = %+v, want %+v", got.OwnerReferences, owner)
	}
	checkPrepared(t, client)
	before := writes(client)
	if err := c.Prepare(ctx, org); err != nil || writes(client) != before {
		t.Errorf("Prepare() again = %v after %d writes, want none", err, writes(client)-before)
	}
	c.now = func() time.Time { return time.Now().Add(preparedTTL) }
	cfg := config()
	cfg.Quota = nil
	c.cfg = cfg
	if err := c.Prepare(ctx, org); err != nil {
		t.Fatalf("Prepare() without a quota = %v", err)
	}
	if _, err := client.CoreV1().ResourceQuotas(ns).Get(ctx, resourceQuota, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("the quota after the installation dropped it: error = %v, want not found", err)
	}
}

// ownerEqual compares owner references, which the controller sets without blockOwnerDeletion or controller.
func ownerEqual(a, b metav1.OwnerReference) bool {
	return a.APIVersion == b.APIVersion && a.Kind == b.Kind && a.Name == b.Name && a.UID == b.UID &&
		a.BlockOwnerDeletion == nil && a.Controller == nil
}

func TestPrepareWithoutItsOwner(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset()
	err := New(client, config()).Prepare(ctx, org)
	if err == nil || !strings.Contains(err.Error(), "ClusterRole cobranch-cobranch-controller") {
		t.Errorf("Prepare() = %v, want the owner named", err)
	}
	if n := writes(client); n != 0 {
		t.Errorf("Prepare() without its owner wrote %d times, want none: a namespace nothing owns would outlive the installation", n)
	}
}

// checkPrepared checks what Prepare put in the namespace: the controller's binding, the policies, the defaults and
// the quota.
func checkPrepared(t *testing.T, client *fake.Clientset) {
	t.Helper()
	ctx := context.Background()
	binding, err := client.RbacV1().RoleBindings(ns).Get(ctx, "cobranch-cobranch-jobs-runner", metav1.GetOptions{})
	if err != nil || binding.RoleRef.Name != "cobranch-cobranch-jobs-runner" || len(binding.Subjects) != 1 ||
		binding.Subjects[0].Namespace != "cobranch" || binding.Subjects[0].Name != "cobranch-controller" {
		t.Errorf("RoleBinding = %+v, %v", binding, err)
	}
	logs, err := client.RbacV1().RoleBindings(ns).Get(ctx, "cobranch-cobranch-jobs-logs", metav1.GetOptions{})
	if err != nil || logs.RoleRef.Name != "cobranch-cobranch-jobs-logs" || len(logs.Subjects) != 1 ||
		logs.Subjects[0].Namespace != "cobranch" || logs.Subjects[0].Name != "cobranch-server" {
		t.Errorf("the servers' RoleBinding = %+v, %v", logs, err)
	}
	deny, err := client.NetworkingV1().NetworkPolicies(ns).Get(ctx, policyDenyIngress, metav1.GetOptions{})
	if err != nil || !slices.Equal(deny.Spec.PolicyTypes, []networkingv1.PolicyType{"Ingress"}) || len(deny.Spec.Ingress) != 0 {
		t.Errorf("deny-ingress = %+v, %v", deny, err)
	}
	egress, err := client.NetworkingV1().NetworkPolicies(ns).Get(ctx, policyEgress, metav1.GetOptions{})
	if err != nil || len(egress.Spec.Egress) != 4 {
		t.Fatalf("egress = %+v, %v", egress, err)
	}
	checkEgress(t, egress.Spec.Egress)
	limits, err := client.CoreV1().LimitRanges(ns).Get(ctx, limitRange, metav1.GetOptions{})
	if err != nil || limits.Spec.Limits[0].DefaultRequest.Cpu().String() != "100m" || limits.Spec.Limits[0].Default.Memory().String() != "1Gi" {
		t.Errorf("LimitRange = %+v, %v", limits, err)
	}
	quota, err := client.CoreV1().ResourceQuotas(ns).Get(ctx, resourceQuota, metav1.GetOptions{})
	if err != nil || quota.Spec.Hard.Pods().String() != "10" {
		t.Errorf("ResourceQuota = %+v, %v", quota, err)
	}
}

// checkEgress fails t unless rules let a job namespace's pods reach DNS, the internet but the ranges it excepts, the
// servers on their port, and the controller on its cluster route's port alone.
func checkEgress(t *testing.T, rules []networkingv1.NetworkPolicyEgressRule) {
	t.Helper()
	if dns := rules[0]; len(dns.Ports) != 2 || len(dns.To) != 1 || dns.To[0].PodSelector.MatchLabels["k8s-app"] != "kube-dns" {
		t.Errorf("egress to DNS = %+v", dns)
	}
	blocks := rules[1].To
	if len(blocks) != 2 || !slices.Equal(blocks[0].IPBlock.Except, []string{"10.0.0.0/8", "169.254.169.254/32"}) ||
		!slices.Equal(blocks[1].IPBlock.Except, []string{"fc00::/7"}) {
		t.Errorf("egress to the internet = %+v", blocks)
	}
	servers := rules[2].To[0]
	if servers.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "cobranch" ||
		servers.PodSelector.MatchLabels["app.kubernetes.io/instance"] != "cobranch" || rules[2].Ports[0].Port.IntValue() != 8080 ||
		!slices.Equal(servers.PodSelector.MatchExpressions[0].Values, []string{"rest-server", "graphql-server", "git-server", "mcp-server"}) {
		t.Errorf("egress to the servers = %+v", rules[2])
	}
	route := rules[3]
	if len(route.To) != 1 || route.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "cobranch" ||
		route.To[0].PodSelector.MatchLabels["app.kubernetes.io/instance"] != "cobranch" ||
		route.To[0].PodSelector.MatchLabels["app.kubernetes.io/component"] != "controller" ||
		len(route.Ports) != 1 || route.Ports[0].Port.IntValue() != 8090 || *route.Ports[0].Protocol != corev1.ProtocolTCP {
		t.Errorf("egress to the controller = %+v", route)
	}
}

func TestPreparePullSecrets(t *testing.T) {
	ctx := context.Background()
	registry := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "registry", Namespace: "cobranch"}, Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)}}
	stale := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "old-registry", Namespace: ns, Labels: map[string]string{labelPullSecret: "true"}}}
	runSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: runs.name(run), Namespace: ns, Labels: map[string]string{labelRun: run.String()}}}
	client := installed(registry, stale, runSecret)
	cfg := config()
	cfg.ImagePullSecrets = []string{"registry"}
	if err := New(client, cfg).Prepare(ctx, org); err != nil {
		t.Fatalf("Prepare() = %v", err)
	}
	copied, err := client.CoreV1().Secrets(ns).Get(ctx, "registry", metav1.GetOptions{})
	if err != nil || copied.Type != corev1.SecretTypeDockerConfigJson || string(copied.Data[corev1.DockerConfigJsonKey]) != `{"auths":{}}` ||
		copied.Labels[labelPullSecret] != "true" || copied.Labels[labelManagedBy] != "cobranch" {
		t.Errorf("the copy = %+v, %v", copied, err)
	}
	if _, err := client.CoreV1().Secrets(ns).Get(ctx, stale.Name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("the copy the installation no longer names: error = %v, want not found", err)
	}
	if _, err := client.CoreV1().Secrets(ns).Get(ctx, runSecret.Name, metav1.GetOptions{}); err != nil {
		t.Errorf("a run's Secret: %v, want it kept", err)
	}
	cfg.ImagePullSecrets = []string{"registry", "missing"}
	err = New(installed(registry), cfg).Prepare(ctx, org)
	if err == nil || !strings.Contains(err.Error(), "image pull secret missing in namespace cobranch") {
		t.Errorf("Prepare() naming a missing Secret = %v, want it named", err)
	}
}

func TestPrepareBindsNoServersWithoutALogsRole(t *testing.T) {
	ctx := context.Background()
	client := installed()
	cfg := config()
	cfg.LogsRole, cfg.LogsReader = "", ""
	if err := New(client, cfg).Prepare(ctx, org); err != nil {
		t.Fatal(err)
	}
	bindings, err := client.RbacV1().RoleBindings(ns).List(ctx, metav1.ListOptions{})
	if err != nil || len(bindings.Items) != 1 || bindings.Items[0].Name != "cobranch-cobranch-jobs-runner" {
		t.Errorf("RoleBindings = %+v, %v, want the controller's alone", bindings, err)
	}
}

func TestPrepareWaitsForItsBinding(t *testing.T) {
	client := installed()
	refusals := 2
	client.PrependReactor("patch", "networkpolicies", func(k8stesting.Action) (bool, runtime.Object, error) {
		if refusals == 0 {
			return false, nil, nil
		}
		refusals--
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "networking.k8s.io", Resource: "networkpolicies"}, policyDenyIngress, errors.New("not bound yet"))
	})
	if err := New(client, config()).Prepare(context.Background(), org); err != nil || refusals != 0 {
		t.Errorf("Prepare() = %v with %d refusals left, want it to wait out both", err, refusals)
	}
}

func TestPrepareRefusesABadRange(t *testing.T) {
	cfg := config()
	cfg.EgressExcept = []string{"10.0.0.0/33"}
	err := New(installed(), cfg).Prepare(context.Background(), org)
	if err == nil || !strings.Contains(err.Error(), `jobs' egress excepts "10.0.0.0/33"`) {
		t.Errorf("Prepare() = %v, want the range named", err)
	}
}

func TestPrepareGateway(t *testing.T) {
	traefik := networkingv1.NetworkPolicyPeer{
		NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "traefik"}},
		PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "traefik"}}}
	internal := networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "10.128.0.5/32"}}
	tcp, websecure, https := corev1.ProtocolTCP, intstr.FromInt32(8443), intstr.FromInt32(443)
	tests := []struct {
		name    string
		gateway []networkingv1.NetworkPolicyEgressRule
		wantErr string
	}{
		{name: "none"},
		{name: "a gateway's pods on its public port", gateway: []networkingv1.NetworkPolicyEgressRule{
			{To: []networkingv1.NetworkPolicyPeer{traefik}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}}}}},
		{name: "a gateway's pods and a load balancer's address", gateway: []networkingv1.NetworkPolicyEgressRule{
			{To: []networkingv1.NetworkPolicyPeer{traefik}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}}},
			{To: []networkingv1.NetworkPolicyPeer{internal}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &https}}}}},
		{name: "a rule without peers", gateway: []networkingv1.NetworkPolicyEgressRule{
			{Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}}}},
			wantErr: "jobs' gateway rule 1 names no peer"},
		{name: "a peer that names nothing", gateway: []networkingv1.NetworkPolicyEgressRule{
			{To: []networkingv1.NetworkPolicyPeer{traefik, {}}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}}}},
			wantErr: "jobs' gateway rule 1 names no peer"},
		{name: "a later rule without ports", gateway: []networkingv1.NetworkPolicyEgressRule{
			{To: []networkingv1.NetworkPolicyPeer{traefik}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}}},
			{To: []networkingv1.NetworkPolicyPeer{internal}}},
			wantErr: "jobs' gateway rule 2 names no port"},
		{name: "a port without its number", gateway: []networkingv1.NetworkPolicyEgressRule{
			{To: []networkingv1.NetworkPolicyPeer{traefik}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &websecure}, {Protocol: &tcp}}}},
			wantErr: "jobs' gateway rule 1 names no port"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := installed()
			cfg := config()
			cfg.Gateway = tt.gateway
			err := New(client, cfg).Prepare(ctx, org)
			egress, getErr := client.NetworkingV1().NetworkPolicies(ns).Get(ctx, policyEgress, metav1.GetOptions{})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !apierrors.IsNotFound(getErr) {
					t.Errorf("Prepare() = %v, egress policy error = %v; want %q and no policy", err, getErr, tt.wantErr)
				}
				return
			}
			if err != nil || getErr != nil {
				t.Fatalf("Prepare() = %v, egress policy error = %v", err, getErr)
			}
			checkEgress(t, egress.Spec.Egress)
			if got := egress.Spec.Egress[4:]; len(got) != len(tt.gateway) || len(got) > 0 && !reflect.DeepEqual(got, tt.gateway) {
				t.Errorf("egress to the gateway = %+v, want %+v", got, tt.gateway)
			}
		})
	}
}

// launch is a run of a script that checks its commit out, with a token and a secret.
func launch(change func(*runner.Launch)) runner.Launch {
	l := runner.Launch{Run: runner.Run{ID: run, OrgID: org, Event: json.RawMessage(`{"kind":"push"}`)}, Script: "make", Image: "bash:5",
		Checkout: true, Timeout: time.Hour, Env: map[string]string{"COBRANCH_TOKEN": "cbr_token", "API_TOKEN": "s3cret", "COBRANCH_SHA": "abc"},
		MaskedValues: []string{"cbr_token", "s3cret"}}
	if change != nil {
		change(&l)
	}
	return l
}

func TestStart(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset()
	if err := New(client, config()).Start(ctx, launch(nil)); err != nil {
		t.Fatalf("Start() = %v", err)
	}
	pod, err := client.CoreV1().Pods(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := pod.Spec
	if pod.Labels[labelRun] != run.String() || s.RestartPolicy != corev1.RestartPolicyNever || *s.ActiveDeadlineSeconds != 3600 ||
		*s.AutomountServiceAccountToken || *s.EnableServiceLinks || s.NodeSelector["pool"] != "ci" || len(s.Tolerations) != 1 ||
		!*s.SecurityContext.RunAsNonRoot || *s.SecurityContext.RunAsUser != 65532 {
		t.Errorf("pod = %+v", pod)
	}
	if len(s.InitContainers) != 1 || s.InitContainers[0].Image != "cobranch:v1" || !slices.Equal(s.InitContainers[0].Args, []string{"checkout"}) {
		t.Errorf("init containers = %+v, want the checkout", s.InitContainers)
	}
	main := s.Containers[0]
	var names []string
	for _, e := range main.Env {
		names = append(names, e.Name)
		if e.ValueFrom.SecretKeyRef.Name != pod.Name || e.ValueFrom.SecretKeyRef.Key != e.Name {
			t.Errorf("variable %s = %+v, want it from the run's Secret", e.Name, e.ValueFrom)
		}
	}
	if main.Image != "bash:5" || !slices.Equal(main.Command, []string{"bash", "-eo", "pipefail", "/cobranch/script"}) ||
		main.WorkingDir != "/workspace" || !slices.Equal(names, []string{"API_TOKEN", "COBRANCH_SHA", "COBRANCH_TOKEN"}) ||
		len(main.VolumeMounts) != 2 || *main.SecurityContext.AllowPrivilegeEscalation {
		t.Errorf("main container = %+v", main)
	}
	secret, err := client.CoreV1().Secrets(ns).Get(ctx, pod.Name, metav1.GetOptions{})
	if err != nil || len(secret.OwnerReferences) != 1 || secret.OwnerReferences[0].Name != pod.Name || string(secret.Data["API_TOKEN"]) != "s3cret" ||
		string(secret.Data[keyScript]) != "make" || string(secret.Data[keyEvent]) != `{"kind":"push"}` ||
		string(secret.Data[keyMasked]) != `["cbr_token","s3cret"]` {
		t.Errorf("Secret = %+v, %v", secret, err)
	}
}

func TestStartKeepsArtifacts(t *testing.T) {
	tests := []struct {
		name        string
		class       string
		podSecurity string
		wantClass   *string
		// wantAs is who the sidecar runs as, and the capabilities it adds.
		wantAs string
	}{
		{name: "the cluster's storage class, as root to read what any user wrote", podSecurity: "baseline", wantAs: "0 [DAC_OVERRIDE]"},
		{name: "the installation's storage class", class: "fast", podSecurity: "privileged", wantClass: new("fast"), wantAs: "0 [DAC_OVERRIDE]"},
		{name: "namespaces that refuse root", podSecurity: "restricted", wantAs: "pod's []"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientset()
			cfg := config()
			cfg.ArtifactStorageClass, cfg.PodSecurity = tt.class, tt.podSecurity
			l := launch(func(l *runner.Launch) {
				l.Artifacts = []jobs.Artifact{{Name: "dist", Source: "/app/dist", Size: 2 << 30}, {Name: "report", Source: "/report", Size: 1 << 20},
					{Name: "docs", Source: "/workspace/docs", Size: 1 << 20}}
				l.ContainerEnv = map[string]map[string]string{runner.ArtifactsContainer: {runner.ArtifactsVariable: "[]"}}
			})
			if err := New(client, cfg).Start(ctx, l); err != nil {
				t.Fatalf("Start() = %v", err)
			}
			pod, err := client.CoreV1().Pods(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkArtifactsPod(t, pod.Spec, tt.wantClass)
			if got := runsAs(pod.Spec.InitContainers[2]); got != tt.wantAs {
				t.Errorf("the sidecar runs as %s, want %s", got, tt.wantAs)
			}
			if got := runsAs(pod.Spec.InitContainers[1]); got != "pod's []" {
				t.Errorf("the check runs as %s, want the pod's user", got)
			}
		})
	}
}

func TestStartSignsInToClouds(t *testing.T) {
	const credentials = "/cobranch-cloud/google/credentials.json"
	google := &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}
	tests := []struct {
		name        string
		podSecurity string
		cloud       *jobs.Cloud
		// wantInit is the pod's init containers, and wantEnv the variables of the job's container that no Secret holds.
		wantInit []string
		wantEnv  []string
	}{
		{name: "no cloud", podSecurity: "baseline", wantInit: []string{"cobranch-checkout", "setup"}, wantEnv: []string{"GOOGLE_APPLICATION_CREDENTIALS=/my/key.json"}},
		{name: "Google Cloud", podSecurity: "baseline", cloud: google, wantInit: []string{"cobranch-checkout", "cobranch-cloud-sign-in", "cobranch-cloud", "setup"},
			wantEnv: []string{"GOOGLE_APPLICATION_CREDENTIALS=" + credentials, "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE=" + credentials,
				"CLOUDSDK_CONFIG=/cobranch-cloud-state/gcloud", "GOOGLE_APPLICATION_CREDENTIALS=/my/key.json"}},
		{name: "Google Cloud where namespaces refuse root", podSecurity: "restricted", cloud: google,
			wantInit: []string{"cobranch-checkout", "cobranch-cloud-sign-in", "cobranch-cloud", "setup"},
			wantEnv: []string{"GOOGLE_APPLICATION_CREDENTIALS=" + credentials, "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE=" + credentials,
				"CLOUDSDK_CONFIG=/cobranch-cloud-state/gcloud", "GOOGLE_APPLICATION_CREDENTIALS=/my/key.json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientset()
			cfg := config()
			cfg.PodSecurity = tt.podSecurity
			l := launch(func(l *runner.Launch) {
				l.Cloud = tt.cloud
				l.Pod = json.RawMessage(`{"initContainers":[{"name":"setup","image":"b"}],"containers":[{"name":"main","image":"b",` +
					`"env":[{"name":"GOOGLE_APPLICATION_CREDENTIALS","value":"/my/key.json"}]}]}`)
			})
			if err := New(client, cfg).Start(ctx, l); err != nil {
				t.Fatalf("Start() = %v", err)
			}
			pod, err := client.CoreV1().Pods(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkCloudPod(t, pod.Spec, tt.cloud != nil, tt.wantInit, tt.wantEnv)
		})
	}
}

// checkCloudPod checks the pod of a run whose job has an init container, setup, and a container that names its own
// credentials: Cobranch's containers for the clouds before the job's own, as the pod's user, with the volume to write
// in and the job's clouds, and the job's containers with the volume to read and the variables before their own, so
// that theirs win. None of it for a job that names no cloud.
func checkCloudPod(t *testing.T, s corev1.PodSpec, signsIn bool, wantInit, wantEnv []string) {
	t.Helper()
	var init, env []string
	for _, c := range s.InitContainers {
		init = append(init, c.Name)
	}
	for _, e := range s.Containers[0].Env {
		if e.ValueFrom == nil {
			env = append(env, e.Name+"="+e.Value)
		}
	}
	if !slices.Equal(init, wantInit) || !slices.Equal(env, wantEnv) {
		t.Errorf("init containers = %v, the job's variables = %v, want %v and %v", init, env, wantInit, wantEnv)
	}
	i := slices.IndexFunc(s.Volumes, func(v corev1.Volume) bool { return v.Name == "cobranch-cloud" })
	if !signsIn {
		if i >= 0 || cloudMount(s.Containers[0]) != "" {
			t.Errorf("volumes = %+v, the job's mounts = %+v, want none of the clouds'", s.Volumes, s.Containers[0].VolumeMounts)
		}
		return
	}
	checkCloudContainers(t, s, s.Volumes[i])
}

// checkCloudContainers checks Cobranch's containers for the clouds, their volume, and the job's containers' mounts.
func checkCloudContainers(t *testing.T, s corev1.PodSpec, volume corev1.Volume) {
	t.Helper()
	if volume.EmptyDir == nil || volume.EmptyDir.Medium != corev1.StorageMediumMemory {
		t.Errorf("the clouds' volume = %+v, want one in memory", volume)
	}
	signIn, sidecar, setup := s.InitContainers[1], s.InitContainers[2], s.InitContainers[3]
	const clouds = `{"google":{"provider":"projects/1/locations/global/workloadIdentityPools/pool/providers/cobranch"}}`
	for _, c := range []corev1.Container{signIn, sidecar} {
		if c.Image != "cobranch:v1" || c.Env[0].Name != runner.CloudVariable || c.Env[0].Value != clouds || cloudMount(c) != "/cobranch-cloud" ||
			runsAs(c) != "pod's []" || c.Resources.Requests.Memory().IsZero() {
			t.Errorf("container %s = %+v, want Cobranch's, as the pod's user, with the clouds and their volume to write in", c.Name, c)
		}
	}
	if !slices.Equal(signIn.Args, []string{"cloud-sign-in"}) || signIn.RestartPolicy != nil || !slices.Equal(sidecar.Args, []string{"cloud"}) ||
		sidecar.RestartPolicy == nil || *sidecar.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Errorf("sign-in = %+v, sidecar = %+v, want one that ends and a sidecar", signIn, sidecar)
	}
	for _, c := range []corev1.Container{setup, s.Containers[0]} {
		state := slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
			return m.Name == "cobranch-cloud-state" && m.MountPath == "/cobranch-cloud-state" && !m.ReadOnly
		})
		if cloudMount(c) != "/cobranch-cloud read-only" || !state {
			t.Errorf("container %s mounts %+v, want the clouds' volume, read-only, and their state's to write in", c.Name, c.VolumeMounts)
		}
	}
}

// cloudMount says where a container mounts the clouds' volume, and that it is read-only when it is; "" for none.
func cloudMount(c corev1.Container) string {
	for _, m := range c.VolumeMounts {
		if m.Name == "cobranch-cloud" && m.ReadOnly {
			return m.MountPath + " read-only"
		} else if m.Name == "cobranch-cloud" {
			return m.MountPath
		}
	}
	return ""
}

// runsAs says who a container runs as, the pod's user unless it names one, and the capabilities it adds; it always
// drops the rest and never escalates.
func runsAs(c corev1.Container) string {
	sc := c.SecurityContext
	if !slices.Equal(sc.Capabilities.Drop, []corev1.Capability{"ALL"}) || *sc.AllowPrivilegeEscalation {
		return fmt.Sprintf("unconfined: %+v", sc)
	}
	user := "pod's"
	if sc.RunAsUser != nil && sc.RunAsNonRoot != nil && !*sc.RunAsNonRoot {
		user = strconv.FormatInt(*sc.RunAsUser, 10)
	}
	return fmt.Sprintf("%s %v", user, sc.Capabilities.Add)
}

func TestStartTakesArtifacts(t *testing.T) {
	for podSecurity, wantAs := range map[string]string{"baseline": "0 [CHOWN DAC_OVERRIDE FOWNER]", "restricted": "pod's []"} {
		t.Run(podSecurity, func(t *testing.T) { startTakesArtifacts(t, podSecurity, wantAs) })
	}
}

// startTakesArtifacts checks the pod of a run that takes artifacts, where the namespaces enforce podSecurity.
func startTakesArtifacts(t *testing.T, podSecurity, wantAs string) {
	ctx := context.Background()
	client := fake.NewClientset()
	l := launch(func(l *runner.Launch) {
		l.Artifacts = []jobs.Artifact{{Name: "dist", Source: "/app/dist", Size: 2 << 30}}
		l.Takes = []jobs.TakenArtifact{{Name: "image", Job: "build", Target: "/in/image", Required: true, RunNumber: 4, Size: 100 << 20}, {Name: "docs", Job: "build", Target: "/in/docs"}}
		l.ContainerEnv = map[string]map[string]string{runner.ArtifactsRestoreContainer: {runner.TakesVariable: "[]"}}
	})
	cfg := config()
	cfg.PodSecurity = podSecurity
	if err := New(client, cfg).Start(ctx, l); err != nil {
		t.Fatalf("Start() = %v", err)
	}
	pod, err := client.CoreV1().Pods(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := pod.Spec
	if got := runsAs(s.InitContainers[2]); got != wantAs {
		t.Errorf("the restore runs as %s, want %s", got, wantAs)
	}
	var names []string
	for _, c := range s.InitContainers {
		names = append(names, c.Name)
	}
	if want := []string{"cobranch-checkout", runner.ArtifactsCheckContainer, runner.ArtifactsRestoreContainer, runner.ArtifactsContainer}; !slices.Equal(names, want) {
		t.Fatalf("init containers = %q, want %q", names, want)
	}
	restore := s.InitContainers[2]
	if got, want := mounts(restore), []string{"cobranch-take-0=/cobranch-takes/image", "cobranch-take-1=/cobranch-takes/docs"}; !slices.Equal(got, want) ||
		!slices.Equal(restore.Args, []string{"artifacts-restore"}) || restore.Image != "cobranch:v1" || restore.RestartPolicy != nil {
		t.Errorf("restore = %+v with mounts %q, want %q", restore, got, want)
	}
	if got, want := mounts(s.Containers[0]), []string{"cobranch-take-0=/in/image", "cobranch-take-1=/in/docs", "cobranch-artifact-0=/app/dist"}; !slices.Equal(got, want) {
		t.Errorf("the job's mounts = %q, want %q", got, want)
	}
	// What the run takes is not what it keeps: the sidecar that uploads never sees it.
	if got, want := mounts(s.InitContainers[3]), []string{"cobranch-artifact-0=/cobranch-artifacts/dist"}; !slices.Equal(got, want) {
		t.Errorf("the sidecar's mounts = %q, want %q", got, want)
	}
	if !slices.ContainsFunc(restore.Env, func(e corev1.EnvVar) bool { return e.Name == runner.TakesVariable }) ||
		slices.ContainsFunc(s.Containers[0].Env, func(e corev1.EnvVar) bool { return e.Name == runner.TakesVariable }) {
		t.Errorf("only the restore gets %s: restore %+v, main %+v", runner.TakesVariable, restore.Env, s.Containers[0].Env)
	}
	var sizes []string
	for _, v := range s.Volumes {
		if strings.HasPrefix(v.Name, "cobranch-take-") {
			size := v.Ephemeral.VolumeClaimTemplate.Spec.Resources.Requests[corev1.ResourceStorage]
			sizes = append(sizes, v.Name+"="+size.String())
		}
	}
	// The archive's size, a tenth more, and 64Mi; 64Mi alone for one no run kept.
	if want := []string{"cobranch-take-0=174Mi", "cobranch-take-1=64Mi"}; !slices.Equal(sizes, want) {
		t.Errorf("volumes = %q, want %q", sizes, want)
	}
}

// mounts lists where a container finds the volumes of the run's artifacts, kept and taken.
func mounts(c corev1.Container) []string {
	var out []string
	for _, m := range c.VolumeMounts {
		if strings.HasPrefix(m.Name, "cobranch-take-") || strings.HasPrefix(m.Name, "cobranch-artifact-") {
			out = append(out, m.Name+"="+m.MountPath)
		}
	}
	return out
}

// checkArtifactsPod checks the pod of a run that keeps /app/dist as dist, in 2Gi of class, and /report as report: its
// sidecar after the checkout, each artifact's volume where the job and the sidecar find it, and the list for the
// sidecar alone.
func checkArtifactsPod(t *testing.T, s corev1.PodSpec, class *string) {
	t.Helper()
	if check := s.InitContainers[1]; len(s.InitContainers) != 3 || s.InitContainers[0].Name != "cobranch-checkout" ||
		check.Name != runner.ArtifactsCheckContainer || !slices.Equal(check.Args, []string{"artifacts-check"}) || check.RestartPolicy != nil {
		t.Fatalf("init containers = %+v, want the checkout, the artifacts' check, then their sidecar", s.InitContainers)
	}
	sidecar := s.InitContainers[2]
	if sidecar.Name != runner.ArtifactsContainer || sidecar.Image != "cobranch:v1" || !slices.Equal(sidecar.Args, []string{"artifacts"}) ||
		*sidecar.RestartPolicy != corev1.ContainerRestartPolicyAlways || *s.TerminationGracePeriodSeconds != 3600 {
		t.Errorf("sidecar = %+v, grace %v", sidecar, s.TerminationGracePeriodSeconds)
	}
	mounted := func(c corev1.Container, volume, path string) bool {
		return slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == volume && m.MountPath == path })
	}
	if !mounted(s.Containers[0], "cobranch-artifact-0", "/app/dist") || !mounted(s.Containers[0], "cobranch-artifact-1", "/report") ||
		!mounted(sidecar, "cobranch-artifact-0", "/cobranch-artifacts/dist") || !mounted(sidecar, "cobranch-artifact-1", "/cobranch-artifacts/report") ||
		mounted(s.InitContainers[0], "cobranch-artifact-0", "/app/dist") {
		t.Errorf("mounts: main %+v, sidecar %+v, checkout %+v", s.Containers[0].VolumeMounts, sidecar.VolumeMounts, s.InitContainers[0].VolumeMounts)
	}
	// docs is in the workspace: no volume hides the checkout's files there, and the sidecar reads them in place.
	if slices.ContainsFunc(s.Volumes, func(v corev1.Volume) bool { return v.Name == "cobranch-artifact-2" }) ||
		slices.ContainsFunc(s.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == "/workspace/docs" }) ||
		!mounted(sidecar, "cobranch-workspace", "/workspace") {
		t.Errorf("an artifact in the workspace: volumes %+v, main %+v, sidecar %+v", s.Volumes, s.Containers[0].VolumeMounts, sidecar.VolumeMounts)
	}
	if !slices.ContainsFunc(sidecar.Env, func(e corev1.EnvVar) bool { return e.Name == runner.ArtifactsVariable }) ||
		slices.ContainsFunc(s.Containers[0].Env, func(e corev1.EnvVar) bool { return e.Name == runner.ArtifactsVariable }) {
		t.Errorf("only the sidecar gets %s: sidecar %+v, main %+v", runner.ArtifactsVariable, sidecar.Env, s.Containers[0].Env)
	}
	i := slices.IndexFunc(s.Volumes, func(v corev1.Volume) bool { return v.Name == "cobranch-artifact-0" })
	if i < 0 || s.Volumes[i].Ephemeral == nil {
		t.Fatalf("volumes = %+v, want an ephemeral one per artifact", s.Volumes)
	}
	claim := s.Volumes[i].Ephemeral.VolumeClaimTemplate.Spec
	if size := claim.Resources.Requests[corev1.ResourceStorage]; size.Value() != 2<<30 || !reflect.DeepEqual(claim.StorageClassName, class) {
		t.Errorf("claim = %+v, want 2Gi of class %v", claim, class)
	}
}

func TestStartWithoutPullSecrets(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset()
	l := launch(func(l *runner.Launch) {
		l.Script, l.Pod = "", json.RawMessage(`{"imagePullSecrets":[{"name":"registry"}],"containers":[{"name":"a","image":"b"}]}`)
	})
	cfg := config()
	cfg.ImagePullSecrets = []string{"registry"}
	if err := New(client, cfg).Start(ctx, l); err != nil {
		t.Fatalf("Start() = %v", err)
	}
	pod, err := client.CoreV1().Pods(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{})
	if err != nil || len(pod.Spec.ImagePullSecrets) != 0 {
		t.Errorf("pod's image pull secrets = %+v, %v; want none: a run never pulls with the installation's", pod.Spec.ImagePullSecrets, err)
	}
}

func TestStartRefusals(t *testing.T) {
	quota := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "run", errors.New(`exceeded quota: cobranch-quota, requested: pods=1`))
	security := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "run", errors.New(`violates PodSecurity "restricted:latest": privileged`))
	tests := []struct {
		name   string
		launch runner.Launch
		create error
		want   error
		says   string
	}{
		{name: "a pod spec with a field pods have not", want: runner.ErrRefused, says: `unknown field "bogus"`,
			launch: launch(func(l *runner.Launch) { l.Pod = json.RawMessage(`{"bogus":1,"containers":[]}`) })},
		{name: "a field spelt in another case", want: runner.ErrRefused, says: `unknown field "containers[0].Env"`,
			launch: launch(func(l *runner.Launch) {
				l.Pod = json.RawMessage(`{"containers":[{"name":"a","image":"b","Env":[{"name":"K","valueFrom":{"secretKeyRef":{"name":"s","key":"k"}}}]}]}`)
			})},
		{name: "a field given twice", want: runner.ErrRefused, says: `duplicate field "containers"`,
			launch: launch(func(l *runner.Launch) {
				l.Pod = json.RawMessage(`{"containers":[{"name":"a","image":"b"}],"containers":[{"name":"c","image":"d"}]}`)
			})},
		{name: "a volume named as Cobranch's", want: runner.ErrRefused, says: "volume cobranch-run takes a name of Cobranch's own",
			launch: launch(func(l *runner.Launch) {
				l.Pod = json.RawMessage(`{"containers":[{"name":"a","image":"b"}],"volumes":[{"name":"cobranch-run","emptyDir":{}}]}`)
			})},
		{name: "a volume named as the clouds'", want: runner.ErrRefused, says: "volume cobranch-cloud takes a name of Cobranch's own",
			launch: launch(func(l *runner.Launch) {
				l.Pod = json.RawMessage(`{"containers":[{"name":"a","image":"b"}],"volumes":[{"name":"cobranch-cloud","emptyDir":{}}]}`)
			})},
		{name: "a mount of the clouds' volume", want: runner.ErrRefused, says: "container a mounts a volume or a path of Cobranch's own, for its clouds",
			launch: launch(func(l *runner.Launch) {
				l.Cloud = &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "p"}}
				l.Pod = json.RawMessage(`{"containers":[{"name":"a","image":"b","volumeMounts":[{"name":"cobranch-cloud","mountPath":"/tmp/x"}]}]}`)
			})},
		{name: "a mount at the clouds' path", want: runner.ErrRefused, says: "container a mounts a volume or a path of Cobranch's own, for its clouds",
			launch: launch(func(l *runner.Launch) {
				l.Cloud = &jobs.Cloud{Google: &jobs.GoogleCloud{Provider: "p"}}
				l.Pod = json.RawMessage(`{"initContainers":[{"name":"a","image":"b","volumeMounts":[{"name":"mine","mountPath":"/cobranch-cloud-state"}]}],` +
					`"containers":[{"name":"c","image":"b"}],"volumes":[{"name":"mine","emptyDir":{}}]}`)
			})},
		{name: "no room in the quota", launch: launch(nil), create: quota, want: runner.ErrNoRoom, says: "exceeded quota"},
		{name: "a pod admission refuses", launch: launch(nil), create: security, want: runner.ErrRefused, says: "violates PodSecurity"},
		{name: "a pod left by an earlier attempt", launch: launch(nil),
			create: apierrors.NewAlreadyExists(schema.GroupResource{Resource: "pods"}, "run"), says: "from an earlier attempt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewClientset()
			if tt.create != nil {
				client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, tt.create })
			}
			err := New(client, config()).Start(context.Background(), tt.launch)
			if err == nil || (tt.want != nil && !errors.Is(err, tt.want)) || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("Start() = %v, want %v saying %q", err, tt.want, tt.says)
			}
		})
	}
}

// left is the status of a container that exited 1 and left message as its termination message.
func left(name, message string) corev1.ContainerStatus {
	return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error", Message: message}}}
}

func TestPods(t *testing.T) {
	deadline := int64(600)
	exited := func(name string, code int32, reason string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Reason: reason}}}
	}
	tests := []struct {
		name   string
		status corev1.PodStatus
		want   runner.Pod
	}{
		{name: "running", status: corev1.PodStatus{Phase: corev1.PodRunning}, want: runner.Pod{Outcome: runner.Pending}},
		{name: "pending", status: corev1.PodStatus{Phase: corev1.PodPending}, want: runner.Pod{Outcome: runner.Pending}},
		{name: "succeeded", status: corev1.PodStatus{Phase: corev1.PodSucceeded}, want: runner.Pod{Outcome: runner.Succeeded}},
		{name: "past its deadline", status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "DeadlineExceeded"},
			want: runner.Pod{Outcome: runner.Failed, Reason: "timed out after 10m0s"}},
		{name: "a container that failed", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{exited("cobranch-checkout", 0, "Completed")},
			ContainerStatuses:     []corev1.ContainerStatus{exited("main", 2, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container main exited 2"}},
		{name: "a container out of memory", status: corev1.PodStatus{Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{exited("main", 137, "OOMKilled")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container main exited 137: OOMKilled"}},
		{name: "evicted", status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "The node was low on resource: memory."},
			want: runner.Pod{Outcome: runner.Failed, Reason: "its pod failed: The node was low on resource: memory."}},
		{name: "succeeded, its artifacts kept", status: corev1.PodStatus{Phase: corev1.PodSucceeded,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.ArtifactsContainer, 0, "Completed")}},
			want: runner.Pod{Outcome: runner.Succeeded}},
		{name: "succeeded, its artifacts not kept", status: corev1.PodStatus{Phase: corev1.PodSucceeded,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.ArtifactsContainer, 1, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "keeping its artifacts failed: container cobranch-artifacts exited 1"}},
		{name: "succeeded, its artifacts not kept, for the reason the sidecar left", status: corev1.PodStatus{Phase: corev1.PodSucceeded, InitContainerStatuses: []corev1.ContainerStatus{left(runner.ArtifactsContainer, "artifact image wasn't kept: its directory is empty\n")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "keeping its artifacts failed: artifact image wasn't kept: its directory is empty"}},
		{name: "artifacts it can't keep", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.ArtifactsCheckContainer, 1, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container cobranch-artifacts-check exited 1"}},
		{name: "artifacts it can't keep, for the reason the check left", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{left(runner.ArtifactsCheckContainer, "this run can't keep its artifacts: no room\n")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "this run can't keep its artifacts: no room"}},
		{name: "a container that failed, and its artifacts not kept", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.ArtifactsContainer, 1, "Error")},
			ContainerStatuses:     []corev1.ContainerStatus{exited("main", 2, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container main exited 2"}},
		{name: "a container that failed, and the cloud's sidecar killed", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.CloudContainer, 137, "Error")},
			ContainerStatuses:     []corev1.ContainerStatus{exited("main", 2, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container main exited 2"}},
		{name: "a cloud it can't sign in to", status: corev1.PodStatus{Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{exited(runner.CloudSignInContainer, 1, "Error")}},
			want: runner.Pod{Outcome: runner.Failed, Reason: "container cobranch-cloud-sign-in exited 1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "run-" + run.String(), Namespace: ns, Labels: map[string]string{labelRun: run.String()}},
				Spec: corev1.PodSpec{ActiveDeadlineSeconds: &deadline}, Status: tt.status}
			stray := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: ns}}
			pods, err := New(fake.NewClientset(pod, stray), config()).Pods(context.Background(), org)
			if got := pods[run]; err != nil || len(pods) != 1 || got.Outcome != tt.want.Outcome || got.Reason != tt.want.Reason {
				t.Errorf("Pods() = %+v, %v, want %+v", pods, err, tt.want)
			}
		})
	}
}

func TestWaitOf(t *testing.T) {
	waits := func(name, reason, message string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}}}
	}
	unscheduled := corev1.PodCondition{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable,
		Message: "0/3 nodes are available: 3 Insufficient cpu."}
	tests := []struct {
		name   string
		status corev1.PodStatus
		want   *jobs.PodWait
	}{
		{name: "pending, nothing said yet", status: corev1.PodStatus{Phase: corev1.PodPending}},
		{name: "scheduled and starting", status: corev1.PodStatus{Phase: corev1.PodPending,
			Conditions:        []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{waits("main", "ContainerCreating", "")}}},
		{name: "running", status: corev1.PodStatus{Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{Name: "main", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}},
		{name: "no node fits it", status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{unscheduled}},
			want: &jobs.PodWait{Reason: jobs.PodUnscheduled, Message: "0/3 nodes are available: 3 Insufficient cpu."}},
		{name: "an image it can't pull", status: corev1.PodStatus{Phase: corev1.PodPending,
			ContainerStatuses: []corev1.ContainerStatus{waits("main", "ImagePullBackOff", `Back-off pulling image "example.com/none:1"`)}},
			want: &jobs.PodWait{Reason: jobs.PodImageUnpulled, Message: `main: ImagePullBackOff: Back-off pulling image "example.com/none:1"`}},
		{name: "a container the kubelet can't create", status: corev1.PodStatus{Phase: corev1.PodPending,
			InitContainerStatuses: []corev1.ContainerStatus{waits("cobranch-checkout", "CreateContainerConfigError", `secret "x" not found`)}},
			want: &jobs.PodWait{Reason: jobs.PodContainerUnmade, Message: `cobranch-checkout: CreateContainerConfigError: secret "x" not found`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := outcomeOf(&corev1.Pod{Status: tt.status}).Wait
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("outcomeOf().Wait = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLogs(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientset()
	c := New(client, config())
	if logs, err := c.Logs(ctx, org, run, 100); err != nil || logs != nil {
		t.Errorf("Logs() of no pod = %v, %v, want none", logs, err)
	}
	if err := c.Start(ctx, launch(nil)); err != nil {
		t.Fatal(err)
	}
	logs, err := c.Logs(ctx, org, run, 100)
	if err != nil || len(logs) != 2 || logs["main"] == nil || logs["cobranch-checkout"] == nil {
		t.Errorf("Logs() = %q, %v, want the checkout's and main's", logs, err)
	}
	if err := c.Remove(ctx, org, run); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Secrets(ns).Get(ctx, "run-"+run.String(), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("the Secret after Remove(): error = %v, want not found", err)
	}
	if err := c.Remove(ctx, org, run); err != nil {
		t.Errorf("Remove() of a removed run = %v", err)
	}
}

func TestMask(t *testing.T) {
	tests := []struct {
		name   string
		log    string
		values []string
		want   string
	}{
		{name: "a token", log: "token cbr_abcd used", values: []string{"cbr_abcd"}, want: "token *** used"},
		{name: "a short value", log: "abc and abc", values: []string{"abc"}, want: "abc and abc"},
		{name: "an ID token, which no value lists", log: "got eyJhbGciOiJSUzI1NiIsImtpZCI6IjAxOTNhOGMyIiwidHlwIjoiSldUIn0.e30.c2ln ok", want: "got *** ok"},
		{name: "a value inside another", log: "key=s3cret-s3cret", values: []string{"s3cret", "s3cret-s3cret"}, want: "key=***"},
		{name: "a value of several lines", log: "line one\nother\nline two", values: []string{"line one\nline two"}, want: "***\nother\n***"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(mask([]byte(tt.log), tt.values)); got != tt.want {
				t.Errorf("mask() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMaskLines(t *testing.T) {
	const stamp = "2026-11-05T08:00:01.123456789Z"
	tests := []struct {
		name    string
		log     string
		stamped bool
		want    string
	}{
		{name: "each line's text, never its time", log: stamp + " key 2026\n" + stamp + " ok\n", stamped: true, want: stamp + " key ***\n" + stamp + " ok\n"},
		{name: "a line without its time, whole", log: stamp + " one\n2026 cut", stamped: true, want: stamp + " one\n*** cut"},
		{name: "a log without times, whole", log: "key 2026\n", want: "key ***\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(maskLines([]byte(tt.log), []string{"2026"}, tt.stamped)); got != tt.want {
				t.Errorf("maskLines() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSteps(t *testing.T) {
	started, ended := metav1.NewTime(time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC)), metav1.NewTime(time.Date(2026, 11, 5, 8, 0, 6, 0, time.UTC))
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "run-" + run.String(), Namespace: ns, Labels: map[string]string{labelRun: run.String()}},
		Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "cobranch-checkout"}, {Name: "deps"}, {Name: "lint"}},
			Containers: []corev1.Container{{Name: "test"}, {Name: "build"}, {Name: "notify"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning,
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: "cobranch-checkout", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", StartedAt: started, FinishedAt: ended}}},
				{Name: "deps", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled", StartedAt: started, FinishedAt: ended}}},
				{Name: "lint", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}}}},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "test", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}}},
				{Name: "build", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}}}
	steps, err := New(fake.NewClientset(pod), config()).Steps(context.Background(), org, run)
	var got []string
	for _, s := range steps {
		got = append(got, fmt.Sprintf("%s %s %d %q %v %v", s.Name, s.State, s.ExitCode, s.Reason, s.StartedAt != nil, s.EndedAt != nil))
	}
	want := []string{`cobranch-checkout succeeded 0 "" true true`, `deps failed 137 "OOMKilled" true true`, `lint waiting 0 "" false false`,
		`test running 0 "" true false`, `build waiting 0 "ImagePullBackOff" false false`, `notify waiting 0 "" false false`}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Steps() = %q, %v, want %q", got, err, want)
	}
	if steps, err := New(fake.NewClientset(), config()).Steps(context.Background(), org, run); err != nil || steps != nil {
		t.Errorf("Steps() of a pod that is gone = %v, %v, want none", steps, err)
	}
}

func TestNamespacesAndDrop(t *testing.T) {
	ctx := context.Background()
	other := uuid.MustParse("0193a8c0-0000-7000-8000-000000000002")
	labelled := func(name, installation string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{labelInstallation: installation}}}
	}
	// An environment's namespace carries the installation's label as well, whatever its name.
	environment := labelled("cobranch-jobs-0193a8c0-0000-7000-8000-000000000003", "cobranch-cobranch")
	environment.Labels[labelEnvironment] = uuid.NewString()
	client := fake.NewClientset(labelled(ns, "cobranch-cobranch"), labelled("cobranch-jobs-"+other.String(), "cobranch-cobranch"),
		labelled("elsewhere-jobs-"+other.String(), "another"), labelled("cobranch-jobs-x", "cobranch-cobranch"), environment)
	c := New(client, config())
	got, err := c.Namespaces(ctx)
	slices.SortFunc(got, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	if err != nil || !slices.Equal(got, []uuid.UUID{org, other}) {
		t.Errorf("Namespaces() = %v, %v, want both organizations, and no environment's", got, err)
	}
	if err := c.Drop(ctx, org); err != nil {
		t.Fatal(err)
	}
	if err := c.Drop(ctx, org); err != nil {
		t.Errorf("Drop() of a dropped namespace = %v", err)
	}
	if got, err := c.Namespaces(ctx); err != nil || !slices.Equal(got, []uuid.UUID{other}) {
		t.Errorf("Namespaces() after Drop() = %v, %v", got, err)
	}
}

// TestRenderWithoutCheckout starts a delivery's pod that checks nothing out, as a Helm root's that uninstalls its
// release does: its command alone, with no init container.
func TestRenderWithoutCheckout(t *testing.T) {
	ctx := context.Background()
	delivery := uuid.MustParse("0193a8c0-0000-7000-8000-0000000000de")
	client := fake.NewClientset()
	c := New(client, config())
	args := []string{"release", "--uninstall", "--root", "web"}
	if err := c.StartRender(ctx, deliverer.Render{ID: delivery, OrgID: org, Args: args, Env: map[string]string{"COBRANCH_TOKEN": "cbd_token"},
		MaskedValues: []string{"cbd_token"}, Timeout: 15 * time.Minute}); err != nil {
		t.Fatalf("StartRender() = %v", err)
	}
	pod, err := client.CoreV1().Pods(ns).Get(ctx, "render-"+delivery.String(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s := pod.Spec; len(s.InitContainers) != 0 || len(s.Containers) != 1 || !slices.Equal(s.Containers[0].Args, args) || *s.ActiveDeadlineSeconds != 900 {
		t.Errorf("pod = %+v, want its command alone, nothing checked out", s)
	}
}

// TestRenders starts a delivery's render pod beside a run's, and lists, reads and removes each apart from the other:
// the runs never see a render pod, nor the renders a run's.
func TestRenders(t *testing.T) {
	ctx := context.Background()
	delivery := uuid.MustParse("0193a8c0-0000-7000-8000-0000000000dd")
	client := fake.NewClientset()
	cfg := config()
	cfg.RenderResources = corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}}
	c := New(client, cfg)
	if err := c.Start(ctx, launch(nil)); err != nil {
		t.Fatalf("Start() = %v", err)
	}
	render := deliverer.Render{ID: delivery, OrgID: org, Args: []string{"render", "--target", "preview"}, Checkout: true,
		Env: map[string]string{"COBRANCH_TOKEN": "cbd_token", "COBRANCH_UPLOAD_URL": "http://rest/v1/…"}, MaskedValues: []string{"cbd_token"},
		Timeout: 10 * time.Minute}
	if err := c.StartRender(ctx, render); err != nil {
		t.Fatalf("StartRender() = %v", err)
	}
	pod, err := client.CoreV1().Pods(ns).Get(ctx, "render-"+delivery.String(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := pod.Spec
	main := s.Containers[0]
	if pod.Labels[labelDelivery] != delivery.String() || pod.Labels[labelRun] != "" || *s.ActiveDeadlineSeconds != 600 ||
		len(s.InitContainers) != 1 || s.InitContainers[0].Name != "cobranch-checkout" || main.Name != "render" || main.Image != "cobranch:v1" ||
		!slices.Equal(main.Args, []string{"render", "--target", "preview"}) || main.Resources.Limits.Memory().String() != "2Gi" ||
		main.WorkingDir != "/workspace" || len(main.Env) != 2 || main.Env[0].ValueFrom.SecretKeyRef.Name != pod.Name {
		t.Errorf("render pod = %+v", pod)
	}
	secret, err := client.CoreV1().Secrets(ns).Get(ctx, pod.Name, metav1.GetOptions{})
	if err != nil || string(secret.Data["COBRANCH_TOKEN"]) != "cbd_token" || string(secret.Data[keyMasked]) != `["cbd_token"]` {
		t.Errorf("Secret = %+v, %v", secret, err)
	}
	runs, err := c.Pods(ctx, org)
	if _, ok := runs[run]; err != nil || len(runs) != 1 || !ok {
		t.Errorf("Pods() = %v, %v, want the run's alone", runs, err)
	}
	renders, err := c.Renders(ctx, org)
	if _, ok := renders[delivery]; err != nil || len(renders) != 1 || !ok {
		t.Errorf("Renders() = %v, %v, want the render's alone", renders, err)
	}
	if err := c.RemoveRender(ctx, org, delivery); err != nil {
		t.Fatalf("RemoveRender() = %v", err)
	}
	if renders, err := c.Renders(ctx, org); err != nil || len(renders) != 0 {
		t.Errorf("Renders() after RemoveRender = %v, %v", renders, err)
	}
	if runs, err := c.Pods(ctx, org); err != nil || len(runs) != 1 {
		t.Errorf("Pods() after RemoveRender = %v, %v, want the run's still", runs, err)
	}
}

// TestRenderAlreadyThere starts a root's pod that is there already, as a second controller working the same delivery
// does: the pod and its Secret stay as they are, for the root runs once, and only a Secret the pod still waits for is
// made, owned by the pod that is there (ENG-432).
func TestRenderAlreadyThere(t *testing.T) {
	ctx := context.Background()
	for _, secretThere := range []bool{true, false} {
		t.Run(fmt.Sprintf("its Secret there: %t", secretThere), func(t *testing.T) {
			client := fake.NewClientset()
			name := startTwice(ctx, t, New(client, config()), client, secretThere)
			pod, err := client.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil || pod.Annotations["started"] != "first" {
				t.Fatalf("pod = %+v, %v, want the one that was there", pod, err)
			}
			want := map[bool]string{true: "cbd_first", false: "cbd_second"}[secretThere]
			secret, err := client.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil || string(secret.Data["COBRANCH_TOKEN"]) != want || len(secret.OwnerReferences) != 1 || secret.OwnerReferences[0].Name != name {
				t.Errorf("Secret = %+v, %v, want %s's token, owned by the pod", secret, err, want)
			}
		})
	}
}

// startTwice starts a root's pod, marks it as the first, deletes its Secret unless secretThere, and starts the root
// again, with another token, as a second controller would. It answers the pod's name.
func startTwice(ctx context.Context, t *testing.T, c *Cluster, client *fake.Clientset, secretThere bool) string {
	t.Helper()
	root := uuid.MustParse("0193a8c0-0000-7000-8000-0000000000df")
	render := func(token string) deliverer.Render {
		return deliverer.Render{ID: root, OrgID: org, Args: []string{"render", "--root", "web"}, Checkout: true,
			Env: map[string]string{"COBRANCH_TOKEN": token}, MaskedValues: []string{token}, Timeout: 10 * time.Minute}
	}
	if err := c.StartRender(ctx, render("cbd_first")); err != nil {
		t.Fatalf("StartRender() = %v", err)
	}
	name := "render-" + root.String()
	first, err := client.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	first.Annotations = map[string]string{"started": "first"}
	if _, err := client.CoreV1().Pods(ns).Update(ctx, first, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if !secretThere {
		if err := client.CoreV1().Secrets(ns).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.StartRender(ctx, render("cbd_second")); err != nil {
		t.Errorf("StartRender() of a pod that is there = %v, want it kept", err)
	}
	return name
}

// TestRenderWithArtifact gives the pod of an image root that takes an artifact a volume for it, sized for its
// archive, at the artifact's directory in the root's container, and no container to restore it: the root's own
// downloads it when it reads the image.
func TestRenderWithArtifact(t *testing.T) {
	tests := []struct {
		name     string
		artifact *jobs.TakenArtifact
		want     string
	}{
		{name: "an artifact", artifact: &jobs.TakenArtifact{Name: "image", Target: "/cobranch-image/image", RunNumber: 4, Size: 1000 << 20},
			want: "1164Mi at /cobranch-image/image"},
		{name: "none", want: "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			root := uuid.MustParse("0193a8c0-0000-7000-8000-0000000000df")
			client := fake.NewClientset()
			if err := New(client, config()).StartRender(ctx, deliverer.Render{ID: root, OrgID: org, Args: []string{"image"}, Artifact: tt.artifact,
				Env: map[string]string{"COBRANCH_TOKEN": "cbd_token"}, Timeout: 30 * time.Minute}); err != nil {
				t.Fatalf("StartRender() = %v", err)
			}
			pod, err := client.CoreV1().Pods(ns).Get(ctx, "render-"+root.String(), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			got := imageVolume(pod.Spec)
			if got != tt.want || len(pod.Spec.InitContainers) != 0 {
				t.Errorf("the artifact's volume = %s, with %d init containers, want %s and none", got, len(pod.Spec.InitContainers), tt.want)
			}
		})
	}
}

// imageVolume says what volume s has for an image root's artifact, by its size and where its first container mounts
// it to write: none without one.
func imageVolume(s corev1.PodSpec) string {
	got := "none"
	for _, v := range s.Volumes {
		if v.Name == "cobranch-image" && v.Ephemeral != nil {
			size := v.Ephemeral.VolumeClaimTemplate.Spec.Resources.Requests[corev1.ResourceStorage]
			got = size.String() + " at"
		}
	}
	for _, m := range s.Containers[0].VolumeMounts {
		if m.Name == "cobranch-image" && !m.ReadOnly {
			got += " " + m.MountPath
		}
	}
	return got
}
