package incluster

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	rbacv1ac "k8s.io/client-go/applyconfigurations/rbac/v1"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/adapters/jobcluster"
	"cobranch.dev/internal/services/deliverer"
)

// The labels of the Pod Security level a namespace enforces, which the installation sets on every environment's
// namespace in place of any its target's labels say.
const (
	podSecurityEnforce        = "pod-security.kubernetes.io/enforce"
	podSecurityEnforceVersion = "pod-security.kubernetes.io/enforce-version"
)

// prepare makes env's namespace when it is missing, or checks that the one there is env's, then makes env's account
// and binds it and the controller there, so that the controller may act as the account. It refuses a namespace named
// as a job namespace, and one that Cobranch didn't make for env and nobody handed over to it.
func (c *Cluster) prepare(ctx context.Context, env deliverer.Environment) (err error) {
	ctx, span := tracer.Start(ctx, "incluster.Cluster.prepare", envAttrs(env))
	defer span.End()
	defer func() { record(span, err) }()
	if strings.HasPrefix(env.Namespace, c.cfg.JobsPrefix) {
		return fmt.Errorf("%w: namespace %s is named as this installation's job namespaces are", deliverer.ErrRefused, env.Namespace)
	}
	namespaces := c.client.CoreV1().Namespaces()
	ns, err := namespaces.Get(ctx, env.Namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		ns, err = namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: env.Namespace, Labels: c.labels(env)}},
			metav1.CreateOptions{FieldManager: cluster.FieldManager})
		if apierrors.IsAlreadyExists(err) {
			ns, err = namespaces.Get(ctx, env.Namespace, metav1.GetOptions{})
		}
	}
	if err != nil {
		return fmt.Errorf("making namespace %s: %w", env.Namespace, err)
	}
	if refusal := c.owner(env).Refusal(env.Namespace, ns.Labels); refusal != "" {
		return fmt.Errorf("%w: %s", deliverer.ErrRefused, refusal)
	}
	if ns.DeletionTimestamp != nil {
		return fmt.Errorf("namespace %s is still being deleted", env.Namespace)
	}
	if err := c.enforce(ctx, ns); err != nil {
		return err
	}
	return c.grant(ctx, env)
}

// ready makes sure the controller may act as env's account in env's namespace, once since it started, and reports
// whether the namespace is there: it binds them where Cobranch owns the namespace, and refuses one it doesn't. A
// namespace that is missing, or deleting, binds nothing: whatever was in it is gone, or going.
func (c *Cluster) ready(ctx context.Context, env deliverer.Environment) (bool, error) {
	if c.isBound(env) {
		return true, nil
	}
	ns, err := c.client.CoreV1().Namespaces().Get(ctx, env.Namespace, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("reading namespace %s: %w", env.Namespace, err)
	case strings.HasPrefix(env.Namespace, c.cfg.JobsPrefix):
		return false, fmt.Errorf("%w: namespace %s is named as this installation's job namespaces are", deliverer.ErrRefused, env.Namespace)
	}
	if refusal := c.owner(env).Refusal(env.Namespace, ns.Labels); refusal != "" {
		return false, fmt.Errorf("%w: %s", deliverer.ErrRefused, refusal)
	}
	if ns.DeletionTimestamp != nil {
		return true, nil
	}
	return true, c.grant(ctx, env)
}

// release deletes env's namespace, and all it holds, if Cobranch made it for env or an operator handed it over, and
// answers whether it is gone, or was never env's.
func (c *Cluster) release(ctx context.Context, env deliverer.Environment) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "incluster.Cluster.release", envAttrs(env))
	defer span.End()
	defer func() { record(span, err) }()
	if strings.HasPrefix(env.Namespace, c.cfg.JobsPrefix) {
		return true, nil // never env's
	}
	gone, err := cluster.Release(ctx, c.client.CoreV1().Namespaces(), env.Namespace, c.owner(env))
	if err != nil {
		return false, fmt.Errorf("releasing namespace %s: %w", env.Namespace, err)
	}
	if gone {
		c.forget(env)
	}
	return gone, nil
}

// owner is env as the labels of its namespace name it: this installation's environment.
func (c *Cluster) owner(env deliverer.Environment) cluster.Owner {
	return cluster.Owner{Installation: c.cfg.Installation, Environment: env.ID.String()}
}

// labels are the labels of the namespace prepare makes for env: its target's, then Cobranch's own, which say whose it
// is and which Pod Security level it enforces, and which no target's replace.
func (c *Cluster) labels(env deliverer.Environment) map[string]string {
	labels := maps.Clone(env.NamespaceLabels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, map[string]string{cluster.ManagedByLabel: "cobranch", cluster.InstallationLabel: c.cfg.Installation,
		cluster.OrganizationLabel: env.OrgID.String(), cluster.EnvironmentLabel: env.ID.String(),
		podSecurityEnforce: c.cfg.PodSecurity, podSecurityEnforceVersion: "latest"})
	return labels
}

// enforce has namespace ns enforce the installation's Pod Security level, as a namespace an operator handed over may
// not yet.
func (c *Cluster) enforce(ctx context.Context, ns *corev1.Namespace) error {
	if ns.Labels[podSecurityEnforce] == c.cfg.PodSecurity && ns.Labels[podSecurityEnforceVersion] == "latest" {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]string{
		podSecurityEnforce: c.cfg.PodSecurity, podSecurityEnforceVersion: "latest"}}})
	if err != nil {
		return fmt.Errorf("writing namespace %s's Pod Security labels: %w", ns.Name, err)
	}
	if _, err := c.client.CoreV1().Namespaces().Patch(ctx, ns.Name, types.MergePatchType, patch,
		metav1.PatchOptions{FieldManager: cluster.FieldManager}); err != nil {
		return fmt.Errorf("enforcing Pod Security level %s in namespace %s: %w", c.cfg.PodSecurity, ns.Name, err)
	}
	return nil
}

// grant makes env's account in env's namespace, unless it is there, which it then takes as it is, and binds the
// account to the account role and the controller to the impersonation role there, then waits until the controller
// may act as the account.
func (c *Cluster) grant(ctx context.Context, env deliverer.Environment) error {
	ns, name := env.Namespace, env.ServiceAccount
	accounts := c.client.CoreV1().ServiceAccounts(ns)
	_, err := accounts.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		automount := false
		_, err = accounts.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
			cluster.ManagedByLabel: "cobranch", cluster.InstallationLabel: c.cfg.Installation, cluster.EnvironmentLabel: env.ID.String()}},
			AutomountServiceAccountToken: &automount}, metav1.CreateOptions{FieldManager: cluster.FieldManager})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
	}
	if err != nil {
		return fmt.Errorf("making ServiceAccount %s/%s: %w", ns, name, err)
	}
	apply := metav1.ApplyOptions{FieldManager: cluster.FieldManager, Force: true}
	bindings := c.client.RbacV1().RoleBindings(ns)
	if _, err := bindings.Apply(ctx, c.binding(ns, c.cfg.Installation+"-delivery", c.cfg.AccountRole, ns, name), apply); err != nil {
		return fmt.Errorf("binding ServiceAccount %s/%s to ClusterRole %s: %w", ns, name, c.cfg.AccountRole, err)
	}
	if _, err := bindings.Apply(ctx, c.binding(ns, c.cfg.Installation+"-impersonation", c.cfg.ImpersonationRole, c.cfg.Home, c.cfg.Controller), apply); err != nil {
		return fmt.Errorf("letting the controller act as the ServiceAccounts of namespace %s: %w", ns, err)
	}
	a, err := c.account(ns, name)
	if err != nil {
		return err
	}
	// The bindings take a moment to reach the API server's authorizer: until they do, acting as the account is forbidden.
	err = jobcluster.UntilBound(ctx, c.now, func() error {
		_, err := a.client.CoreV1().ServiceAccounts(ns).Get(ctx, name, metav1.GetOptions{})
		return err //nolint:wrapcheck // wrapped below, once retries are over
	})
	if err != nil {
		return fmt.Errorf("acting as ServiceAccount %s/%s: %w", ns, name, err)
	}
	c.remember(env)
	return nil
}

// binding binds ServiceAccount account of namespace accountNamespace to ClusterRole role in namespace ns, as name.
func (c *Cluster) binding(ns, name, role, accountNamespace, account string) *rbacv1ac.RoleBindingApplyConfiguration {
	return rbacv1ac.RoleBinding(name, ns).
		WithLabels(map[string]string{cluster.ManagedByLabel: "cobranch", cluster.InstallationLabel: c.cfg.Installation}).
		WithRoleRef(rbacv1ac.RoleRef().WithAPIGroup("rbac.authorization.k8s.io").WithKind("ClusterRole").WithName(role)).
		WithSubjects(rbacv1ac.Subject().WithKind("ServiceAccount").WithNamespace(accountNamespace).WithName(account))
}

// isBound is whether the controller bound env's account in env's namespace since it started.
func (c *Cluster) isBound(env deliverer.Environment) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bound[env.Namespace+"/"+env.ServiceAccount]
}

// remember notes that the controller bound env's account in env's namespace.
func (c *Cluster) remember(env deliverer.Environment) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bound) >= kept {
		clear(c.bound)
	}
	c.bound[env.Namespace+"/"+env.ServiceAccount] = true
}

// forget drops what the controller noted of env's namespace, which is gone.
func (c *Cluster) forget(env deliverer.Environment) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.bound {
		if strings.HasPrefix(key, env.Namespace+"/") {
			delete(c.bound, key)
		}
	}
}

// record marks span failed with err, if any.
func record(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
}

// envAttrs are the attributes of a span about env.
func envAttrs(env deliverer.Environment) trace.SpanStartOption {
	return trace.WithAttributes(attribute.String("cobranch.environment.id", env.ID.String()),
		attribute.String("cobranch.org.id", env.OrgID.String()), attribute.String("k8s.namespace.name", env.Namespace),
		attribute.String("k8s.serviceaccount.name", env.ServiceAccount))
}
