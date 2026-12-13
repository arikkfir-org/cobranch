package incluster_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"cobranch.dev/internal/adapters/incluster"
	"cobranch.dev/internal/services/deliverer"
)

// assetsEnv names the variable that holds the directory with the etcd and kube-apiserver binaries the tests start a
// throwaway API server from. CI sets it; without it, the tests are skipped, except in CI, where they fail.
const assetsEnv = "COBRANCH_TEST_KUBE_ASSETS"

// The installation the tests deliver for: its namespace and its controller's ServiceAccount, as the chart names them,
// and the ServiceAccount of a repository the operator listed, in a namespace of the operator's.
const (
	home          = "cobranch"
	controller    = "cobranch-controller"
	listedHome    = "platform"
	listedAccount = "deliverer"
)

// admin is the throwaway API server's administrator, and asController its configuration as the controller, granted
// what the chart grants it for a listed repository; both nil without assetsEnv.
var admin, asController *rest.Config

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run starts the throwaway API server when assetsEnv names its binaries, grants the controller what the chart does,
// and runs the tests.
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
	user, err := env.AddUser(envtest.User{Name: "system:serviceaccount:" + home + ":" + controller}, nil)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "adding the controller:", err) // stderr is gone; nothing to tell
		return 1
	}
	if err := grant(context.Background(), cfg); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "granting the controller its role:", err) // stderr is gone; nothing to tell
		return 1
	}
	admin, asController = cfg, user.Config()
	return m.Run()
}

// grant makes the listed repository's namespace, and lets the controller impersonate its account there and do
// nothing else, as the chart does.
func grant(ctx context.Context, cfg *rest.Config) error {
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("making a client: %w", err)
	}
	if _, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: listedHome}}, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating namespace %s: %w", listedHome, err)
	}
	if _, err := client.RbacV1().Roles(listedHome).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "impersonate"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"impersonate"}, ResourceNames: []string{listedAccount}},
	}}, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("creating the impersonation role: %w", err)
	}
	subject := []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: home, Name: controller}}
	if _, err := client.RbacV1().RoleBindings(listedHome).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "impersonate"},
		RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "impersonate"}, Subjects: subject}, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("binding the impersonation role: %w", err)
	}
	return nil
}

// fixture is the throwaway API server: the cluster as the listed repository delivers into it, an administrator's
// client, and an environment of the test's own.
type fixture struct {
	target deliverer.Target
	admin  kubernetes.Interface
	env    deliverer.Environment
}

// newFixture is a fixture over the tests' installation, or skips the test without an API server, except in CI.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	if admin == nil {
		if os.Getenv("CI") != "" {
			t.Fatal(assetsEnv + " is not set, and CI must run the tests that need an API server")
		}
		t.Skip(assetsEnv + " is not set")
	}
	target, err := incluster.As(asController, "cobranch-cobranch", listedHome, listedAccount)
	if err != nil {
		t.Fatal(err)
	}
	client, err := kubernetes.NewForConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{target: target, admin: client, env: deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(),
		Namespace: "website-" + uuid.NewString()[:8]}}
}

// configMaps is a render of a ConfigMap of each name.
func configMaps(names ...string) string {
	docs := make([]string, 0, len(names))
	for _, n := range names {
		docs = append(docs, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: "+n+"\ndata:\n  greeting: hello\n")
	}
	return strings.Join(docs, "---\n")
}

// names is objects' kind/name, in order.
func names(objects []deliverer.Object) []string {
	out := make([]string, 0, len(objects))
	for _, o := range objects {
		out = append(out, o.String())
	}
	return out
}

// TestAs delivers a listed repository as its account: into a namespace the operator made and granted it, which it
// uses as it is, where the cluster's RBAC alone says what it applies; and nowhere the operator granted it nothing.
func TestAs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	target := f.target
	// The operator's side: a namespace of its own making, where the account may read the namespace and write ConfigMaps, and nothing else.
	if _, err := f.admin.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: f.env.Namespace}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	all := []string{"get", "list", "watch", "create", "update", "patch", "delete"}
	if _, err := f.admin.RbacV1().Roles(f.env.Namespace).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "deliverer"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: all},
			{APIGroups: []string{""}, Resources: []string{"namespaces"}, Verbs: []string{"get"}}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.admin.RbacV1().RoleBindings(f.env.Namespace).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "deliverer"},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "deliverer"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: listedHome, Name: listedAccount}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := target.Prepare(ctx, f.env); err != nil {
		t.Fatalf("Prepare() = %v, want the operator's namespace used as it is", err)
	}
	ns, err := f.admin.CoreV1().Namespaces().Get(ctx, f.env.Namespace, metav1.GetOptions{})
	if err != nil || len(ns.Labels) != 1 { // kubernetes.io/metadata.name alone
		t.Errorf("the namespace's labels = %v, %v, want them left as the operator's", ns.Labels, err)
	}
	policies, err := f.admin.NetworkingV1().NetworkPolicies(f.env.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(policies.Items) != 0 {
		t.Errorf("the namespace's NetworkPolicies = %d, %v, want none: the fences are the operator's", len(policies.Items), err)
	}
	applied, err := target.Apply(ctx, f.env, []byte(configMaps("site")))
	if err != nil || !slices.Equal(names(applied), []string{"ConfigMap/site"}) {
		t.Fatalf("Apply() = %v, %v, want ConfigMap/site applied", names(applied), err)
	}
	service := "apiVersion: v1\nkind: Service\nmetadata:\n  name: site\nspec:\n  ports:\n    - port: 80\n"
	if applied, err := target.Apply(ctx, f.env, []byte(service)); !errors.Is(err, deliverer.ErrRefused) || len(applied) > 0 {
		t.Errorf("Apply(a Service) = %v, %v, want refused: the account may not read Services", names(applied), err)
	}
	policy := "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: open\nspec:\n  podSelector: {}\n"
	if _, err := f.admin.RbacV1().Roles(f.env.Namespace).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "policies"},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{"networking.k8s.io"}, Resources: []string{"networkpolicies"}, Verbs: all}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.admin.RbacV1().RoleBindings(f.env.Namespace).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "policies"},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "policies"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: listedHome, Name: listedAccount}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// The grant takes a moment to reach the API server's authorizer.
	var policyErr error
	for range 50 {
		if applied, policyErr = target.Apply(ctx, f.env, []byte(policy)); policyErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if policyErr != nil || !slices.Equal(names(applied), []string{"NetworkPolicy/open"}) {
		t.Errorf("Apply(a NetworkPolicy) = %v, %v, want it applied once the operator grants the account the kind", names(applied), policyErr)
	}
	elsewhere := f.env
	elsewhere.ID, elsewhere.Namespace = uuid.New(), "elsewhere-"+uuid.NewString()[:8]
	if err := target.Prepare(ctx, elsewhere); !errors.Is(err, deliverer.ErrRefused) || !strings.Contains(err.Error(), "may not make it") {
		t.Errorf("Prepare(a missing namespace) = %v, want refused: the account may not make namespaces", err)
	}
}
