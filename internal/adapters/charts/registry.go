package charts

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"helm.sh/helm/v4/pkg/registry"
	"oras.land/oras-go/v2/registry/remote/auth"

	"cobranch.dev/internal/services/code"
)

// noCredentials is where the registry client would read credentials, a file nobody writes: Cobranch pulls public
// charts alone, as nobody.
var noCredentials = filepath.Join(os.TempDir(), "cobranch-charts-no-credentials", "config.json")

// pull fetches ref's chart from its registry, as Helm's registry client pulls it: anonymously and over TLS, at the
// tag that is ref's version, or for a range the newest it admits, a + written _ as Helm writes it, its chart layer
// checked against the digest its manifest lists.
func (s Source) pull(ctx context.Context, ref Ref) (Fetched, error) {
	address, err := registryAddress(ref)
	if err != nil {
		return Fetched{}, err
	}
	client, err := s.registry(ctx)
	if err != nil {
		return Fetched{}, err
	}
	version := ref.Version
	if code.IsVersionRange(version) {
		if version, err = matchingTag(client, address, ref.Version); err != nil {
			return Fetched{}, err
		}
	}
	tagged := address + ":" + strings.ReplaceAll(version, "+", "_")
	pulled, err := client.Pull(tagged, registry.PullOptWithChart(true))
	if err != nil {
		return Fetched{}, fmt.Errorf("pulling %s: %w", tagged, err)
	}
	chrt, err := load(pulled.Chart.Data, ref.name(), version)
	if err != nil {
		return Fetched{}, fmt.Errorf("%s: %w", tagged, err)
	}
	return Fetched{Chart: chrt, Archive: pulled.Chart.Data, URL: ociScheme + tagged, Digest: pulled.Manifest.Digest}, nil
}

// newestTag is the newest version of ref's chart that ref's version admits, of the tags its registry lists, the
// version itself when it is exact.
func (s Source) newestTag(ctx context.Context, ref Ref) (string, error) {
	address, err := registryAddress(ref)
	if err != nil {
		return "", err
	}
	if !code.IsVersionRange(ref.Version) {
		return ref.Version, nil
	}
	client, err := s.registry(ctx)
	if err != nil {
		return "", err
	}
	return matchingTag(client, address, ref.Version)
}

// registryAddress is ref's chart's address in its registry, without oci://, which names no tag or digest: version
// names the chart's version.
func registryAddress(ref Ref) (string, error) {
	address := strings.TrimPrefix(ref.Chart, ociScheme)
	if strings.ContainsAny(address, "@") || strings.Contains(address[strings.LastIndex(address, "/")+1:], ":") {
		return "", fmt.Errorf("%w: %s names a tag or digest, and version names the chart's version", ErrRefused, ref.Chart)
	}
	return address, nil
}

// registry is Helm's registry client, signed in as nobody, whose requests run within ctx: Helm's client sends its
// own without one.
func (s Source) registry(ctx context.Context) (*registry.Client, error) {
	httpClient := s.client(ctx)
	authorizer := auth.Client{Client: httpClient, Cache: auth.NewCache()}
	authorizer.SetUserAgent(userAgent)
	client, err := registry.NewClient(registry.ClientOptHTTPClient(httpClient), registry.ClientOptAuthorizer(authorizer),
		registry.ClientOptCredentialsFile(noCredentials), registry.ClientOptWriter(io.Discard))
	if err != nil {
		return nil, fmt.Errorf("making a registry client: %w", err)
	}
	return client, nil
}

// matchingTag is the newest version of the chart at address, in its registry, that versionRange admits, as Helm finds
// it for `helm install oci://… --version`: of the tags that are versions, a _ read as +, a prerelease only when the
// range names one.
func matchingTag(client *registry.Client, address, versionRange string) (string, error) {
	tags, err := client.Tags(address)
	if err != nil {
		return "", fmt.Errorf("listing the tags of %s: %w", address, err)
	}
	version, err := registry.GetTagMatchingVersionOrConstraint(tags, versionRange)
	if err != nil {
		return "", fmt.Errorf("%s lists no tag of a version in range %s", address, versionRange)
	}
	return version, nil
}
