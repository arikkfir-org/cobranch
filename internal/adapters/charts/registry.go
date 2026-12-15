package charts

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"helm.sh/helm/v4/pkg/registry"
	"oras.land/oras-go/v2/registry/remote/auth"
)

// noCredentials is where the registry client would read credentials, a file nobody writes: Cobranch pulls public
// charts alone, as nobody.
var noCredentials = filepath.Join(os.TempDir(), "cobranch-charts-no-credentials", "config.json")

// pull fetches ref's chart from its registry, as Helm's registry client pulls it: anonymously and over TLS, at the
// tag that is ref's version, a + written _ as Helm writes it, its chart layer checked against the digest its manifest
// lists.
func (s Source) pull(ref Ref) (Fetched, error) {
	address := strings.TrimPrefix(ref.Chart, ociScheme)
	if strings.ContainsAny(address, "@") || strings.Contains(address[strings.LastIndex(address, "/")+1:], ":") {
		return Fetched{}, fmt.Errorf("%w: %s names a tag or digest, and version names the chart's version", ErrRefused, ref.Chart)
	}
	httpClient := s.client()
	authorizer := auth.Client{Client: httpClient, Cache: auth.NewCache()}
	authorizer.SetUserAgent(userAgent)
	client, err := registry.NewClient(registry.ClientOptHTTPClient(httpClient), registry.ClientOptAuthorizer(authorizer),
		registry.ClientOptCredentialsFile(noCredentials), registry.ClientOptWriter(io.Discard))
	if err != nil {
		return Fetched{}, fmt.Errorf("making a registry client: %w", err)
	}
	tagged := address + ":" + strings.ReplaceAll(ref.Version, "+", "_")
	// Helm's client pulls without a context: each of its requests ends within the client's timeout.
	pulled, err := client.Pull(tagged, registry.PullOptWithChart(true))
	if err != nil {
		return Fetched{}, fmt.Errorf("pulling %s: %w", tagged, err)
	}
	chrt, err := load(pulled.Chart.Data, ref.name(), ref.Version)
	if err != nil {
		return Fetched{}, fmt.Errorf("%s: %w", tagged, err)
	}
	return Fetched{Chart: chrt, Archive: pulled.Chart.Data, URL: ociScheme + tagged, Digest: pulled.Manifest.Digest}, nil
}
