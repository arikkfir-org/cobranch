package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/provenance"

	"cobranch.dev/internal/adapters/charts"
)

// dependencies gives chrt, a chart of the commit at chartPath in the checkout repo, the dependencies its Chart.lock
// locks and its charts/ directory lacks, as `helm dependency build` would vendor them there: each of a chart
// repository or a registry as fetch fetches it, at its locked version, and each of a file:// path from that
// directory, which must be the commit's. Each is among the chart's files as charts/ would hold it, an archive as its
// source serves it or a directory as the commit holds it, so that the chart's digest is the same as with it vendored
// that way. A chart without a Chart.lock, or whose charts/ directory holds every dependency, stays as it is, whatever
// its Chart.lock says, as `helm install` installs it. A Chart.lock it builds from must lock what Chart.yaml lists, as
// `helm dependency build` refuses one that doesn't, and Chart.yaml must name no repository by an alias.
func dependencies(ctx context.Context, repo, chartPath string, chrt *chart.Chart, fetch Fetcher) error {
	if chrt.Lock == nil || chrt.Metadata == nil {
		return nil
	}
	var missing []*chart.Dependency
	for _, d := range chrt.Lock.Dependencies {
		if d != nil && !slices.ContainsFunc(chrt.Dependencies(), func(c *chart.Chart) bool { return c.Name() == d.Name }) &&
			!slices.ContainsFunc(missing, func(m *chart.Dependency) bool { return m.Name == d.Name }) {
			missing = append(missing, d)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	for _, d := range chrt.Metadata.Dependencies {
		if aliased(d.Repository) {
			return fmt.Errorf("dependency %s: %w", d.Name, errAlias)
		}
	}
	if err := locked(chrt); err != nil {
		return err
	}
	for _, d := range missing {
		dependency, files, err := dependency(ctx, repo, chartPath, d, fetch)
		if err != nil && d.Repository == "" {
			return fmt.Errorf("dependency %s %s: %w", d.Name, d.Version, err)
		} else if err != nil {
			return fmt.Errorf("dependency %s %s of %s: %w", d.Name, d.Version, d.Repository, err)
		}
		chrt.AddDependency(dependency)
		chrt.Raw = append(chrt.Raw, files...)
	}
	return nil
}

// errAlias is a dependency whose repository is an alias, which only a person's `helm repo add` gives an address.
var errAlias = errors.New("it names its repository by an alias, which only `helm repo add` knows: name the repository's address in Chart.yaml")

// aliased reports whether repository names a repository by an alias, as @name or alias:name.
func aliased(repository string) bool {
	return strings.HasPrefix(repository, "@") || strings.HasPrefix(repository, "alias:")
}

// locked reports a Chart.lock that doesn't lock what chrt's Chart.yaml lists, by Helm's digest of both, as
// `helm dependency build` does: its own for a chart of apiVersion v2, or Helm 2's for one of v1.
func locked(chrt *chart.Chart) error {
	sum, err := lockDigest([2][]*chart.Dependency{chrt.Metadata.Dependencies, chrt.Lock.Dependencies})
	if err != nil {
		return err
	}
	if sum == chrt.Lock.Digest {
		return nil
	}
	if chrt.Metadata.APIVersion == chart.APIVersionV1 {
		v2Sum, err := lockDigest(map[string][]*chart.Dependency{"dependencies": chrt.Metadata.Dependencies})
		if err != nil || v2Sum == chrt.Lock.Digest {
			return err
		}
	}
	return fmt.Errorf("its Chart.lock doesn't lock the dependencies its Chart.yaml lists: update it with `helm dependency update`")
}

// lockDigest is Helm's digest of a lock's dependencies: sha256: then the hash of v as JSON writes it.
func lockDigest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("writing the chart's dependencies as JSON: %w", err)
	}
	sum, err := provenance.Digest(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("hashing the chart's dependencies: %w", err)
	}
	return "sha256:" + sum, nil
}

// dependency is the chart d locks, and its files as charts/ would hold them: the archive a repository or a registry
// serves, or a directory of the commit's.
func dependency(ctx context.Context, repo, chartPath string, d *chart.Dependency, fetch Fetcher) (*chart.Chart, []*common.File, error) {
	var ref charts.Ref
	switch {
	case strings.HasPrefix(d.Repository, "file://"):
		return localDependency(repo, chartPath, d)
	case strings.HasPrefix(d.Repository, "oci://"):
		ref = charts.Ref{Chart: strings.TrimSuffix(d.Repository, "/") + "/" + d.Name, Version: d.Version}
	case strings.HasPrefix(d.Repository, "https://"), strings.HasPrefix(d.Repository, "http://"):
		ref = charts.Ref{Chart: d.Name, Repository: d.Repository, Version: d.Version}
	case aliased(d.Repository):
		return nil, nil, errAlias
	case d.Repository == "":
		return nil, nil, fmt.Errorf("it names no repository, so its chart must be in the chart's charts/ directory")
	default:
		return nil, nil, fmt.Errorf("it names no repository Cobranch fetches from: an https:// or oci:// address, or a file:// path")
	}
	fetched, err := fetch.Fetch(ctx, ref)
	if err != nil {
		return nil, nil, fmt.Errorf("fetching it: %w", err)
	}
	name := "charts/" + fetched.Chart.Name() + "-" + fetched.Chart.Metadata.Version + ".tgz"
	return fetched.Chart, []*common.File{{Name: name, ModTime: fetched.Chart.ModTime, Data: fetched.Archive}}, nil
}

// localDependency is the chart of d's file:// path, relative to the chart at chartPath, which must be a directory of
// the commit, at d's version, and its files under charts/, as a directory there would hold them.
func localDependency(repo, chartPath string, d *chart.Dependency) (*chart.Chart, []*common.File, error) {
	rel := strings.TrimPrefix(d.Repository, "file://")
	if path.IsAbs(rel) {
		return nil, nil, fmt.Errorf("its path is absolute, and a dependency's file:// path is the commit's, relative to the chart")
	}
	dir, err := inside(repo, path.Join(chartPath, rel))
	if err != nil {
		return nil, nil, err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a directory of the commit", path.Join(chartPath, rel))
	}
	if err := confined(repo, dir); err != nil {
		return nil, nil, err
	}
	local, err := loader.LoadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("loading it: %w", err)
	}
	if local.Metadata == nil || local.Name() != d.Name || strings.TrimPrefix(local.Metadata.Version, "v") != strings.TrimPrefix(d.Version, "v") {
		return nil, nil, fmt.Errorf("%s doesn't hold the chart Chart.lock locks", path.Join(chartPath, rel))
	}
	files := make([]*common.File, 0, len(local.Raw))
	for _, f := range local.Raw {
		files = append(files, &common.File{Name: "charts/" + d.Name + "/" + f.Name, ModTime: f.ModTime, Data: f.Data})
	}
	return local, files, nil
}
