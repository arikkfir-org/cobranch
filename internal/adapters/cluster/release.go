package cluster

import (
	"bytes"
	"cobranch.dev/internal/services/code"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// HelmFieldManager is the field manager Helm server-side applies a release's objects as, which a Helm root's pod
// sets: Helm's own, so that a person's `helm` conflicts with nothing Cobranch's Helm wrote.
const HelmFieldManager = "helm"

// The labels a Helm root's pod sets on each revision of its release, beside Helm's own: the digests of the chart and
// of the merged values the revision was made with, which the controller compares with what it recorded without
// rendering the chart.
const (
	ChartDigestLabel  = "cobranch.dev/chart-digest"
	ValuesDigestLabel = "cobranch.dev/values-digest"
)

// helmDeployed is the status of a release's revision that Helm deployed and nothing superseded.
const helmDeployed = "deployed"

// The labels and annotations Helm writes on every object of a release, beside the release's manifest.
const (
	helmManagedByValue      = "Helm"
	helmReleaseNameKey      = "meta.helm.sh/release-name"
	helmReleaseNamespaceKey = "meta.helm.sh/release-namespace"
)

// secrets is Secret's resource, in which Helm keeps a release's revisions.
var secrets = schema.GroupVersionResource{Version: "v1", Resource: "secrets"}

// HelmRelease is the newest revision of a Helm release, as Helm keeps it in a Secret of the release's namespace: its
// number, its status, the labels it carries beside Helm's own, and its manifest, the objects it holds but its hooks.
type HelmRelease struct {
	Revision int
	Status   string
	Labels   map[string]string
	Manifest string
}

// helmSystemLabels are the labels Helm writes on a revision's Secret for itself.
var helmSystemLabels = []string{"name", "owner", "status", "version", "createdAt", "modifiedAt"}

// ReadHelmRelease reads the newest revision of release name in namespace, or false when Helm keeps none there.
func (c *Cluster) ReadHelmRelease(ctx context.Context, namespace, name string) (HelmRelease, bool, error) {
	ctx, span := tracer.Start(ctx, "cluster.ReadHelmRelease", trace.WithAttributes(
		attribute.String("cobranch.release.namespace", namespace), attribute.String("cobranch.release.name", name)))
	defer span.End()
	list, err := c.dynamic.Resource(secrets).Namespace(namespace).List(ctx, metav1.ListOptions{LabelSelector: "owner=helm,name=" + name})
	if apierrors.IsNotFound(err) {
		return HelmRelease{}, false, nil
	}
	if err != nil {
		return HelmRelease{}, false, recordFailure(span, fmt.Errorf("listing release %s's revisions in namespace %s: %w", name, namespace, err))
	}
	var newest *unstructured.Unstructured
	newestRevision := 0
	for i := range list.Items {
		revision, err := strconv.Atoi(list.Items[i].GetLabels()["version"])
		if err == nil && revision > newestRevision {
			newest, newestRevision = &list.Items[i], revision
		}
	}
	if newest == nil {
		return HelmRelease{}, false, nil
	}
	r, err := decodeRelease(newest)
	if err != nil {
		return HelmRelease{}, false, recordFailure(span, fmt.Errorf("reading release %s's revision %d in namespace %s: %w", name, newestRevision, namespace, err))
	}
	r.Revision = newestRevision
	return r, true, nil
}

// decodeRelease reads a revision's Secret as Helm writes it: its labels, and its data's release, the revision as
// JSON, gzipped and encoded in base64 once more than the Secret's own.
func decodeRelease(secret *unstructured.Unstructured) (HelmRelease, error) {
	encoded, _, _ := unstructured.NestedString(secret.Object, "data", "release") // none decodes to nothing, which fails below
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil {
		data, err = base64.StdEncoding.DecodeString(string(data))
	}
	if err != nil {
		return HelmRelease{}, fmt.Errorf("decoding its data: %w", err)
	}
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return HelmRelease{}, fmt.Errorf("decompressing its data: %w", err)
		}
		if data, err = io.ReadAll(r); err != nil {
			return HelmRelease{}, fmt.Errorf("decompressing its data: %w", err)
		}
	}
	var stored struct {
		Info struct {
			Status string `json:"status"`
		} `json:"info"`
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return HelmRelease{}, fmt.Errorf("reading its JSON: %w", err)
	}
	labels := maps.Clone(secret.GetLabels())
	for _, l := range helmSystemLabels {
		delete(labels, l)
	}
	return HelmRelease{Status: stored.Info.Status, Labels: labels, Manifest: stored.Manifest}, nil
}

// ReleaseDrift lists how the cluster differs from release name's manifest in namespace, one difference an object,
// and nothing when Helm applying it again would change nothing: an object the cluster lacks, and one whose apply
// would change it. It asks the cluster itself, with a dry run of the apply Helm makes, server-side as Helm's field
// manager and forcing conflicts, each object with the labels and annotations Helm adds to it. It changes nothing.
func (c *Cluster) ReleaseDrift(ctx context.Context, namespace, name, manifest string) ([]string, error) {
	ctx, span := tracer.Start(ctx, "cluster.ReleaseDrift", trace.WithAttributes(
		attribute.String("cobranch.release.namespace", namespace), attribute.String("cobranch.release.name", name)))
	defer span.End()
	renderedObjects, err := Decode([]byte(manifest))
	if err != nil {
		return []string{"its manifest doesn't decode: " + err.Error()}, nil
	}
	objs, refusals, err := c.resolve(renderedObjects)
	if err != nil {
		return nil, recordFailure(span, err)
	}
	differences := refusals
	for _, o := range objs {
		helmOwned(o, namespace, name)
		difference, err := c.difference(ctx, o, HelmFieldManager)
		if err != nil {
			return nil, recordFailure(span, err)
		}
		if difference != "" {
			differences = append(differences, difference)
		}
	}
	return differences, nil
}

// helmOwned makes o as Helm applies it for release name in namespace: in that namespace when it is namespaced and
// names none, with Helm's label and annotations.
func helmOwned(o object, namespace, name string) {
	if o.namespaced && o.u.GetNamespace() == "" {
		o.u.SetNamespace(namespace)
	}
	if !o.namespaced {
		o.u.SetNamespace("")
	}
	labels := o.u.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[ManagedByLabel] = helmManagedByValue
	o.u.SetLabels(labels)
	annotations := o.u.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[helmReleaseNameKey], annotations[helmReleaseNamespaceKey] = name, namespace
	o.u.SetAnnotations(annotations)
}

// Disown makes the objects a release took from env, as it installed, no longer env's: for each that still carries
// env's label, an apply as Cobranch's field manager that holds none of its fields gives up every field only Cobranch
// held, its label among them, and leaves what the release's Helm holds as it is. What an environment's Kubernetes roots
// apply carries its label; what a release holds doesn't, so Cobranch's prune and teardown never delete it. An object
// that is gone, or that carries no such label, is left alone.
func (c *Cluster) Disown(ctx context.Context, env Environment, refs []Ref) error {
	ctx, span := tracer.Start(ctx, "cluster.Disown", trace.WithAttributes(attribute.String("cobranch.environment.id", env.ID),
		attribute.Int("cobranch.delivery.objects", len(refs))))
	defer span.End()
	for _, r := range refs {
		if err := c.disown(ctx, env, r); err != nil {
			return recordFailure(span, err)
		}
	}
	return nil
}

// disown is Disown for one object.
func (c *Cluster) disown(ctx context.Context, env Environment, r Ref) error {
	m, err := c.mapping(r)
	if err != nil {
		return nil //nolint:nilerr // a kind the cluster no longer serves holds nothing to give up
	}
	client := c.client(m.Resource, m.Scope.Name() == meta.RESTScopeNameNamespace, r.Namespace)
	existing, err := client.Get(ctx, r.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("reading %s: %w", r, err)
	case existing.GetLabels()[EnvironmentLabel] != env.ID:
		return nil
	}
	empty := &unstructured.Unstructured{}
	empty.SetAPIVersion(existing.GetAPIVersion())
	empty.SetKind(existing.GetKind())
	empty.SetName(existing.GetName())
	empty.SetNamespace(existing.GetNamespace())
	if _, err := client.Apply(ctx, r.Name, empty, metav1.ApplyOptions{FieldManager: FieldManager}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("giving up %s's fields: %w", r, err)
	}
	return nil
}

// ReleaseObjects lists the objects that manifests hold, each a stream of YAML documents as Helm keeps a release's
// manifest and its chart's CRDs: a namespaced object that names no namespace is in namespace, and one of a kind the
// cluster no longer serves is left out, since nothing of it is left to hold. A Helm root's pod reports them, so that
// the environment's inventory holds what its release does.
func (c *Cluster) ReleaseObjects(ctx context.Context, namespace string, manifests ...string) ([]Ref, error) {
	_, span := tracer.Start(ctx, "cluster.ReleaseObjects", trace.WithAttributes(attribute.String("cobranch.release.namespace", namespace)))
	defer span.End()
	held, err := c.releaseObjects(namespace, manifests)
	if err != nil {
		return nil, recordFailure(span, err)
	}
	refs := make([]Ref, 0, len(held))
	for _, u := range held {
		refs = append(refs, refOf(u))
	}
	return refs, nil
}

// ReleaseChanges lists the objects ReleaseObjects does for current, each with what a revision of current's manifests
// did to it after one of previous's, none for a release's first: created what previous lacks, configured what its
// manifest holds otherwise, and left the rest unchanged. It compares manifests, as Helm applies every object of a
// revision whatever the cluster holds.
func (c *Cluster) ReleaseChanges(ctx context.Context, namespace string, previous, current []string) ([]Ref, error) {
	_, span := tracer.Start(ctx, "cluster.ReleaseChanges", trace.WithAttributes(attribute.String("cobranch.release.namespace", namespace)))
	defer span.End()
	before, err := c.releaseObjects(namespace, previous)
	if err != nil {
		return nil, recordFailure(span, err)
	}
	held, err := c.releaseObjects(namespace, current)
	if err != nil {
		return nil, recordFailure(span, err)
	}
	was := map[string]*unstructured.Unstructured{}
	for _, u := range before {
		was[refOf(u).key()] = u
	}
	refs := make([]Ref, 0, len(held))
	for _, u := range held {
		ref := refOf(u)
		switch earlier, ok := was[ref.key()]; {
		case !ok:
			ref.Action = code.ActionCreated
		case equality.Semantic.DeepEqual(earlier.Object, u.Object):
			ref.Action = code.ActionUnchanged
		default:
			ref.Action = code.ActionConfigured
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// releaseObjects are the objects manifests hold, of the kinds the cluster serves, each in the namespace Helm applies
// it to: namespace for a namespaced one that names none.
func (c *Cluster) releaseObjects(namespace string, manifests []string) ([]*unstructured.Unstructured, error) {
	var renderedObjects []*unstructured.Unstructured
	for _, m := range manifests {
		decoded, err := Decode([]byte(m))
		if err != nil {
			return nil, fmt.Errorf("reading the release's manifest: %w", err)
		}
		renderedObjects = append(renderedObjects, decoded...)
	}
	objs, _, err := c.resolve(renderedObjects) // a kind no longer served holds nothing
	if err != nil {
		return nil, err
	}
	held := make([]*unstructured.Unstructured, 0, len(objs))
	for _, o := range objs {
		switch {
		case !o.namespaced:
			o.u.SetNamespace("")
		case o.u.GetNamespace() == "":
			o.u.SetNamespace(namespace)
		}
		held = append(held, o.u)
	}
	return held, nil
}

// OtherReleasesObjects lists those of refs that Helm's annotations give to a release other than name in namespace:
// objects another release took, which Helm's uninstall of name leaves to it, as it deletes only what its release
// owns. An object that is gone, of a kind the cluster no longer serves, or that names no release is none of them.
func (c *Cluster) OtherReleasesObjects(ctx context.Context, namespace, name string, refs []Ref) ([]Ref, error) {
	ctx, span := tracer.Start(ctx, "cluster.OtherReleasesObjects", trace.WithAttributes(
		attribute.String("cobranch.release.namespace", namespace), attribute.String("cobranch.release.name", name)))
	defer span.End()
	var out []Ref
	for _, r := range refs {
		existing, found, err := c.live(ctx, r)
		switch {
		case err != nil:
			return nil, recordFailure(span, err)
		case !found:
			continue
		}
		annotations := existing.GetAnnotations()
		owner, hasOwner := annotations[helmReleaseNameKey]
		if hasOwner && (owner != name || annotations[helmReleaseNamespaceKey] != namespace) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Gone lists those of refs the cluster holds no more: not found, or of a kind it no longer serves. A Helm root's pod
// reports them pruned once its release's uninstall is done, which leaves what Helm doesn't own or a resource policy
// keeps.
func (c *Cluster) Gone(ctx context.Context, refs []Ref) ([]Ref, error) {
	ctx, span := tracer.Start(ctx, "cluster.Gone")
	defer span.End()
	var out []Ref
	for _, r := range refs {
		_, found, err := c.live(ctx, r)
		if err != nil {
			return nil, recordFailure(span, err)
		}
		if !found {
			out = append(out, r)
		}
	}
	return out, nil
}

// live is the object the cluster holds of r, and whether it holds one: none when it isn't found, or the cluster no
// longer serves its kind.
func (c *Cluster) live(ctx context.Context, r Ref) (*unstructured.Unstructured, bool, error) {
	m, err := c.mapping(r)
	if meta.IsNoMatchError(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	existing, err := c.client(m.Resource, m.Scope.Name() == meta.RESTScopeNameNamespace, r.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("reading %s: %w", r, err)
	}
	return existing, true, nil
}
