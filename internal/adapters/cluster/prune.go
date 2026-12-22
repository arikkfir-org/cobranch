package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Prune deletes what previous holds and current doesn't, last applied first, when it still carries env's label and the
// UID previous recorded: the objects a render stopped holding. A teardown prunes with no current inventory. It never deletes a CRD, which would
// delete every object of its kind in the cluster, nor an object that something recreated since it applied it, and an
// object already gone counts as deleted, so a prune is safe to repeat. It carries on past an object it fails to
// delete, and returns every failure, with the objects it deleted or found gone.
func (c *Cluster) Prune(ctx context.Context, env Environment, previous, current []Ref) ([]Ref, error) {
	ctx, span := tracer.Start(ctx, "cluster.Prune", trace.WithAttributes(attribute.String("cobranch.environment.id", env.ID),
		attribute.Int("cobranch.delivery.previous", len(previous)), attribute.Int("cobranch.delivery.current", len(current))))
	defer span.End()
	keep := map[string]bool{}
	for _, r := range current {
		keep[r.key()] = true
	}
	var (
		pruned []Ref
		errs   []error
	)
	for _, r := range slices.Backward(previous) {
		if keep[r.key()] || isCRD(r.gvk().GroupKind()) {
			continue
		}
		gone, err := c.prune(ctx, env, r)
		if err != nil {
			errs = append(errs, err)
		} else if gone {
			pruned = append(pruned, r)
		}
	}
	slices.Reverse(pruned)
	if err := errors.Join(errs...); err != nil {
		return pruned, recordFailure(span, fmt.Errorf("pruning %d of %d objects: %w", len(errs), len(previous), err))
	}
	return pruned, nil
}

// prune deletes r, if it is still there, still env's and still the object r recorded, and answers whether it is gone.
func (c *Cluster) prune(ctx context.Context, env Environment, r Ref) (bool, error) {
	m, err := c.mapping(r)
	if meta.IsNoMatchError(err) {
		return true, nil // the cluster no longer serves its kind, so it is gone
	} else if err != nil {
		return false, err
	}
	client := c.client(m.Resource, m.Scope.Name() == meta.RESTScopeNameNamespace, r.Namespace)
	existing, err := client.Get(ctx, r.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("reading %s: %w", r, err)
	}
	if existing.GetLabels()[EnvironmentLabel] != env.ID || string(existing.GetUID()) != r.UID {
		return false, nil // someone else's now, or recreated since it was applied
	}
	uid := types.UID(r.UID)
	background := metav1.DeletePropagationBackground
	err = client.Delete(ctx, r.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid},
		PropagationPolicy: &background})
	switch {
	case apierrors.IsNotFound(err):
		return true, nil
	case apierrors.IsConflict(err): // replaced since it was read
		return false, nil
	case err != nil:
		return false, fmt.Errorf("deleting %s: %w", r, err)
	}
	return true, nil
}

// mapping is r's kind's resource and scope, at r's version, or at the version the cluster prefers once it no longer
// serves that one.
func (c *Cluster) mapping(r Ref) (*meta.RESTMapping, error) {
	m, err := c.mapper.RESTMapping(r.gvk().GroupKind(), r.Version)
	if meta.IsNoMatchError(err) {
		m, err = c.mapper.RESTMapping(r.gvk().GroupKind())
	}
	if err != nil {
		return nil, fmt.Errorf("looking up %s's kind: %w", r, err)
	}
	return m, nil
}
