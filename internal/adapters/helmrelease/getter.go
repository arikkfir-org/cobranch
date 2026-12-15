package helmrelease

import (
	"fmt"
	"sync"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// getter is how Helm reaches a cluster: cfg, with the release's namespace for objects that name none, what the cluster
// serves cached in memory, once, so that Helm's invalidating it after it installs a chart's CRDs reaches every client
// it made, and nothing read from or written to a file.
type getter struct {
	cfg       *rest.Config
	namespace string
	once      sync.Once
	discovery discovery.CachedDiscoveryInterface
	mapper    meta.RESTMapper
	err       error
}

// ToRESTConfig is cfg.
func (g *getter) ToRESTConfig() (*rest.Config, error) { return rest.CopyConfig(g.cfg), nil }

// ToDiscoveryClient is the cluster's discovery, cached in memory.
func (g *getter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	g.init()
	return g.discovery, g.err
}

// ToRESTMapper maps kinds to the cluster's resources by its discovery.
func (g *getter) ToRESTMapper() (meta.RESTMapper, error) {
	g.init()
	return g.mapper, g.err
}

// ToRawKubeConfigLoader is a configuration of nothing but the release's namespace: Helm reads that namespace from it.
func (g *getter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewDefaultClientConfig(*clientcmdapi.NewConfig(), &clientcmd.ConfigOverrides{Context: clientcmdapi.Context{Namespace: g.namespace}})
}

// init makes the discovery and the mapper, once.
func (g *getter) init() {
	g.once.Do(func() {
		d, err := discovery.NewDiscoveryClientForConfig(g.cfg)
		if err != nil {
			g.err = fmt.Errorf("discovering the cluster at %s: %w", g.cfg.Host, err)
			return
		}
		g.discovery = memory.NewMemCacheClient(d)
		g.mapper = restmapper.NewDeferredDiscoveryRESTMapper(g.discovery)
	})
}
