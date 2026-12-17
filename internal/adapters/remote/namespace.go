package remote

import (
	"context"
	"fmt"
	"maps"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/services/deliverer"
)

// Prepare makes env's namespace when it is missing, labelled as the installation's and the environment's and with its
// target's labels, or uses the one that is there when Cobranch made it for env, or an operator handed it over, as its
// labels say, refusing any other (deliverer.Target). An identity that may not make a missing namespace, or read one
// that is there, fails the delivery, saying so.
func (t *Target) Prepare(ctx context.Context, env deliverer.Environment) (err error) {
	ctx, span := tracer.Start(ctx, "remote.Target.Prepare", envAttrs(env))
	defer span.End()
	defer func() { record(span, err) }()
	namespaces := t.client.CoreV1().Namespaces()
	existing, err := namespaces.Get(ctx, env.Namespace, metav1.GetOptions{})
	switch {
	case err == nil:
		if refusal := t.owner(env).Refusal(env.Namespace, existing.Labels); refusal != "" {
			return fmt.Errorf("%w: %s", deliverer.ErrRefused, refusal)
		}
		return nil
	case !apierrors.IsNotFound(err) && !apierrors.IsForbidden(err):
		return fmt.Errorf("reading namespace %s: %w", env.Namespace, err)
	}
	unreadable := apierrors.IsForbidden(err)
	// Missing, or the identity may not read namespaces: making it tells which.
	_, err = namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: env.Namespace, Labels: t.labels(env)}},
		metav1.CreateOptions{FieldManager: cluster.FieldManager})
	switch {
	case err == nil:
		return nil
	case apierrors.IsAlreadyExists(err):
		return fmt.Errorf("%w: namespace %s is there, and the delivery's credentials may not read it to tell whether Cobranch made it",
			deliverer.ErrRefused, env.Namespace)
	case apierrors.IsForbidden(err) && unreadable:
		return fmt.Errorf("%w: the delivery's credentials may neither read namespace %s nor make it", deliverer.ErrRefused, env.Namespace)
	case apierrors.IsForbidden(err):
		return fmt.Errorf("%w: namespace %s is missing, and the delivery's credentials may not make it", deliverer.ErrRefused, env.Namespace)
	}
	return fmt.Errorf("creating namespace %s: %w", env.Namespace, err)
}

// owner is env as the labels of its namespace name it: this installation's environment.
func (t *Target) owner(env deliverer.Environment) cluster.Owner {
	return cluster.Owner{Installation: t.installation, Environment: env.ID.String()}
}

// labels are the labels of the namespace Prepare makes for env: its target's, then Cobranch's own, which say whose it
// is and which no target's replace.
func (t *Target) labels(env deliverer.Environment) map[string]string {
	labels := maps.Clone(env.NamespaceLabels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, map[string]string{cluster.ManagedByLabel: "cobranch", cluster.InstallationLabel: t.installation,
		cluster.OrganizationLabel: env.OrgID.String(), cluster.EnvironmentLabel: env.ID.String()})
	return labels
}

// Release deletes env's namespace if Cobranch made it for env, or an operator handed it over, and answers whether it
// is gone, or was never env's (deliverer.Target).
func (t *Target) Release(ctx context.Context, env deliverer.Environment) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "remote.Target.Release", envAttrs(env))
	defer span.End()
	defer func() { record(span, err) }()
	gone, err := cluster.Release(ctx, t.client.CoreV1().Namespaces(), env.Namespace, t.owner(env))
	if err != nil {
		return false, fmt.Errorf("releasing namespace %s: %w", env.Namespace, err)
	}
	return gone, nil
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
		attribute.String("cobranch.org.id", env.OrgID.String()), attribute.String("k8s.namespace.name", env.Namespace))
}
