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
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/adapters/incluster"
	"cobranch.dev/internal/services/deliverer"
)

// assetsEnv names the variable that holds the directory with the etcd and kube-apiserver binaries the tests start a
// throwaway API server from. CI sets it; without it, the tests are skipped, except in CI, where they fail.
const assetsEnv = "COBRANCH_TEST_KUBE_ASSETS"

// The installation the tests deliver for, as the chart names it and its roles: its namespace, its controller's
// ServiceAccount, the role that lets the controller act as an environment's account and the one each account gets.
// The test's API server runs no controller that aggregates Kubernetes's admin role, so the account role is the
// tests' own.
const (
	installation      = "cobranch-cobranch"
	home              = "cobranch"
	controller        = "cobranch-controller"
	jobsPrefix        = "cobranch-jobs-"
	impersonationRole = installation + "-delivery-impersonation"
	accountRole       = installation + "-test-account"
)

// all is every verb that changes or reads an object.
var all = []string{"get", "list", "watch", "create", "update", "patch", "delete"}

// admin is the throwaway API server's administrator, and asController its configuration as the controller, granted
// what the chart grants it; both nil without assetsEnv.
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

// grant makes the roles the chart makes, and grants the controller cluster-wide what the chart does for an
// installation with listed repositories: namespaces, ServiceAccounts, RoleBindings, and binding the account role and
// the impersonation role, and nothing else.
func grant(ctx context.Context, cfg *rest.Config) error {
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("making a client: %w", err)
	}
	roles := []*rbacv1.ClusterRole{
		{ObjectMeta: metav1.ObjectMeta{Name: installation + "-controller"}, Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"namespaces"}, Verbs: all},
			{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"get", "create"}},
			{APIGroups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"rolebindings"}, Verbs: all},
			{APIGroups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"clusterroles"}, Verbs: []string{"get", "bind"},
				ResourceNames: []string{impersonationRole, accountRole}},
		}},
		{ObjectMeta: metav1.ObjectMeta{Name: impersonationRole}, Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"impersonate"}},
		}},
		{ObjectMeta: metav1.ObjectMeta{Name: accountRole}, Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: all},
			{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"get"}},
		}},
	}
	for _, role := range roles {
		if _, err := client.RbacV1().ClusterRoles().Create(ctx, role, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("creating ClusterRole %s: %w", role.Name, err)
		}
	}
	if _, err := client.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: installation + "-controller"},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: installation + "-controller"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: home, Name: controller}}}, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("binding the controller: %w", err)
	}
	return nil
}

// config is the tests' installation, which lists repositories.
func config(repositories ...uuid.UUID) incluster.Config {
	return incluster.Config{Installation: installation, JobsPrefix: jobsPrefix, PodSecurity: "restricted", Home: home, Controller: controller,
		ImpersonationRole: impersonationRole, AccountRole: accountRole, Repositories: repositories}
}

// fixture is the throwaway API server: the cluster as the controller reaches it, an administrator's client, and an
// environment of a listed repository, in a namespace of the test's own.
type fixture struct {
	own   *incluster.Cluster
	admin kubernetes.Interface
	env   deliverer.Environment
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
	env := deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), Namespace: "website-" + uuid.NewString()[:8],
		ServiceAccount: "website"}
	own, err := incluster.New(asController, config(env.RepoID))
	if err != nil {
		t.Fatal(err)
	}
	client, err := kubernetes.NewForConfig(admin)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{own: own, admin: client, env: env}
}

// target is the cluster as env delivers into it.
func (f *fixture) target(t *testing.T, env deliverer.Environment) deliverer.Target {
	t.Helper()
	target, err := f.own.Target(env)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

// namespace is namespace name as the administrator reads it.
func (f *fixture) namespace(t *testing.T, name string) *corev1.Namespace {
	t.Helper()
	ns, err := f.admin.CoreV1().Namespaces().Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return ns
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

// TestLists takes only the repositories the operator listed, and refuses an environment that names no account.
func TestLists(t *testing.T) {
	t.Parallel()
	listed, unlisted := uuid.New(), uuid.New()
	own, err := incluster.New(&rest.Config{Host: "https://cluster.example"}, config(listed))
	if err != nil {
		t.Fatal(err)
	}
	if !own.Lists(listed) || own.Lists(unlisted) {
		t.Errorf("Lists() = %t, %t, want the listed repository alone", own.Lists(listed), own.Lists(unlisted))
	}
	if _, err := own.Target(deliverer.Environment{ID: uuid.New(), RepoID: listed, Namespace: "site"}); err == nil {
		t.Error("Target(an environment without an account) = nil, want an error")
	}
	bad := config(listed)
	bad.ImpersonationRole = ""
	if _, err := incluster.New(&rest.Config{Host: "https://cluster.example"}, bad); err == nil {
		t.Error("New(without the impersonation role) = nil, want an error")
	}
}

// TestPrepare makes an environment's namespace, labelled as the environment's and enforcing the installation's Pod
// Security level whatever the target's labels say, its account and the bindings that let the controller act as it,
// then delivers as the account: what the account role grants, and what the operator grants it on top, and nothing else.
func TestPrepare(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	env := f.env
	env.NamespaceLabels = map[string]string{"team": "web", "pod-security.kubernetes.io/enforce": "privileged", cluster.EnvironmentLabel: "another"}
	target := f.target(t, env)
	for range 2 {
		if err := target.Prepare(ctx, env); err != nil {
			t.Fatalf("Prepare() = %v", err)
		}
	}
	l := f.namespace(t, env.Namespace).Labels
	if l["team"] != "web" || l[cluster.EnvironmentLabel] != env.ID.String() || l[cluster.InstallationLabel] != installation ||
		l[cluster.OrganizationLabel] != env.OrgID.String() || l[cluster.ManagedByLabel] != "cobranch" ||
		l["pod-security.kubernetes.io/enforce"] != "restricted" || l["pod-security.kubernetes.io/enforce-version"] != "latest" {
		t.Errorf("the namespace's labels = %v, want the target's, then Cobranch's own and the installation's Pod Security level", l)
	}
	account, err := f.admin.CoreV1().ServiceAccounts(env.Namespace).Get(ctx, "website", metav1.GetOptions{})
	if err != nil || account.AutomountServiceAccountToken == nil || *account.AutomountServiceAccountToken {
		t.Errorf("the account = %+v, %v, want it made, mounting no token", account, err)
	}
	applied, err := target.Apply(ctx, env, []byte(configMaps("site")))
	if err != nil || !slices.Equal(names(applied), []string{"ConfigMap/site"}) {
		t.Fatalf("Apply() = %v, %v, want ConfigMap/site applied", names(applied), err)
	}
	service := "apiVersion: v1\nkind: Service\nmetadata:\n  name: site\nspec:\n  ports:\n    - port: 80\n"
	if applied, err := target.Apply(ctx, env, []byte(service)); !errors.Is(err, deliverer.ErrRefused) || len(applied) > 0 {
		t.Errorf("Apply(a Service) = %v, %v, want refused: the account role grants no Services", names(applied), err)
	}
	applied = f.applyGranted(t, target, env)
	if gone, remaining, err := target.Teardown(ctx, env, applied); err != nil || len(remaining) > 0 || !slices.Equal(names(gone), names(applied)) {
		t.Errorf("Teardown() = %v, %v, %v, want all of %v gone and nothing left", names(gone), names(remaining), err, names(applied))
	}
	// The test's API server runs no namespace controller, so the namespace stays as it is deleting.
	if gone, err := target.Release(ctx, env); gone || err != nil {
		t.Errorf("Release() = %t, %v, want the namespace deleting", gone, err)
	}
	if ns := f.namespace(t, env.Namespace); ns.DeletionTimestamp == nil {
		t.Error("the namespace isn't deleting, want it deleting with all it holds")
	}
}

// applyGranted applies a cluster-scoped kind as env's account through target: refused until the operator grants it of
// their own accord, then applied. It answers what it applied.
func (f *fixture) applyGranted(t *testing.T, target deliverer.Target, env deliverer.Environment) []deliverer.Object {
	t.Helper()
	ctx := context.Background()
	priorityClass := "apiVersion: scheduling.k8s.io/v1\nkind: PriorityClass\nmetadata:\n  name: " + env.Namespace + "\nvalue: 10\n"
	if applied, err := target.Apply(ctx, env, []byte(priorityClass)); !errors.Is(err, deliverer.ErrRefused) || len(applied) > 0 {
		t.Errorf("Apply(a PriorityClass) = %v, %v, want refused before the operator grants it", names(applied), err)
	}
	f.grantClusterWide(t, env, rbacv1.PolicyRule{APIGroups: []string{"scheduling.k8s.io"}, Resources: []string{"priorityclasses"}, Verbs: all})
	var applied []deliverer.Object
	var err error
	for range 50 { // the grant takes a moment to reach the API server's authorizer
		if applied, err = target.Apply(ctx, env, []byte(priorityClass)); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || !slices.Equal(names(applied), []string{"PriorityClass/" + env.Namespace}) {
		t.Errorf("Apply(a PriorityClass) = %v, %v, want it applied once the operator grants it", names(applied), err)
	}
	return applied
}

// grantClusterWide binds env's account cluster-wide to a ClusterRole of the given rules, as an operator would.
func (f *fixture) grantClusterWide(t *testing.T, env deliverer.Environment, rules ...rbacv1.PolicyRule) {
	t.Helper()
	ctx, name := context.Background(), env.Namespace+"-extra"
	if _, err := f.admin.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: name}, Rules: rules}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.admin.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: name},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: env.Namespace, Name: env.ServiceAccount}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// TestPrepareRefuses refuses a namespace named as a job namespace, another environment's, and one Cobranch didn't
// make, saying how to hand it over, and acts as the account in none of them.
func TestPrepareRefuses(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	jobs := f.env
	jobs.Namespace = jobsPrefix + uuid.NewString()
	if err := f.target(t, jobs).Prepare(ctx, jobs); !errors.Is(err, deliverer.ErrRefused) || !strings.Contains(err.Error(), "job namespaces") {
		t.Errorf("Prepare(a job namespace's name) = %v, want refused", err)
	}
	another := f.env
	another.Namespace = "another-" + uuid.NewString()[:8]
	f.create(t, another.Namespace, map[string]string{cluster.InstallationLabel: installation, cluster.EnvironmentLabel: uuid.NewString()})
	if err := f.target(t, another).Prepare(ctx, another); !errors.Is(err, deliverer.ErrRefused) || !strings.Contains(err.Error(), "another environment's") {
		t.Errorf("Prepare(another environment's namespace) = %v, want refused", err)
	}
	if gone, err := f.target(t, another).Release(ctx, another); !gone || err != nil {
		t.Errorf("Release(another environment's namespace) = %t, %v, want it left, counted gone", gone, err)
	}
	if ns := f.namespace(t, another.Namespace); ns.DeletionTimestamp != nil {
		t.Error("another environment's namespace is deleting, want it left alone")
	}
	accounts, err := f.admin.CoreV1().ServiceAccounts(another.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil || len(accounts.Items) != 0 {
		t.Errorf("another environment's namespace holds accounts %v, %v, want none made", accounts, err)
	}
}

// TestHandOver refuses a namespace that is there and that Cobranch didn't make, saying how to hand it over, and once
// the operator labels it, takes it over: it enforces the installation's Pod Security level there and binds the account
// that is there as it is.
func TestHandOver(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	env := f.env
	f.create(t, env.Namespace, map[string]string{"pod-security.kubernetes.io/enforce": "privileged"})
	before, err := f.admin.CoreV1().ServiceAccounts(env.Namespace).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: env.ServiceAccount}},
		metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	target := f.target(t, env)
	handOver := "label it cobranch.dev/installation=" + installation + " and cobranch.dev/environment=" + env.ID.String()
	if err := target.Prepare(ctx, env); !errors.Is(err, deliverer.ErrRefused) || !strings.Contains(err.Error(), handOver) {
		t.Errorf("Prepare(a namespace Cobranch didn't make) = %v, want refused, saying to %s", err, handOver)
	}
	if applied, err := target.Apply(ctx, env, []byte(configMaps("site"))); !errors.Is(err, deliverer.ErrRefused) || len(applied) > 0 {
		t.Errorf("Apply(into a namespace Cobranch didn't make) = %v, %v, want refused", names(applied), err)
	}
	if gone, err := target.Release(ctx, env); !gone || err != nil {
		t.Errorf("Release(a namespace Cobranch didn't make) = %t, %v, want it left, counted gone", gone, err)
	}
	f.label(t, env)
	if err := target.Prepare(ctx, env); err != nil {
		t.Fatalf("Prepare(a namespace handed over) = %v", err)
	}
	if l := f.namespace(t, env.Namespace).Labels; l["pod-security.kubernetes.io/enforce"] != "restricted" {
		t.Errorf("the namespace's labels = %v, want the installation's Pod Security level enforced", l)
	}
	after, err := f.admin.CoreV1().ServiceAccounts(env.Namespace).Get(ctx, env.ServiceAccount, metav1.GetOptions{})
	if err != nil || after.UID != before.UID {
		t.Errorf("the account = %+v, %v, want the one that was there, as it was", after, err)
	}
	if applied, err := target.Apply(ctx, env, []byte(configMaps("site"))); err != nil || len(applied) != 1 {
		t.Errorf("Apply() = %v, %v, want ConfigMap/site applied", names(applied), err)
	}
}

// TestReadyWithoutPrepare acts as the account in a namespace that is the environment's, but that no controller
// prepared since it started, such as one an operator handed over before an upgrade: it binds the account first.
func TestReadyWithoutPrepare(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	env := f.env
	f.create(t, env.Namespace, nil)
	if _, err := f.admin.CoreV1().ConfigMaps(env.Namespace).Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "site"}},
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.label(t, env)
	objects := []deliverer.Object{{Version: "v1", Kind: "ConfigMap", Namespace: env.Namespace, Name: "site"}}
	read, _, err := f.target(t, env).Health(ctx, objects)
	if err != nil || len(read) != 1 {
		t.Errorf("Health() = %v, %v, want the ConfigMap read as the account", read, err)
	}
}

// TestAccountChange binds the environment's new account once its file names another, and leaves the old one there.
func TestAccountChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	env := f.env
	if err := f.target(t, env).Prepare(ctx, env); err != nil {
		t.Fatal(err)
	}
	env.ServiceAccount = "deliverer"
	target := f.target(t, env)
	if err := target.Prepare(ctx, env); err != nil {
		t.Fatalf("Prepare(another account) = %v", err)
	}
	binding, err := f.admin.RbacV1().RoleBindings(env.Namespace).Get(ctx, installation+"-delivery", metav1.GetOptions{})
	if err != nil || len(binding.Subjects) != 1 || binding.Subjects[0].Name != "deliverer" {
		t.Errorf("the account's binding = %+v, %v, want it binding deliverer alone", binding, err)
	}
	if _, err := f.admin.CoreV1().ServiceAccounts(env.Namespace).Get(ctx, "website", metav1.GetOptions{}); err != nil {
		t.Errorf("the old account = %v, want it left there", err)
	}
	if applied, err := target.Apply(ctx, env, []byte(configMaps("site"))); err != nil || len(applied) != 1 {
		t.Errorf("Apply() as the new account = %v, %v, want ConfigMap/site applied", names(applied), err)
	}
}

// TestTeardownWithoutNamespace counts what a namespace that is gone held as gone with it, and CRDs as never deleted,
// and leaves what the environment applied elsewhere, saying why.
func TestTeardownWithoutNamespace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	env := f.env
	inside := deliverer.Object{Version: "v1", Kind: "ConfigMap", Namespace: env.Namespace, Name: "site"}
	crd := deliverer.Object{Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinition", Name: "sites.example.com"}
	elsewhere := deliverer.Object{Group: "scheduling.k8s.io", Version: "v1", Kind: "PriorityClass", Name: "site"}
	target := f.target(t, env)
	if gone, remaining, err := target.Teardown(ctx, env, []deliverer.Object{inside, crd}); err != nil || len(remaining) > 0 ||
		!slices.Equal(names(gone), []string{"ConfigMap/site"}) {
		t.Errorf("Teardown(what the namespace held) = %v, %v, %v, want ConfigMap/site gone and none left", names(gone), names(remaining), err)
	}
	gone, remaining, err := target.Teardown(ctx, env, []deliverer.Object{inside, crd, elsewhere})
	if err == nil || !slices.Equal(names(gone), []string{"ConfigMap/site"}) || !slices.Equal(names(remaining), []string{"PriorityClass/site"}) {
		t.Errorf("Teardown(with an object elsewhere) = %v, %v, %v, want ConfigMap/site gone and PriorityClass/site left, saying why",
			names(gone), names(remaining), err)
	}
}

// create makes namespace name with labels, as an operator would.
func (f *fixture) create(t *testing.T, name string, labels map[string]string) {
	t.Helper()
	if _, err := f.admin.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}},
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

// label hands env's namespace over to Cobranch, as an operator does.
func (f *fixture) label(t *testing.T, env deliverer.Environment) {
	t.Helper()
	patch := fmt.Sprintf(`{"metadata":{"labels":{%q:%q,%q:%q}}}`, cluster.InstallationLabel, installation, cluster.EnvironmentLabel, env.ID)
	if _, err := f.admin.CoreV1().Namespaces().Patch(context.Background(), env.Namespace, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
}
