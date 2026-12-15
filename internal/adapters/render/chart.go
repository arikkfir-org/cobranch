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

	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/services/delivery"
)

// Fetcher fetches a chart that isn't the commit's, of a chart repository or of an OCI registry, at its version
// exactly: charts.Source in a Helm root's pod.
type Fetcher interface {
	Fetch(ctx context.Context, ref charts.Ref) (charts.Fetched, error)
}

// LoadChart loads the chart of a planned Helm root, with the values its release installs with: the root's values
// files in order, then its values, each over what came before, which Helm lays over the chart's own; when the root
// substitutes, vars are expanded in each values file first. The chart is the commit's, in the repository checked out
// at dir, or for a root that names a chart of a chart repository or a registry the one fetch fetches; the values files
// are the checkout's either way. A chart of the commit's whose charts/ directory lacks dependencies its Chart.lock
// locks gets them as `helm dependency build` would (dependencies); any other must hold its dependencies itself.
func LoadChart(ctx context.Context, dir string, root delivery.PlannedRoot, vars map[string]string, fetch Fetcher) (*chart.Chart, map[string]any, error) {
	ctx, span := tracer.Start(ctx, "render.LoadChart", trace.WithAttributes(attribute.String("cobranch.render.dir", root.Path),
		attribute.String("cobranch.render.chart", root.Chart), attribute.String("cobranch.render.release", root.Release)))
	defer span.End()
	chrt, values, err := loadChart(ctx, dir, root, vars, fetch)
	if err != nil {
		what := root.Path
		if root.Chart != "" {
			what = root.Name
		}
		err = fmt.Errorf("helm root %s: %w", what, err)
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
	}
	return chrt, values, err
}

// loadChart is LoadChart without its span.
func loadChart(ctx context.Context, dir string, root delivery.PlannedRoot, vars map[string]string, fetch Fetcher) (*chart.Chart, map[string]any, error) {
	repo, err := checkout(dir)
	if err != nil {
		return nil, nil, err
	}
	if !root.Substitute {
		vars = nil
	}
	var chrt *chart.Chart
	if root.Chart != "" {
		fetched, err := fetch.Fetch(ctx, charts.Ref{Chart: root.Chart, Repository: root.Repository, Version: root.Version})
		if err != nil {
			return nil, nil, fmt.Errorf("loading the chart: %w", err)
		}
		chrt = fetched.Chart
	} else if chrt, err = commitChart(ctx, repo, root, fetch); err != nil {
		return nil, nil, err
	}
	if err := vendored(chrt, root.Chart != ""); err != nil {
		return nil, nil, err
	}
	values, err := chartValues(repo, root, vars)
	if err != nil {
		return nil, nil, err
	}
	return chrt, values, nil
}

// commitChart loads root's chart from the commit checked out at repo, with the dependencies its Chart.lock locks
// that its charts/ directory lacks.
func commitChart(ctx context.Context, repo string, root delivery.PlannedRoot, fetch Fetcher) (*chart.Chart, error) {
	chartDir, err := rootDir(repo, root)
	if err != nil {
		return nil, err
	}
	chrt, err := loader.LoadDir(chartDir)
	if err != nil {
		return nil, fmt.Errorf("loading the chart: %w", err)
	}
	if err := dependencies(ctx, repo, root.Path, chrt, fetch); err != nil {
		return nil, err
	}
	return chrt, nil
}

// vendored reports a dependency Chart.yaml lists that the chart lacks, as Helm reports one that its charts/ directory
// lacks: one that wasn't fetched could have been locked, and one that was should have been packaged with it.
func vendored(chrt *chart.Chart, fetched bool) error {
	if chrt.Metadata == nil {
		return nil
	}
	for _, dep := range chrt.Metadata.Dependencies {
		switch {
		case slices.ContainsFunc(chrt.Dependencies(), func(c *chart.Chart) bool { return c.Name() == dep.Name }):
		case fetched:
			return fmt.Errorf("dependency %s is not in the chart's charts/ directory, where its archive must hold it", dep.Name)
		default:
			return fmt.Errorf("dependency %s is neither in the chart's charts/ directory nor locked in its Chart.lock: lock it with `helm dependency update`", dep.Name)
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
