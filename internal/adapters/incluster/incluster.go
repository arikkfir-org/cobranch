// Package incluster delivers into the installation's own cluster, for the repositories its operator listed: each
// environment into a namespace Cobranch owns, as a ServiceAccount Cobranch makes there. The controller, as itself,
// makes the namespace, labelled as the environment's and enforcing the installation's Pod Security level, the account,
// and two RoleBindings in it: the account to the account role, and the controller to the impersonation role, which
// lets it act as the account there. It then applies, prunes, reads and tears down as the account, and deletes the
// namespace, with all it holds, as the environment goes. It refuses a namespace that it didn't make for the
// environment until an operator hands it over by labelling it, and the operator may grant an account more, such as
// cluster-wide rights, with bindings of their own
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "This installation's
// cluster").
package incluster

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/adapters/remote"
	"cobranch.dev/internal/services/deliverer"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/incluster")

// kept is the most accounts Cluster keeps a client of; it forgets them all past it.
const kept = 256

// Config is how the controller owns the environments' namespaces and accounts in its cluster.
type Config struct {
	// Installation labels the namespaces as this installation's, and JobsPrefix starts its job namespaces' names, which
	// no environment's namespace may take.
	Installation string
	JobsPrefix   string
	// PodSecurity is the Pod Security Standard level every environment's namespace enforces.
	PodSecurity string
	// Home and Controller are the controller's own ServiceAccount's namespace and name, which each environment's
	// namespace binds to ImpersonationRole; AccountRole is the ClusterRole each environment's account gets there.
	Home              string
	Controller        string
	ImpersonationRole string
	AccountRole       string
	// Repositories are the repositories the operator lets deliver into the cluster.
	Repositories []uuid.UUID
}

// Cluster is the installation's own cluster, as the repositories its operator listed deliver into it
// (deliverer.OwnCluster).
type Cluster struct {
	kube   *rest.Config
	client kubernetes.Interface
	// self is the cluster as the controller, which reads what it serves.
	self   *cluster.Target
	cfg    Config
	listed map[uuid.UUID]bool
	now    func() time.Time

	mu sync.Mutex
	// accounts are the clients of the accounts the controller acts as, by namespace and name, and bound the accounts
	// whose bindings it made since it started.
	accounts map[string]*account
	bound    map[string]bool
}

var _ deliverer.OwnCluster = (*Cluster)(nil)

// account is the cluster as an environment's account, which the controller impersonates.
type account struct {
	target *remote.Target
	client kubernetes.Interface
}

// New is the cluster kube reaches as the controller, where the repositories cfg lists deliver.
func New(kube *rest.Config, cfg Config) (*Cluster, error) {
	switch {
	case cfg.Installation == "" || cfg.JobsPrefix == "" || cfg.PodSecurity == "":
		return nil, errors.New("delivering into this installation's cluster needs the installation's label, its job namespaces' prefix and a Pod Security level")
	case cfg.Home == "" || cfg.Controller == "" || cfg.ImpersonationRole == "" || cfg.AccountRole == "":
		return nil, errors.New("delivering into this installation's cluster needs the controller's ServiceAccount, the impersonation role and the account role")
	}
	client, err := kubernetes.NewForConfig(kube)
	if err != nil {
		return nil, fmt.Errorf("making the cluster's client: %w", err)
	}
	self, err := cluster.New(kube)
	if err != nil {
		return nil, fmt.Errorf("reaching the cluster: %w", err)
	}
	listed := make(map[uuid.UUID]bool, len(cfg.Repositories))
	for _, id := range cfg.Repositories {
		listed[id] = true
	}
	return &Cluster{kube: kube, client: client, self: &cluster.Target{Cluster: self}, cfg: cfg, listed: listed, now: time.Now,
		accounts: map[string]*account{}, bound: map[string]bool{}}, nil
}

// Lists is whether the operator listed repository repoID (deliverer.OwnCluster).
func (c *Cluster) Lists(repoID uuid.UUID) bool {
	return c.listed[repoID]
}

// Target is the cluster as env delivers into it: in its namespace, as its account (deliverer.OwnCluster).
func (c *Cluster) Target(env deliverer.Environment) (deliverer.Target, error) {
	if env.ServiceAccount == "" {
		return nil, fmt.Errorf("environment %s names no ServiceAccount to deliver as", env.ID)
	}
	a, err := c.account(env.Namespace, env.ServiceAccount)
	if err != nil {
		return nil, err
	}
	return &target{cluster: c, account: a, env: env}, nil
}

// account is the cluster as ServiceAccount name of namespace, kept for the next environment that delivers as it.
func (c *Cluster) account(namespace, name string) (*account, error) {
	key := namespace + "/" + name
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, ok := c.accounts[key]; ok {
		return a, nil
	}
	cfg := impersonating(c.kube, namespace, name)
	t, err := remote.NewTarget(cfg, c.cfg.Installation)
	if err != nil {
		return nil, fmt.Errorf("reaching the cluster as ServiceAccount %s: %w", key, err)
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("making a client of the cluster as ServiceAccount %s: %w", key, err)
	}
	if len(c.accounts) >= kept {
		clear(c.accounts)
	}
	a := &account{target: t, client: client}
	c.accounts[key] = a
	return a, nil
}

// impersonating is kube with every request made as ServiceAccount name of namespace.
func impersonating(kube *rest.Config, namespace, name string) *rest.Config {
	accountConfig := rest.CopyConfig(kube)
	accountConfig.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + namespace + ":" + name}
	return accountConfig
}
