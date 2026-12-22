package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
)

// Target is what the deliverer's clusters share of deliverer.Target, on one Cluster: reading what it serves, applying,
// pruning, reading health and tearing down. The remote adapter embeds it, and adds how it prepares an environment's
// namespace and releases it.
type Target struct {
	Cluster *Cluster
}

// Capabilities are the cluster's Kubernetes version and the API versions it serves (deliverer.Target).
func (t *Target) Capabilities(ctx context.Context) (string, []string, error) {
	version, apis, err := t.Cluster.Capabilities(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("discovering the cluster: %w", err)
	}
	return version, apis, nil
}

// Apply applies manifests for env, refusing all of it when it holds an object the cluster won't take from the
// delivery's credentials (deliverer.Target).
func (t *Target) Apply(ctx context.Context, env deliverer.Environment, manifests []byte) ([]deliverer.Object, error) {
	renderedObjects, err := Decode(manifests)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", deliverer.ErrRefused, err)
	}
	refs, err := t.Cluster.Apply(ctx, t.environment(env), renderedObjects)
	objects := objectsOf(refs)
	if errors.Is(err, ErrRefused) {
		return objects, fmt.Errorf("%w: %s", deliverer.ErrRefused, strings.TrimPrefix(err.Error(), ErrRefused.Error()+": "))
	}
	if err != nil {
		return objects, fmt.Errorf("applying to namespace %s: %w", env.Namespace, err)
	}
	return objects, nil
}

// Drift lists how env's namespace differs from manifests, and nothing when applying them would change nothing
// (deliverer.Target). Manifests that don't decode differ, saying why: applying them would fail.
func (t *Target) Drift(ctx context.Context, env deliverer.Environment, manifests []byte) ([]string, error) {
	renderedObjects, err := Decode(manifests)
	if err != nil {
		return []string{"the render doesn't decode: " + err.Error()}, nil
	}
	differences, err := t.Cluster.Drift(ctx, t.environment(env), renderedObjects)
	if err != nil {
		return nil, fmt.Errorf("comparing namespace %s with the render: %w", env.Namespace, err)
	}
	return differences, nil
}

// Prune deletes what previous holds and current doesn't, and answers what it deleted or found gone
// (deliverer.Target).
func (t *Target) Prune(ctx context.Context, env deliverer.Environment, previous, current []deliverer.Object) ([]deliverer.Object, error) {
	pruned, err := t.Cluster.Prune(ctx, t.environment(env), refsOf(previous), refsOf(current))
	if err != nil {
		return objectsOf(pruned), fmt.Errorf("pruning namespace %s: %w", env.Namespace, err)
	}
	return objectsOf(pruned), nil
}

// Health reads the objects' healths, in order, and the worst of them (deliverer.Target).
func (t *Target) Health(ctx context.Context, objects []deliverer.Object) ([]deliverer.Object, code.Health, error) {
	objectHealths, worst, err := t.Cluster.Health(ctx, refsOf(objects))
	if err != nil {
		return nil, "", fmt.Errorf("reading health: %w", err)
	}
	out := make([]deliverer.Object, 0, len(objectHealths))
	for _, h := range objectHealths {
		o := objectOf(h.Ref)
		o.Health, o.Message, o.Ready, o.CreatedAt = consoleHealth(h.Health), h.Message, h.Ready, h.CreatedAt
		out = append(out, o)
	}
	return out, consoleHealth(worst), nil
}

// Teardown deletes those of objects that are still env's, and answers which remain (deliverer.Target).
func (t *Target) Teardown(ctx context.Context, env deliverer.Environment, objects []deliverer.Object) ([]deliverer.Object, error) {
	remaining, err := t.Cluster.Teardown(ctx, t.environment(env), refsOf(objects))
	remainingObjects := make([]deliverer.Object, 0, len(remaining))
	for _, r := range remaining {
		remainingObjects = append(remainingObjects, objectOf(r))
	}
	if err != nil {
		return remainingObjects, fmt.Errorf("tearing namespace %s down: %w", env.Namespace, err)
	}
	return remainingObjects, nil
}

// ReleaseDrift lists how the cluster differs from release r as the environment's delivery left it: a release that is
// gone, at another revision than the delivery made or found, not deployed, or of other digests, as a person's `helm`
// leaves it, and otherwise each object of its manifest that Helm applying it again would change (deliverer.Target).
func (t *Target) ReleaseDrift(ctx context.Context, r deliverer.Release) ([]string, error) {
	live, ok, err := t.Cluster.ReadHelmRelease(ctx, r.Namespace, r.Name)
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading release %s: %w", r, err)
	case !ok:
		return []string{"it is not installed"}, nil
	case live.Revision != r.Revision:
		return []string{fmt.Sprintf("it is at revision %d, not %d", live.Revision, r.Revision)}, nil
	case live.Status != helmDeployed:
		return []string{fmt.Sprintf("its revision %d is %s", live.Revision, live.Status)}, nil
	case live.Labels[ChartDigestLabel] != r.ChartDigest || live.Labels[ValuesDigestLabel] != r.ValuesDigest:
		return []string{fmt.Sprintf("its revision %d holds another chart or other values", live.Revision)}, nil
	}
	differences, err := t.Cluster.ReleaseDrift(ctx, r.Namespace, r.Name, live.Manifest)
	if err != nil {
		return nil, fmt.Errorf("comparing release %s with the cluster: %w", r, err)
	}
	return differences, nil
}

// Disown makes those of objects that carry env's label no longer env's, keeping all else of them: what a release took
// over from env's earlier renders (deliverer.Target).
func (t *Target) Disown(ctx context.Context, env deliverer.Environment, objects []deliverer.Object) error {
	if err := t.Cluster.Disown(ctx, t.environment(env), refsOf(objects)); err != nil {
		return fmt.Errorf("handing objects of namespace %s over: %w", env.Namespace, err)
	}
	return nil
}

// environment is env as the cluster applies for it.
func (t *Target) environment(env deliverer.Environment) Environment {
	return Environment{ID: env.ID.String(), Namespace: env.Namespace}
}

// objectOf is the inventory's object of r, its health not read.
func objectOf(r Ref) deliverer.Object {
	return deliverer.Object{Group: r.Group, Version: r.Version, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name, UID: r.UID,
		Action: r.Action, Health: code.Unknown}
}

// objectsOf is the inventory's objects of refs, in order.
func objectsOf(refs []Ref) []deliverer.Object {
	out := make([]deliverer.Object, 0, len(refs))
	for _, r := range refs {
		out = append(out, objectOf(r))
	}
	return out
}

// refsOf is the cluster's refs of objects, in order.
func refsOf(objects []deliverer.Object) []Ref {
	out := make([]Ref, 0, len(objects))
	for _, o := range objects {
		out = append(out, Ref{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name, UID: o.UID})
	}
	return out
}

// consoleHealth is h as the Console's environments say it.
func consoleHealth(h Health) code.Health {
	return code.Health(strings.ToLower(string(h)))
}
