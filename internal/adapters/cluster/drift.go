package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Drift lists how env's cluster differs from rendered, one difference an object, in the order an apply would apply
// them, and nothing when applying rendered would change nothing: an object the cluster lacks, and one whose apply
// would change it. It asks the cluster itself, with a dry run of the apply Apply makes, server-side and forcing
// conflicts, so a field someone else took, or one a hand edit changed, differs, and one the cluster defaulted doesn't.
// A render the cluster would now refuse differs too, saying why. It changes nothing.
func (c *Cluster) Drift(ctx context.Context, env Environment, renderedObjects []*unstructured.Unstructured) ([]string, error) {
	ctx, span := tracer.Start(ctx, "cluster.Drift", trace.WithAttributes(
		attribute.String("cobranch.environment.id", env.ID), attribute.Int("cobranch.delivery.objects", len(renderedObjects))))
	defer span.End()
	differences, err := c.drift(ctx, env, renderedObjects)
	if err != nil {
		return nil, recordFailure(span, err)
	}
	span.SetAttributes(attribute.Int("cobranch.environment.differences", len(differences)))
	return differences, nil
}

// drift is Drift without its span.
func (c *Cluster) drift(ctx context.Context, env Environment, renderedObjects []*unstructured.Unstructured) ([]string, error) {
	objs, err := c.checked(ctx, env, renderedObjects)
	if errors.Is(err, ErrRefused) {
		return []string{"the cluster would refuse the render: " + strings.TrimPrefix(err.Error(), ErrRefused.Error()+": ")}, nil
	}
	if err != nil {
		return nil, err
	}
	order(objs)
	var differences []string
	for _, o := range objs {
		difference, err := c.difference(ctx, o)
		if err != nil {
			return nil, err
		}
		if difference != "" {
			differences = append(differences, difference)
		}
	}
	return differences, nil
}

// difference is how the cluster differs from o, or empty when applying o would change nothing.
func (c *Cluster) difference(ctx context.Context, o object) (string, error) {
	if o.pending {
		return o.String() + " is missing", nil
	}
	client := c.client(o.resource, o.namespaced, o.u.GetNamespace())
	live, err := client.Get(ctx, o.u.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return o.String() + " is missing", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", o, err)
	}
	appliedObject, err := client.Apply(ctx, o.u.GetName(), o.u, metav1.ApplyOptions{FieldManager: FieldManager, Force: true,
		DryRun: []string{metav1.DryRunAll}})
	switch {
	case apierrors.IsNotFound(err):
		// Deleted since it was read.
		return o.String() + " is missing", nil
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsForbidden(err):
		return o.String() + " would be refused: " + err.Error(), nil
	case err != nil:
		return "", fmt.Errorf("applying %s as a dry run: %w", o, err)
	}
	if apiequality.Semantic.DeepEqual(compared(live), compared(appliedObject)) {
		return "", nil
	}
	return o.String() + " differs", nil
}

// compared is what of u an apply that changes nothing leaves as it was: u without its status, which the cluster
// writes, and without what counts or records its writes (its resource version, generation and managed fields).
func compared(u *unstructured.Unstructured) map[string]any {
	out := u.DeepCopy()
	unstructured.RemoveNestedField(out.Object, "status")
	unstructured.RemoveNestedField(out.Object, "metadata", "resourceVersion")
	unstructured.RemoveNestedField(out.Object, "metadata", "generation")
	unstructured.RemoveNestedField(out.Object, "metadata", "managedFields")
	return out.Object
}
