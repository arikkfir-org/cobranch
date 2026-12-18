package cluster

import (
	"context"
	"fmt"
	"slices"
	"strings"

	releaseutil "helm.sh/helm/v4/pkg/release/v1/util"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"cobranch.dev/internal/services/delivery"
)

// object is one rendered object on its way to the cluster, with its kind's resource and scope, from the cluster's
// discovery or from a CRD of the same render, which the cluster serves only once that CRD is applied.
type object struct {
	u          *unstructured.Unstructured
	resource   schema.GroupVersionResource
	namespaced bool
	// pending is a kind only a CRD of the render defines: nothing of it can exist yet.
	pending bool
	// adopts is whether its root adopts: it may exist already without being any environment's. adopted is whether it
	// does, so that applying it makes it the environment's.
	adopts, adopted bool
	// live is the object as the cluster held it when ownership read it. It is nil when ownership didn't read it, or
	// found nothing. missing is whether ownership found nothing.
	live    *unstructured.Unstructured
	missing bool
}

// String names the object for messages.
func (o object) String() string {
	return named(o.u.GetKind(), o.u.GetName(), o.u.GetNamespace())
}

// isCRD reports whether gk is CustomResourceDefinition's.
func isCRD(gk schema.GroupKind) bool {
	return gk == schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}
}

// crdKinds are the kinds the render's CRDs serve, by group, version and kind, with their resources and scopes.
func crdKinds(renderedObjects []*unstructured.Unstructured) map[schema.GroupVersionKind]object {
	out := map[schema.GroupVersionKind]object{}
	for _, u := range renderedObjects {
		if !isCRD(u.GroupVersionKind().GroupKind()) {
			continue
		}
		group, kind, plural := text(u.Object, "spec", "group"), text(u.Object, "spec", "names", "kind"), text(u.Object, "spec", "names", "plural")
		namespaced := text(u.Object, "spec", "scope") == "Namespaced"
		versions, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions") // none defines no kind
		for _, v := range versions {
			version, _ := v.(map[string]any) // a version that isn't a mapping names nothing
			name := text(version, "name")
			if served, _, _ := unstructured.NestedBool(version, "served"); name == "" || !served { // missing is false
				continue
			}
			out[schema.GroupVersionKind{Group: group, Version: name, Kind: kind}] = object{
				resource: schema.GroupVersionResource{Group: group, Version: name, Resource: plural}, namespaced: namespaced, pending: true}
		}
	}
	return out
}

// text is the string at fields under o, or "" where there is none.
func text(o map[string]any, fields ...string) string {
	s, _, _ := unstructured.NestedString(o, fields...) // missing, or not a string, is ""
	return s
}

// resolve finds each rendered object's resource and scope, refusing one whose kind neither the cluster nor a CRD of
// the render defines.
func (c *Cluster) resolve(renderedObjects []*unstructured.Unstructured) ([]object, []string, error) {
	defined := crdKinds(renderedObjects)
	objs := make([]object, 0, len(renderedObjects))
	var refusals []string
	for _, u := range renderedObjects {
		gvk := u.GroupVersionKind()
		m, err := c.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		switch {
		case err == nil:
			objs = append(objs, object{u: u, resource: m.Resource, namespaced: m.Scope.Name() == meta.RESTScopeNameNamespace})
		case meta.IsNoMatchError(err):
			o, ok := defined[gvk]
			if !ok {
				refusals = append(refusals, fmt.Sprintf("%s: the cluster serves no %s", object{u: u}, gvk.GroupVersion().WithKind(gvk.Kind)))
				continue
			}
			o.u = u
			objs = append(objs, o)
		default:
			return nil, nil, fmt.Errorf("looking up %s's kind: %w", object{u: u}, err)
		}
	}
	return objs, refusals, nil
}

// check makes the rendered objects env's, and returns them: a namespaced object without a namespace takes env's, and
// every object gets env's label. It refuses only an object rendered twice, naming it: what a render may hold, and where,
// is for the cluster's RBAC to say of the delivery's credentials. It takes the render's mark of a root that adopts off
// each object, which the cluster never sees.
func check(env Environment, objs []object) ([]object, []string) {
	var refusals []string
	acceptedObjects := make([]object, 0, len(objs))
	seen := map[string]bool{}
	for _, o := range objs {
		if o.namespaced && o.u.GetNamespace() == "" {
			o.u.SetNamespace(env.Namespace)
		}
		if !o.namespaced {
			o.u.SetNamespace("")
		}
		key := refOf(o.u).key()
		if seen[key] {
			refusals = append(refusals, o.String()+": rendered twice")
			continue
		}
		seen[key] = true
		labels := o.u.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[EnvironmentLabel] = env.ID
		o.u.SetLabels(labels)
		o.adopts = unmarked(o.u)
		acceptedObjects = append(acceptedObjects, o)
	}
	return acceptedObjects, refusals
}

// permitted asks the cluster whether the delivery's credentials may apply each of objs, with a dry run of its apply,
// and names each object they may not: the cluster's RBAC is what bounds a delivery, and asking first keeps a render
// with one such object from applying the others. It skips an object whose kind or namespace only the render makes,
// which the cluster can't answer for yet.
func (c *Cluster) permitted(ctx context.Context, objs []object) []string {
	var refusals []string
	for _, o := range objs {
		if o.pending {
			continue
		}
		_, err := c.client(o.resource, o.namespaced, o.u.GetNamespace()).Apply(ctx, o.u.GetName(), o.u,
			metav1.ApplyOptions{FieldManager: FieldManager, Force: true, DryRun: []string{metav1.DryRunAll}})
		if apierrors.IsForbidden(err) {
			refusals = append(refusals, o.String()+": the delivery's credentials may not apply it: "+err.Error())
		}
		// Anything else, the apply itself reports: an object that is invalid, or whose namespace isn't there yet.
	}
	return refusals
}

// unmarked takes delivery.AdoptAnnotation off u, and reports whether it said its root adopts.
func unmarked(u *unstructured.Unstructured) bool {
	annotations := u.GetAnnotations()
	mark, marked := annotations[delivery.AdoptAnnotation]
	if !marked {
		return false
	}
	delete(annotations, delivery.AdoptAnnotation)
	if len(annotations) == 0 {
		annotations = nil
	}
	u.SetAnnotations(annotations)
	return mark == "true"
}

// ownership refuses each object that already exists in the cluster and isn't env's: another environment's, always, and
// one no environment owns, unless its root adopts. It marks the objects it lets a root adopt. It keeps what it read of
// each object, so a look compares with it instead of reading the object again.
func (c *Cluster) ownership(ctx context.Context, env Environment, objs []object) ([]string, error) {
	var refusals []string
	for i, o := range objs {
		if o.pending {
			continue
		}
		existing, err := c.client(o.resource, o.namespaced, o.u.GetNamespace()).Get(ctx, o.u.GetName(), metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			objs[i].missing = true
			continue
		case apierrors.IsForbidden(err):
			refusals = append(refusals, o.String()+": the delivery's credentials may not read it")
			continue
		case err != nil:
			return nil, fmt.Errorf("reading %s: %w", o, err)
		}
		objs[i].live = existing
		switch owner := existing.GetLabels()[EnvironmentLabel]; owner {
		case env.ID:
		case "":
			if o.adopts {
				objs[i].adopted = true
				continue
			}
			refusals = append(refusals, o.String()+": it already exists, and Cobranch didn't create it: a root that sets adopt takes it")
		default:
			refusals = append(refusals, o.String()+": it belongs to another environment, "+owner)
		}
	}
	return refusals, nil
}

// client is the dynamic client of resource, in namespace when it is namespaced.
func (c *Cluster) client(resource schema.GroupVersionResource, namespaced bool, namespace string) dynamic.ResourceInterface {
	if namespaced {
		return c.dynamic.Resource(resource).Namespace(namespace)
	}
	return c.dynamic.Resource(resource)
}

// order sorts objs as they apply: CRDs first, then by kind in Helm's install order, then kinds it doesn't name, by
// name; objects of one kind keep the render's order.
func order(objs []object) {
	rank := func(o object) int {
		gvk := o.u.GroupVersionKind()
		if isCRD(gvk.GroupKind()) {
			return -1
		}
		if i := slices.Index(releaseutil.InstallOrder, gvk.Kind); i >= 0 {
			return i
		}
		return len(releaseutil.InstallOrder)
	}
	slices.SortStableFunc(objs, func(a, b object) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		if rank(a) == len(releaseutil.InstallOrder) {
			return strings.Compare(a.u.GetKind(), b.u.GetKind())
		}
		return 0
	})
}
