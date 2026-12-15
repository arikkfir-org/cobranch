package helmrelease_test

import (
	"testing"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"

	"cobranch.dev/internal/adapters/helmrelease"
)

// TestChartDigest digests a chart by its files, whatever order the loader read them in, and tells charts that differ
// in a file's name or content apart.
func TestChartDigest(t *testing.T) {
	file := func(name, data string) *common.File { return &common.File{Name: name, Data: []byte(data)} }
	base := &chart.Chart{Raw: []*common.File{file("Chart.yaml", "name: web"), file("templates/a.yaml", "a")}}
	tests := []struct {
		name  string
		chart *chart.Chart
		same  bool
	}{
		{name: "the same files in another order", chart: &chart.Chart{Raw: []*common.File{file("templates/a.yaml", "a"), file("Chart.yaml", "name: web")}}, same: true},
		{name: "a file's content changed", chart: &chart.Chart{Raw: []*common.File{file("Chart.yaml", "name: web"), file("templates/a.yaml", "b")}}},
		{name: "a file renamed", chart: &chart.Chart{Raw: []*common.File{file("Chart.yaml", "name: web"), file("templates/b.yaml", "a")}}},
		{name: "content moved across files", chart: &chart.Chart{Raw: []*common.File{file("Chart.yaml", "name: webtemplates/a.yaml"), file("", "a")}}},
		{name: "a file added", chart: &chart.Chart{Raw: []*common.File{file("Chart.yaml", "name: web"), file("templates/a.yaml", "a"), file("charts/c/Chart.yaml", "")}}},
	}
	want := helmrelease.ChartDigest(base)
	if len(want) != 32 {
		t.Fatalf("ChartDigest() = %q, want 32 hex digits, which a label's value holds", want)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := helmrelease.ChartDigest(tt.chart); (got == want) != tt.same {
				t.Errorf("ChartDigest() = %s, base's %s, want them the same: %t", got, want, tt.same)
			}
		})
	}
}

// TestValuesDigest digests values by what they hold, whatever order their keys came in, none as nothing.
func TestValuesDigest(t *testing.T) {
	base := map[string]any{"image": map[string]any{"tag": "1", "repository": "web"}, "replicas": 2}
	tests := []struct {
		name   string
		values map[string]any
		same   bool
	}{
		{name: "the same values", values: map[string]any{"replicas": 2, "image": map[string]any{"repository": "web", "tag": "1"}}, same: true},
		{name: "a value changed", values: map[string]any{"replicas": 3, "image": map[string]any{"repository": "web", "tag": "1"}}},
		{name: "a value added", values: map[string]any{"replicas": 2, "image": map[string]any{"repository": "web", "tag": "1"}, "debug": true}},
	}
	want := helmrelease.ValuesDigest(base)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := helmrelease.ValuesDigest(tt.values); (got == want) != tt.same {
				t.Errorf("ValuesDigest() = %s, base's %s, want them the same: %t", got, want, tt.same)
			}
		})
	}
	if helmrelease.ValuesDigest(nil) != helmrelease.ValuesDigest(map[string]any{}) {
		t.Error("ValuesDigest(nil) differs from no values'")
	}
}
