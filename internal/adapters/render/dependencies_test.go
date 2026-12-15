package render_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/adapters/charts/chartstest"
	"cobranch.dev/internal/adapters/helmrelease"
	"cobranch.dev/internal/adapters/render"
	"cobranch.dev/internal/services/delivery"
)

// shop is a chart of the commit whose Chart.lock locks three dependencies, as `helm dependency update` of Helm 4.3.1
// wrote it: one of a chart repository, one of a registry and one of a directory beside it. Its charts/ directory holds
// none of them.
var shop = map[string]string{
	"charts/shop/Chart.yaml": `apiVersion: v2
name: shop
version: 0.1.0
dependencies:
  - name: redis
    version: ">=1.0.0 <2.0.0"
    repository: https://localhost:8443/charts
  - name: metrics
    version: 1.0.0
    repository: oci://localhost:5000/charts
  - name: common
    version: 0.3.0
    repository: file://../common
`,
	"charts/shop/Chart.lock": `dependencies:
- name: redis
  repository: https://localhost:8443/charts
  version: 1.0.0
- name: metrics
  repository: oci://localhost:5000/charts
  version: 1.0.0
- name: common
  repository: file://../common
  version: 0.3.0
digest: sha256:aa217d34c562c46b30dd4b73fb94225b6a35f4c26cf4e5c21a38173924898e26
generated: "2026-12-15T19:30:18.011112265Z"
`,
	"charts/shop/templates/cm.yaml":        "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: shop\n",
	"charts/common/Chart.yaml":             "apiVersion: v2\nname: common\nversion: 0.3.0\n",
	"charts/common/templates/_helpers.tpl": "{{- define \"common.name\" -}}common{{- end -}}\n",
}

// The dependencies shop locks of a chart repository and a registry, as LoadChart asks the fetcher for them.
var (
	redisRef   = charts.Ref{Chart: "redis", Repository: "https://localhost:8443/charts", Version: "1.0.0"}
	metricsRef = charts.Ref{Chart: "oci://localhost:5000/charts/metrics", Version: "1.0.0"}
)

// with is base with changes laid over it, a change to "" removing its file.
func with(base, changes map[string]string) map[string]string {
	out := maps.Clone(base)
	for name, content := range changes {
		if content == "" {
			delete(out, name)
		} else {
			out[name] = content
		}
	}
	return out
}

// dependencyArchives is the archives of the dependencies of shop that the fetcher serves.
func dependencyArchives(t *testing.T) map[charts.Ref][]byte {
	t.Helper()
	return map[charts.Ref][]byte{
		redisRef:   chartstest.Archive(t, "redis", "1.0.0", map[string]string{"templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: redis\n"}),
		metricsRef: chartstest.Archive(t, "metrics", "1.0.0", nil),
	}
}

// TestLoadChartDependencies gives a chart of the commit the dependencies its Chart.lock locks that its charts/
// directory lacks, fetching only those, with the digest the chart has with them vendored.
func TestLoadChartDependencies(t *testing.T) {
	archives := dependencyArchives(t)
	vendored := with(shop, map[string]string{
		"charts/shop/charts/redis-1.0.0.tgz":               string(archives[redisRef]),
		"charts/shop/charts/metrics-1.0.0.tgz":             string(archives[metricsRef]),
		"charts/shop/charts/common/Chart.yaml":             shop["charts/common/Chart.yaml"],
		"charts/shop/charts/common/templates/_helpers.tpl": shop["charts/common/templates/_helpers.tpl"],
	})
	tests := []struct {
		name      string
		files     map[string]string
		wantAsked []charts.Ref
	}{
		{name: "none vendored", files: shop, wantAsked: []charts.Ref{redisRef, metricsRef}},
		{name: "one vendored", files: with(shop, map[string]string{"charts/shop/charts/redis-1.0.0.tgz": string(archives[redisRef])}),
			wantAsked: []charts.Ref{metricsRef}},
		{name: "all vendored", files: vendored},
	}
	root := delivery.PlannedRoot{Path: "charts/shop", Kind: delivery.Helm, Release: "shop"}
	dir := t.TempDir()
	files(t, dir, vendored)
	want, _, err := render.LoadChart(context.Background(), dir, root, vars, &fetcher{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files(t, dir, tt.files)
			fetch := &fetcher{archives: archives}
			chrt, _, err := render.LoadChart(context.Background(), dir, root, vars, fetch)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range chrt.Dependencies() {
				got = append(got, d.Name()+" "+d.Metadata.Version)
			}
			slices.Sort(got)
			if !slices.Equal(got, []string{"common 0.3.0", "metrics 1.0.0", "redis 1.0.0"}) || !slices.Equal(fetch.asked, tt.wantAsked) {
				t.Errorf("LoadChart() = dependencies %v, fetching %v, want common, metrics and redis, fetching %v", got, fetch.asked, tt.wantAsked)
			}
			if digest, wantDigest := helmrelease.ChartDigest(chrt), helmrelease.ChartDigest(want); digest != wantDigest {
				t.Errorf("ChartDigest() = %s, want %s, the chart's with its dependencies vendored", digest, wantDigest)
			}
		})
	}
}

// TestLoadChartVendoredDependencies installs a chart whose charts/ directory holds every dependency as it is, whatever
// its Chart.lock says, as `helm install` does: it fetches nothing and checks no lock.
func TestLoadChartVendoredDependencies(t *testing.T) {
	archives := dependencyArchives(t)
	vendored := with(shop, map[string]string{
		"charts/shop/charts/redis-1.0.0.tgz":               string(archives[redisRef]),
		"charts/shop/charts/metrics-1.0.0.tgz":             string(archives[metricsRef]),
		"charts/shop/charts/common/Chart.yaml":             shop["charts/common/Chart.yaml"],
		"charts/shop/charts/common/templates/_helpers.tpl": shop["charts/common/templates/_helpers.tpl"],
	})
	tests := []struct {
		name  string
		files map[string]string
	}{
		{name: "a Chart.lock out of sync", files: with(vendored, map[string]string{
			"charts/shop/Chart.yaml": strings.Replace(shop["charts/shop/Chart.yaml"], ">=1.0.0 <2.0.0", "1.0.0", 1)})},
		{name: "a repository's alias", files: with(vendored, map[string]string{
			"charts/shop/Chart.yaml": strings.Replace(shop["charts/shop/Chart.yaml"], "https://localhost:8443/charts", `"@bitnami"`, 1)})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files(t, dir, tt.files)
			fetch := &fetcher{}
			chrt, _, err := render.LoadChart(context.Background(), dir, delivery.PlannedRoot{Path: "charts/shop", Kind: delivery.Helm, Release: "shop"}, vars, fetch)
			if err != nil || len(chrt.Dependencies()) != 3 || len(fetch.asked) != 0 {
				t.Fatalf("LoadChart() = %v, fetching %v, want the chart with its three vendored dependencies, fetching nothing", err, fetch.asked)
			}
		})
	}
}

// TestLoadChartDependenciesRefuses refuses a chart whose Chart.lock doesn't lock what its Chart.yaml lists, or whose
// locked dependency names a repository by an alias or none, can't be fetched, or names a directory that isn't the
// commit's or doesn't hold the locked chart.
func TestLoadChartDependenciesRefuses(t *testing.T) {
	tests := []struct {
		name     string
		files    map[string]string
		outside  string
		archives bool
		wantErr  string
	}{
		{name: "a Chart.lock out of sync", files: with(shop, map[string]string{"charts/shop/Chart.yaml": strings.Replace(shop["charts/shop/Chart.yaml"], ">=1.0.0 <2.0.0", "1.0.0", 1)}),
			archives: true, wantErr: "its Chart.lock doesn't lock the dependencies its Chart.yaml lists: update it with `helm dependency update`"},
		{name: "a repository's alias", files: with(shop, map[string]string{"charts/shop/Chart.yaml": strings.Replace(shop["charts/shop/Chart.yaml"], "https://localhost:8443/charts", `"@bitnami"`, 1)}),
			archives: true, wantErr: "dependency redis: it names its repository by an alias"},
		{name: "a dependency the fetcher can't fetch", files: shop,
			wantErr: "dependency redis 1.0.0 of https://localhost:8443/charts: fetching it: no chart redis 1.0.0 of https://localhost:8443/charts"},
		{name: "a directory of another version", files: with(shop, map[string]string{"charts/common/Chart.yaml": "apiVersion: v2\nname: common\nversion: 0.4.0\n"}),
			archives: true, wantErr: "dependency common 0.3.0 of file://../common: charts/common doesn't hold the chart Chart.lock locks"},
		{name: "a file, not a directory", files: with(shop, map[string]string{"charts/common/Chart.yaml": "", "charts/common/templates/_helpers.tpl": "", "charts/common": "x"}),
			archives: true, wantErr: "dependency common 0.3.0 of file://../common: charts/common is not a directory of the commit"},
		{name: "a directory linked outside the repository", files: with(shop, map[string]string{"charts/common/Chart.yaml": "", "charts/common/templates/_helpers.tpl": ""}),
			outside: "charts/common", archives: true, wantErr: "dependency common 0.3.0 of file://../common: charts/common leads outside the repository"},
		{name: "an absolute directory", archives: true, files: map[string]string{
			"charts/shop/Chart.yaml": "apiVersion: v2\nname: shop\nversion: 0.1.0\ndependencies:\n  - name: common\n    version: 0.3.0\n    repository: file:///tmp/common\n",
			"charts/shop/Chart.lock": "dependencies:\n- name: common\n  repository: file:///tmp/common\n  version: 0.3.0\ndigest: sha256:c54ed635d07e22a99c659874ed451e5bc6159d70cb6591a6ab26aec213132920\n",
		}, wantErr: "dependency common 0.3.0 of file:///tmp/common: its path is absolute"},
		{name: "no repository", files: map[string]string{
			"charts/shop/Chart.yaml": "apiVersion: v2\nname: shop\nversion: 0.1.0\ndependencies:\n  - name: local\n    version: 0.1.0\n",
			"charts/shop/Chart.lock": "dependencies:\n- name: local\n  repository: \"\"\n  version: 0.1.0\ndigest: sha256:bf2eeea3d63bdf389b2d3a3f6bc34bcd34b1a5337579d6886ce9d5b35610a5fb\n",
		}, wantErr: "dependency local 0.1.0: it names no repository, so its chart must be in the chart's charts/ directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "repo")
			files(t, dir, tt.files)
			files(t, base, map[string]string{"common/Chart.yaml": shop["charts/common/Chart.yaml"]})
			if tt.outside != "" {
				if err := os.Symlink(filepath.Join(base, "common"), filepath.Join(dir, filepath.FromSlash(tt.outside))); err != nil {
					t.Fatal(err)
				}
			}
			fetch := &fetcher{}
			if tt.archives {
				fetch.archives = dependencyArchives(t)
			}
			root := delivery.PlannedRoot{Path: "charts/shop", Kind: delivery.Helm, Release: "shop"}
			_, _, err := render.LoadChart(context.Background(), dir, root, vars, fetch)
			if wantErr := "helm root charts/shop: " + tt.wantErr; err == nil || !strings.HasPrefix(err.Error(), wantErr) {
				t.Fatalf("LoadChart() = %v, want an error starting %q", err, wantErr)
			}
		})
	}
}
