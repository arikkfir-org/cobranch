// Package incluster delivers into the installation's own cluster, for the repositories its operator listed: the
// controller applies, prunes, reads and tears down as the ServiceAccount the operator named for the repository, which
// it impersonates. The cluster's RBAC for that account is the whole boundary: Cobranch makes, binds and fences nothing
// there (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md, "This installation's
// cluster").
package incluster

import (
	"fmt"

	"github.com/google/uuid"
	"k8s.io/client-go/rest"

	"cobranch.dev/internal/adapters/remote"
	"cobranch.dev/internal/services/deliverer"
)

// Repositories are the repositories the operator lets deliver into the cluster, each with the cluster as it delivers
// into it: deliverer.OwnCluster.
type Repositories map[uuid.UUID]deliverer.Target

var _ deliverer.OwnCluster = Repositories(nil)

// Target is the cluster as repository repoID delivers into it; false for one the operator didn't list
// (deliverer.OwnCluster).
func (r Repositories) Target(repoID uuid.UUID) (deliverer.Target, bool) {
	target, listed := r[repoID]
	return target, listed
}

// As is the cluster kube reaches as a repository its operator listed delivers into it: the controller applies, prunes,
// reads and tears down as ServiceAccount name of namespace, which it impersonates, so the cluster's RBAC for that
// account bounds what the repository delivers. It uses an environment's namespace as it is, and makes a missing one,
// labelled as installation's, only where the account may.
func As(kube *rest.Config, installation, namespace, name string) (deliverer.Target, error) {
	target, err := remote.NewTarget(impersonating(kube, namespace, name), installation)
	if err != nil {
		return nil, fmt.Errorf("reaching the cluster as ServiceAccount %s/%s: %w", namespace, name, err)
	}
	return target, nil
}

// impersonating is kube with every request made as ServiceAccount name of namespace.
func impersonating(kube *rest.Config, namespace, name string) *rest.Config {
	accountConfig := rest.CopyConfig(kube)
	accountConfig.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + namespace + ":" + name}
	return accountConfig
}
