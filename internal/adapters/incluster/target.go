package incluster

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
)

// target is the cluster as one environment delivers into it: Prepare and Release act as the controller, on the
// environment's namespace, account and bindings; the rest as the account, once the controller may act as it.
type target struct {
	cluster *Cluster
	account *account
	env     deliverer.Environment
}

var _ deliverer.Target = (*target)(nil)

// Capabilities are the cluster's Kubernetes version and the API versions it serves, as the controller reads them: the
// same for every account, and readable before the account is made (deliverer.Target).
func (t *target) Capabilities(ctx context.Context) (string, []string, error) {
	return t.cluster.self.Capabilities(ctx) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Prepare makes env's namespace, account and bindings, or refuses a namespace that isn't env's (deliverer.Target).
func (t *target) Prepare(ctx context.Context, env deliverer.Environment) error {
	return t.cluster.prepare(ctx, env)
}

// Apply applies the render as env's account (deliverer.Target).
func (t *target) Apply(ctx context.Context, env deliverer.Environment, manifests []byte) ([]deliverer.Object, error) {
	if _, err := t.cluster.ready(ctx, env); err != nil {
		return nil, err
	}
	return t.account.target.Apply(ctx, env, manifests) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Drift compares env's namespace with the render as env's account (deliverer.Target).
func (t *target) Drift(ctx context.Context, env deliverer.Environment, manifests []byte) ([]string, error) {
	if _, err := t.cluster.ready(ctx, env); err != nil {
		return nil, err
	}
	return t.account.target.Drift(ctx, env, manifests) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Prune deletes what previous holds and current doesn't, as env's account (deliverer.Target).
func (t *target) Prune(ctx context.Context, env deliverer.Environment, previous, current []deliverer.Object) ([]deliverer.Object, error) {
	if _, err := t.cluster.ready(ctx, env); err != nil {
		return nil, err
	}
	return t.account.target.Prune(ctx, env, previous, current) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Health reads the objects' healths as the environment's account (deliverer.Target).
func (t *target) Health(ctx context.Context, objects []deliverer.Object) ([]deliverer.Object, code.Health, error) {
	if _, err := t.cluster.ready(ctx, t.env); err != nil {
		return nil, "", err
	}
	return t.account.target.Health(ctx, objects) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Teardown deletes those of objects that are still env's as env's account, and answers which are gone and which remain
// (deliverer.Target). Where env's namespace is gone, what it held went with it, and so did the binding that let the
// controller act as the account: what env applied elsewhere then remains, saying so.
func (t *target) Teardown(ctx context.Context, env deliverer.Environment, objects []deliverer.Object) ([]deliverer.Object, []deliverer.Object, error) {
	present, err := t.cluster.ready(ctx, env)
	if err != nil {
		return nil, objects, err
	}
	if !present {
		var gone, elsewhere []deliverer.Object
		for _, o := range objects {
			switch {
			case o.Namespace == env.Namespace:
				gone = append(gone, o)
			case !isCRD(o): // CRDs are never deleted, and never remain
				elsewhere = append(elsewhere, o)
			}
		}
		if len(elsewhere) > 0 {
			return gone, elsewhere, fmt.Errorf("namespace %s is gone, and with it the binding that let Cobranch delete, as ServiceAccount %s, what the environment applied outside it",
				env.Namespace, env.ServiceAccount)
		}
		return gone, nil, nil
	}
	return t.account.target.Teardown(ctx, env, objects) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Release deletes env's namespace, and all it holds, if it is env's (deliverer.Target).
func (t *target) Release(ctx context.Context, env deliverer.Environment) (bool, error) {
	return t.cluster.release(ctx, env)
}

// API is the cluster's API server, and a transport that impersonates the environment's account (deliverer.Target).
func (t *target) API() (*url.URL, http.RoundTripper) {
	return t.account.target.API()
}

// ReleaseDrift compares release r with the cluster as the environment's account (deliverer.Target).
func (t *target) ReleaseDrift(ctx context.Context, r deliverer.Release) ([]string, error) {
	if _, err := t.cluster.ready(ctx, t.env); err != nil {
		return nil, err
	}
	return t.account.target.ReleaseDrift(ctx, r) //nolint:wrapcheck // cluster.Target wraps its errors
}

// Disown makes those of objects that carry env's label no longer env's, as env's account (deliverer.Target).
func (t *target) Disown(ctx context.Context, env deliverer.Environment, objects []deliverer.Object) error {
	if _, err := t.cluster.ready(ctx, env); err != nil {
		return err
	}
	return t.account.target.Disown(ctx, env, objects) //nolint:wrapcheck // cluster.Target wraps its errors
}

// isCRD is whether o is a CustomResourceDefinition.
func isCRD(o deliverer.Object) bool {
	return o.Group == "apiextensions.k8s.io" && o.Kind == "CustomResourceDefinition"
}
