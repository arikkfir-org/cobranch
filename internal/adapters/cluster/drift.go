package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
		difference, err := c.difference(ctx, o, FieldManager)
		if err != nil {
			return nil, err
		}
		if difference != "" {
			differences = append(differences, difference)
		}
	}
	return differences, nil
}

// difference is how the cluster differs from o, or empty when applying o as field manager manager would change
// nothing. It compares with the object as ownership read it, where it did, so a look reads each object once. The object
// may have changed since that read. Then the dry run answers with a newer resource version, and the look reads the
// object again and compares with that read.
func (c *Cluster) difference(ctx context.Context, o object, manager string) (string, error) {
	if o.pending {
		return o.String() + " is missing", nil
	}
	if o.live != nil {
		difference, current, err := c.compare(ctx, o, o.live, manager)
		if err != nil || current {
			return difference, err
		}
	}
	live, err := c.client(o.resource, o.namespaced, o.u.GetNamespace()).Get(ctx, o.u.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return o.String() + " is missing", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", o, err)
	}
	difference, _, err := c.compare(ctx, o, live, manager)
	return difference, err
}

// compare is how the cluster differs from o, given live, the object as the cluster held it, or empty when applying o
// as field manager manager would change nothing. It asks the cluster for a dry run of the apply, and compares its
// result with live. It also reports whether live was still current at the dry run. The dry run answers with the
// resource version of the object it applied to, so a different version means the object changed after live was read.
func (c *Cluster) compare(ctx context.Context, o object, live *unstructured.Unstructured, manager string) (string, bool, error) {
	appliedObject, err := c.client(o.resource, o.namespaced, o.u.GetNamespace()).Apply(ctx, o.u.GetName(), o.u,
		metav1.ApplyOptions{FieldManager: manager, Force: true, DryRun: []string{metav1.DryRunAll}})
	switch {
	case apierrors.IsNotFound(err):
		// Deleted since it was read.
		return o.String() + " is missing", true, nil
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsForbidden(err):
		return o.String() + " would be refused: " + err.Error(), true, nil
	case err != nil:
		return "", false, fmt.Errorf("applying %s as a dry run: %w", o, err)
	}
	current := appliedObject.GetResourceVersion() == live.GetResourceVersion()
	if o.adopted {
		return o.String() + " would be adopted" + adoptionChanges(compared(live), compared(appliedObject)), current, nil
	}
	if apiequality.Semantic.DeepEqual(compared(live), compared(appliedObject)) {
		return "", current, nil
	}
	return o.String() + " differs", current, nil
}

// maxChangedPaths is the most fields an adoption's difference names.
const maxChangedPaths = 8

// adoptionChanges says what adopting an object changes of it beside making it the environment's: the fields that
// differ between live, as it is, and applied, as the apply would leave it, for a person to read before they let a
// delivery take what another tool applied.
func adoptionChanges(live, applied map[string]any) string {
	paths := changedPaths("", live, applied)
	paths = slices.DeleteFunc(paths, func(p string) bool { return p == "metadata.labels."+EnvironmentLabel })
	if len(paths) == 0 {
		return ", unchanged otherwise"
	}
	slices.Sort(paths)
	more := ""
	if len(paths) > maxChangedPaths {
		more = fmt.Sprintf(" and %d more", len(paths)-maxChangedPaths)
		paths = paths[:maxChangedPaths]
	}
	return ", changing " + strings.Join(paths, ", ") + more
}

// changedPaths are the fields under prefix that differ between a and b, each named by its path: it descends into
// mappings, and names a list or a value that differs whole.
func changedPaths(prefix string, a, b map[string]any) []string {
	var paths []string
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	for k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		am, aIsMap := a[k].(map[string]any)
		bm, bIsMap := b[k].(map[string]any)
		// A mapping only one side holds differs by its fields, as it would from an empty one.
		if a[k] == nil && bIsMap {
			am, aIsMap = map[string]any{}, true
		}
		if b[k] == nil && aIsMap {
			bm, bIsMap = map[string]any{}, true
		}
		switch {
		case aIsMap && bIsMap:
			paths = append(paths, changedPaths(path, am, bm)...)
		case !apiequality.Semantic.DeepEqual(a[k], b[k]):
			paths = append(paths, path)
		}
	}
	return paths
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
