package code_test

import (
	"errors"
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
)

// chartRoots is a file's roots up to a Helm root named proxy, whose keys follow.
const chartRoots = "delivery:\n  roots:\n    helm:\n      proxy:\n"

// chartCase is a file with a Helm root named proxy, and the root ParseSettings reads from it or the error it refuses
// it with.
type chartCase struct {
	name     string
	settings string
	want     *code.HelmRoot
	wantErr  string
}

// TestParseSettingsCharts reads a Helm root that names a chart of a chart repository or of a registry, at its exact
// version, and refuses one whose chart, repository or version Cobranch can't fetch, or that also names a path.
func TestParseSettingsCharts(t *testing.T) {
	const roots = chartRoots
	parseCharts(t, []chartCase{
		{name: "a chart repository's", settings: roots + "        chart: traefik\n        repository: https://traefik.github.io/charts\n        version: 42.0.0\n        valuesFiles: [deploy/traefik.yaml]\n",
			want: &code.HelmRoot{Chart: "traefik", Repository: "https://traefik.github.io/charts", Version: "42.0.0", ValuesFiles: []string{"deploy/traefik.yaml"}}},
		{name: "a registry's", settings: roots + "        chart: oci://ghcr.io/example/charts/proxy\n        version: v1.21.2-rc.1+build.5\n        release: edge\n",
			want: &code.HelmRoot{Chart: "oci://ghcr.io/example/charts/proxy", Version: "v1.21.2-rc.1+build.5", Release: "edge"}},
		{name: "a registry's on a port", settings: roots + "        chart: oci://registry.example.com:5000/proxy\n        version: 1.0.0\n",
			want: &code.HelmRoot{Chart: "oci://registry.example.com:5000/proxy", Version: "1.0.0"}},
		{name: "a chart and a path", settings: roots + "        path: deploy/chart\n        chart: traefik\n        repository: https://traefik.github.io/charts\n        version: 42.0.0\n",
			wantErr: "/cobranch.yaml: line 6: proxy takes a path or a chart, not both"},
		{name: "a repository without a chart", settings: roots + "        path: deploy/chart\n        repository: https://traefik.github.io/charts\n",
			wantErr: "/cobranch.yaml: line 6: proxy has no chart, and a chart of the commit has its own version and needs no repository"},
		{name: "a version without a chart", settings: roots + "        path: deploy/chart\n        version: 1.0.0\n",
			wantErr: "/cobranch.yaml: line 6: proxy has no chart, and a chart of the commit has its own version and needs no repository"},
		{name: "a chart without its repository", settings: roots + "        chart: traefik\n        version: 42.0.0\n",
			wantErr: "/cobranch.yaml: line 5: proxy needs the repository its chart is in, such as https://charts.example.com"},
		{name: "a registry's chart with a repository", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        repository: https://charts.example.com\n        version: 1.0.0\n",
			wantErr: "/cobranch.yaml: line 6: a chart's oci:// address names its registry: proxy takes no repository"},
		{name: "a chart without its version", settings: roots + "        chart: oci://ghcr.io/example/proxy\n",
			wantErr: "/cobranch.yaml: line 5: proxy needs its chart's version"},
		{name: "a version YAML reads as a number", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        version: 1.0\n", wantErr: "/cobranch.yaml: line 6: " + versionMessage},
		{name: "a registry's chart with a tag", settings: roots + "        chart: oci://ghcr.io/example/proxy:1.0.0\n        version: 1.0.0\n", wantErr: "/cobranch.yaml: line 5: " + chartMessage},
		{name: "a chart's name with a slash", settings: roots + "        chart: traefik/traefik\n        repository: https://traefik.github.io/charts\n        version: 42.0.0\n",
			wantErr: "/cobranch.yaml: line 5: " + chartMessage},
		{name: "a chart with a variable", settings: roots + "        chart: oci://ghcr.io/example/${environment}\n        version: 1.0.0\n",
			wantErr: "/cobranch.yaml: line 5: " + chartMessage + "; it takes no variables"},
		{name: "a plain http repository", settings: roots + "        chart: traefik\n        repository: http://traefik.github.io/charts\n        version: 42.0.0\n",
			wantErr: "/cobranch.yaml: line 6: " + repositoryMessage},
		{name: "a repository with credentials", settings: roots + "        chart: traefik\n        repository: https://me:secret@charts.example.com\n        version: 42.0.0\n",
			wantErr: "/cobranch.yaml: line 6: " + repositoryMessage},
	})
}

// TestParseSettingsChartRanges reads a Helm root whose chart's version is a range of versions as Helm reads one, and
// refuses a version that is neither a version nor a range.
func TestParseSettingsChartRanges(t *testing.T) {
	const roots = chartRoots
	parseCharts(t, []chartCase{
		{name: "a caret range", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        version: ^1.0.0\n",
			want: &code.HelmRoot{Chart: "oci://ghcr.io/example/proxy", Version: "^1.0.0"}},
		{name: "a range of prereleases", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        version: \">=0.0.0-0 <0.0.0\"\n",
			want: &code.HelmRoot{Chart: "oci://ghcr.io/example/proxy", Version: ">=0.0.0-0 <0.0.0"}},
		{name: "a tilde range", settings: roots + "        chart: traefik\n        repository: https://traefik.github.io/charts\n        version: ~42.0.1\n",
			want: &code.HelmRoot{Chart: "traefik", Repository: "https://traefik.github.io/charts", Version: "~42.0.1"}},
		{name: "a wildcard range", settings: roots + "        chart: traefik\n        repository: https://traefik.github.io/charts\n        version: 42.0.x\n",
			want: &code.HelmRoot{Chart: "traefik", Repository: "https://traefik.github.io/charts", Version: "42.0.x"}},
		{name: "a version that is neither", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        version: latest\n", wantErr: "/cobranch.yaml: line 6: " + versionMessage},
		{name: "a range with a variable", settings: roots + "        chart: oci://ghcr.io/example/proxy\n        version: \">=${branch}\"\n",
			wantErr: "/cobranch.yaml: line 6: " + versionMessage + "; it takes no variables"},
	})
}

// parseCharts checks what ParseSettings reads, or refuses, from each case's file.
func parseCharts(t *testing.T, tests []chartCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := []code.Root{{Name: "proxy", Helm: tt.want}}
			if got := settings.Delivery.Roots; !reflect.DeepEqual(got, want) {
				t.Errorf("ParseSettings().Delivery.Roots = %+v, want %+v", got, want)
			}
		})
	}
}

// The messages of a chart's address Cobranch can't read.
const (
	chartMessage = "chart must be a chart's name in repository, such as traefik, or a chart's oci://host/path/name in a " +
		"registry, without a tag or digest: version names its version"
	repositoryMessage = "repository must be a chart repository's https:// address, without credentials: Cobranch fetches " +
		"public charts only, over TLS, which a plain http:// address would let anyone on the way change"
	versionMessage = "version must be the chart's exact version, such as 42.0.0 or v1.21.2, or a range of versions as " +
		"Helm reads one, such as ^1.2 or >=1.2.0 <2.0.0, quoted where YAML would read a number"
)

// TestIsVersionRange tells a range of versions from one exact version, as a Helm root names its chart's.
func TestIsVersionRange(t *testing.T) {
	tests := []struct {
		version string
		want    bool
	}{
		{version: "42.0.0"}, {version: "v1.21.2"}, {version: "0.0.0-main.1860.gee5666a"}, {version: "1.2.3+build.5"},
		{version: "^1.2", want: true}, {version: "~1.2.3", want: true}, {version: "1.2.x", want: true}, {version: "1.2", want: true},
		{version: ">=0.0.0-0 <0.0.0", want: true}, {version: "=1.2.3", want: true},
	}
	for _, tt := range tests {
		if got := code.IsVersionRange(tt.version); got != tt.want {
			t.Errorf("IsVersionRange(%q) = %v, want %v", tt.version, got, tt.want)
		}
	}
}
