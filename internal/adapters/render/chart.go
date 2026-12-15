package render

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	chartcommon "helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"

	"cobranch.dev/internal/services/delivery"
)

// LoadChart loads the chart of a planned Helm root from the repository checked out at dir, with the values its
// release installs with: the root's values files in order, then its values, each over what came before, which Helm
// lays over the chart's own; when the root substitutes, vars are expanded in each values file first. Its
// dependencies must be in its charts/ directory: nothing is downloaded.
func LoadChart(ctx context.Context, dir string, root delivery.PlannedRoot, vars map[string]string) (*chart.Chart, map[string]any, error) {
	_, span := tracer.Start(ctx, "render.LoadChart", trace.WithAttributes(
		attribute.String("cobranch.render.dir", root.Path), attribute.String("cobranch.render.release", root.Release)))
	defer span.End()
	chrt, values, err := loadChart(dir, root, vars)
	if err != nil {
		err = fmt.Errorf("helm root %s: %w", root.Path, err)
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
	}
	return chrt, values, err
}

// loadChart is LoadChart without its span.
func loadChart(dir string, root delivery.PlannedRoot, vars map[string]string) (*chart.Chart, map[string]any, error) {
	repo, err := checkout(dir)
	if err != nil {
		return nil, nil, err
	}
	chartDir, err := rootDir(repo, root)
	if err != nil {
		return nil, nil, err
	}
	if !root.Substitute {
		vars = nil
	}
	chrt, err := loader.LoadDir(chartDir)
	if err != nil {
		return nil, nil, fmt.Errorf("loading the chart: %w", err)
	}
	if err := vendored(chrt); err != nil {
		return nil, nil, err
	}
	values, err := chartValues(repo, root, vars)
	if err != nil {
		return nil, nil, err
	}
	return chrt, values, nil
}

// vendored reports a dependency Chart.yaml lists that the chart's charts/ directory lacks.
func vendored(chrt *chart.Chart) error {
	if chrt.Metadata == nil {
		return nil
	}
	for _, dep := range chrt.Metadata.Dependencies {
		if !slices.ContainsFunc(chrt.Dependencies(), func(c *chart.Chart) bool { return c.Name() == dep.Name }) {
			return fmt.Errorf("dependency %s is not in the chart's charts/ directory: vendor it with `helm dependency build`", dep.Name)
		}
	}
	return nil
}

// chartValues merges a root's values files, in order, and then its values, each over what came before.
func chartValues(repo string, root delivery.PlannedRoot, vars map[string]string) (map[string]any, error) {
	values := map[string]any{}
	for _, f := range root.ValuesFiles {
		p, err := inside(repo, f)
		if err != nil {
			return nil, fmt.Errorf("values file: %w", err)
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("values file %s: %w", f, err)
		}
		if content, err = substitute(content, vars, f); err != nil {
			return nil, err
		}
		file, err := chartcommon.ReadValues(content)
		if err != nil {
			return nil, fmt.Errorf("values file %s: %w", f, err)
		}
		values = merge(values, file)
	}
	return merge(values, root.Values), nil
}

// merge lays over onto base, as Helm merges values files: mappings key by key, anything else replaced.
func merge(base, over map[string]any) map[string]any {
	out := maps.Clone(base)
	for k, v := range over {
		if vm, ok := v.(map[string]any); ok {
			if bm, ok := out[k].(map[string]any); ok {
				out[k] = merge(bm, vm)
				continue
			}
		}
		out[k] = v
	}
	return out
}
