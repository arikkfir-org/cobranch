package cluster

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
)

// Teardown deletes what refs, an environment's inventory, holds that is still env's, last applied first, and answers
// which of refs the cluster no longer holds, gone, and which remain env's in it: those finalizers still hold, or that
// it failed to delete. CRDs are never deleted, and are neither; nor is an object someone relabelled, or recreated
// since, which is no longer env's. A teardown is safe to repeat: an object already gone counts as deleted.
func (c *Cluster) Teardown(ctx context.Context, env Environment, refs []Ref) ([]Ref, []Ref, error) {
	ctx, span := tracer.Start(ctx, "cluster.Teardown", trace.WithAttributes(attribute.String("cobranch.environment.id", env.ID),
		attribute.Int("cobranch.delivery.objects", len(refs))))
	defer span.End()
	_, pruneErr := c.Prune(ctx, env, refs, nil)
	var gone, remaining []Ref
	var errs []error
	for _, r := range refs {
		if isCRD(r.gvk().GroupKind()) {
			continue
		}
		u, found, err := c.live(ctx, r)
		switch {
		case err != nil:
			errs, remaining = append(errs, err), append(remaining, r)
		case !found:
			gone = append(gone, r)
		case u.GetLabels()[EnvironmentLabel] == env.ID && string(u.GetUID()) == r.UID:
			remaining = append(remaining, r)
		}
	}
	// What it couldn't delete, or read, remains, and the error says why.
	if err := errors.Join(append(errs, pruneErr)...); err != nil {
		return gone, remaining, recordFailure(span, err)
	}
	return gone, remaining, nil
}

// Release deletes namespace name when it is owner's, as the namespaces Cobranch makes, or an operator hands over, are,
// and answers whether it is gone or was never owner's: one that is deleting, as its finalizers run, isn't gone yet.
func Release(ctx context.Context, namespaces corev1client.NamespaceInterface, name string, owner Owner) (bool, error) {
	ns, err := namespaces.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("reading namespace %s: %w", name, err)
	case owner.Refusal(name, ns.Labels) != "":
		return true, nil // someone else's: Cobranch didn't make it, or no longer owns it
	case ns.DeletionTimestamp != nil:
		return false, nil
	}
	uid := ns.UID
	err = namespaces.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	switch {
	case apierrors.IsNotFound(err):
		return true, nil
	case apierrors.IsConflict(err):
		return false, nil // replaced since it was read: look again
	case err != nil:
		return false, fmt.Errorf("deleting namespace %s: %w", name, err)
	}
	return false, nil
}
