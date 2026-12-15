package render_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/render"
	"cobranch.dev/internal/services/delivery"
)

// TestLoadChart loads a Helm root's chart from the checkout, its vendored charts with it, and the values its release
// installs with: its values files in order, with the variables expanded when the root substitutes, then its values.
func TestLoadChart(t *testing.T) {
	tests := []struct {
		name       string
		root       delivery.PlannedRoot
		wantValues map[string]any
	}{
		{name: "values files substituted, then values", root: delivery.PlannedRoot{Path: "chart", Kind: delivery.Helm, Release: "shop",
			ValuesFiles: []string{"chart/values-previews.yaml"}, Values: map[string]any{"image": map[string]any{"tag": "3b7d0c4"}}, Substitute: true},
			wantValues: map[string]any{"replicas": float64(2), "host": "feature-login.example.com", "image": map[string]any{"tag": "3b7d0c4"}}},
		{name: "values files left as they are", root: delivery.PlannedRoot{Path: "chart", Kind: delivery.Helm, Release: "shop",
			ValuesFiles: []string{"chart/values-previews.yaml"}},
			wantValues: map[string]any{"replicas": float64(2), "host": "${branch.slug}.example.com"}},
		{name: "neither", root: delivery.PlannedRoot{Path: "chart", Kind: delivery.Helm, Release: "shop"}, wantValues: map[string]any{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files(t, dir, chart)
			chrt, values, err := render.LoadChart(context.Background(), dir, tt.root, vars)
			if err != nil {
				t.Fatal(err)
			}
			if chrt.Name() != "shop" || len(chrt.Dependencies()) != 1 || chrt.Dependencies()[0].Name() != "cache" || len(chrt.CRDObjects()) != 1 {
				t.Errorf("LoadChart() = chart %s with %d dependencies and %d CRDs, want shop with cache and its CRD", chrt.Name(),
					len(chrt.Dependencies()), len(chrt.CRDObjects()))
			}
			if !reflect.DeepEqual(normalized(t, values), tt.wantValues) {
				t.Errorf("LoadChart() values = %#v, want %#v", values, tt.wantValues)
			}
		})
	}
}

// normalized is values with each number a float64, as YAML's integers and JSON's numbers compare.
func normalized(t *testing.T, values map[string]any) map[string]any {
	t.Helper()
	out := map[string]any{}
	for k, v := range values {
		switch v := v.(type) {
		case int:
			out[k] = float64(v)
		case int64:
			out[k] = float64(v)
		case float64:
			out[k] = v
		case map[string]any:
			out[k] = normalized(t, v)
		default:
			out[k] = v
		}
	}
	return out
}

// TestLoadChartRefuses refuses a chart that leaves the repository, reads a values file that does, or lacks a file
// or a dependency it needs.
func TestLoadChartRefuses(t *testing.T) {
	chartFile := map[string]string{"c/Chart.yaml": "apiVersion: v2\nname: c\nversion: 0.1.0\n"}
	tests := []struct {
		name    string
		files   map[string]string
		links   map[string]string
		root    delivery.PlannedRoot
		wantErr string
	}{
		{name: "a chart's template linked outside", files: chartFile, links: map[string]string{"c/templates/x.yaml": "secret.yaml"},
			root: delivery.PlannedRoot{Path: "c", Kind: delivery.Helm, Release: "c"}, wantErr: "helm root c: reading c: c/templates/x.yaml leads outside the repository"},
		{name: "a values file linked outside", files: chartFile, links: map[string]string{"v.yaml": "secret.yaml"},
			root: delivery.PlannedRoot{Path: "c", Kind: delivery.Helm, Release: "c", ValuesFiles: []string{"v.yaml"}}, wantErr: "helm root c: values file: v.yaml leads outside the repository"},
		{name: "a missing values file", files: chartFile, root: delivery.PlannedRoot{Path: "c", Kind: delivery.Helm, Release: "c", ValuesFiles: []string{"c/nope.yaml"}},
			wantErr: "helm root c: values file: c/nope.yaml: no such file or directory"},
		{name: "a dependency not vendored", files: map[string]string{"c/Chart.yaml": "apiVersion: v2\nname: c\nversion: 0.1.0\ndependencies:\n  - name: redis\n    version: 1.0.0\n    repository: https://charts.example.com\n"},
			root: delivery.PlannedRoot{Path: "c", Kind: delivery.Helm, Release: "c"}, wantErr: "helm root c: dependency redis is not in the chart's charts/ directory"},
		{name: "not a chart", files: map[string]string{"c/x.yaml": "a: b\n"}, root: delivery.PlannedRoot{Path: "c", Kind: delivery.Helm, Release: "c"},
			wantErr: "helm root c: loading the chart: "},
		{name: "a missing directory", root: delivery.PlannedRoot{Path: "nope", Kind: delivery.Helm, Release: "nope"}, wantErr: "helm root nope: nope: "},
	}
	outside := t.TempDir()
	files(t, outside, map[string]string{"secret.yaml": "a: b\n"})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			files(t, dir, tt.files)
			for name, target := range tt.links {
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(outside, target), p); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := render.LoadChart(context.Background(), dir, tt.root, vars)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("LoadChart() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}
