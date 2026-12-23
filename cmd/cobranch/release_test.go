package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/code"
)

// TestRunReleaseUsage refuses a command line `cobranch release` doesn't take, with its usage.
func TestRunReleaseUsage(t *testing.T) {
	t.Parallel()
	install := []string{"release", "--target", "production", "--namespace", "shop", "--branch", "main", "--commit", "abc", "--root", "web"}
	uninstall := []string{"release", "--uninstall", "--root", "web", "--release", "web", "--release-namespace", "shop", "--timeout", "5m"}
	tests := []struct {
		name string
		args []string
	}{
		{name: "no flags", args: []string{"release"}},
		{name: "no root", args: slices.DeleteFunc(slices.Clone(install), func(a string) bool { return a == "--root" || a == "web" })},
		{name: "no namespace", args: []string{"release", "--target", "production", "--branch", "main", "--commit", "abc", "--root", "web"}},
		{name: "a branch and a tag", args: slices.Concat(install, []string{"--tag", "v1.2.3"})},
		{name: "neither a branch nor a tag", args: []string{"release", "--target", "production", "--namespace", "shop", "--commit", "abc", "--root", "web"}},
		{name: "a revision and adopting", args: slices.Concat(install, []string{"--revision", "2", "--adopt"})},
		{name: "a negative revision", args: slices.Concat(install, []string{"--revision", "-1"})},
		{name: "an uninstall without its release", args: []string{"release", "--uninstall", "--root", "web", "--timeout", "5m"}},
		{name: "an uninstall without a timeout", args: uninstall[:len(uninstall)-2]},
		{name: "an argument", args: slices.Concat(install, []string{"chart"})},
		{name: "an unknown flag", args: slices.Concat(install, []string{"--kube-version", "v1.33.0"})},
		{name: "an earlier stop that is no time", args: slices.Concat(install, []string{"--earlier-stopped-by", "yesterday"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), variables{}.lookup, tt.args, &stdout, &stderr); got != 2 || stderr.String() != releaseUsage+"\n" {
				t.Errorf("run(%q) = %d, printing %q, want 2 and the usage", tt.args, got, stderr.String())
			}
		})
	}
}

// TestParseReleaseFlags reads when the release's earlier Helm roots could last have reached the cluster, to the
// nanosecond the controller writes.
func TestParseReleaseFlags(t *testing.T) {
	t.Parallel()
	args := []string{"--target", "production", "--namespace", "shop", "--branch", "main", "--commit", "abc", "--root", "web",
		"--revision", "3", "--earlier-stopped-by", "2026-12-15T22:21:19.123456789Z"}
	f, err := parseReleaseFlags(args)
	if want := time.Date(2026, 12, 15, 22, 21, 19, 123456789, time.UTC); err != nil || !f.earlierStoppedBy.Equal(want) || f.revision != 3 {
		t.Errorf("parseReleaseFlags() = %+v, %v, want revision 3, stopped by %s", f, err, want)
	}
}

// TestRunReleaseConfiguration fails without the variables a Helm root's pod gets, before it reaches any cluster.
func TestRunReleaseConfiguration(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	args := []string{"release", "--uninstall", "--root", "web", "--release", "web", "--release-namespace", "shop", "--timeout", "5m"}
	if got := run(context.Background(), variables{}.lookup, args, &stdout, &stderr); got != 1 || !strings.HasPrefix(stderr.String(), "cobranch release: configuring: ") {
		t.Errorf("run() = %d, printing %q, want 1 and its configuration's problem", got, stderr.String())
	}
}

// TestPlanRelease plans the Helm root a pod names as the controller planned it: an environment's by its name, and a
// root of a file that declares targets by its place in the file, whether the environment's target declares it as an
// environment or not.
func TestPlanRelease(t *testing.T) {
	t.Parallel()
	environments := "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n    helm:\n      web: {path: charts/web, release: shop, namespace: shop-web, timeout: 2m}\n"
	targets := "delivery:\n  targets:\n    production:\n      branches: [main]\n      namespace: shop\n  roots:\n    - path: deploy\n" +
		"    - path: charts/web\n      helm: {values: {tag: \"${commit.short}\"}}\n    - path: charts/admin\n      targets: [staging]\n      helm: {}\n"
	tests := []struct {
		name, file, root string
		wantRelease      string
		wantNamespace    string
		wantTimeout      time.Duration
		wantValues       map[string]any
		wantErr          string
	}{
		{name: "an environment's root", file: environments, root: "web", wantRelease: "shop", wantNamespace: "shop-web", wantTimeout: 2 * time.Minute},
		{name: "a target's root, by its place", file: targets, root: "2", wantRelease: "web", wantNamespace: "shop", wantTimeout: code.DefaultHelmTimeout,
			wantValues: map[string]any{"tag": "3b7d0c4"}},
		{name: "a root that names another target, of an environment's target", file: targets, root: "3", wantRelease: "admin", wantNamespace: "shop",
			wantTimeout: code.DefaultHelmTimeout},
		{name: "a root the file lacks", file: targets, root: "4", wantErr: "planning root 4: invalid delivery: target production delivers no root 4"},
		{name: "an environment's root the file lacks", file: environments, root: "admin", wantErr: "target production delivers no root admin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := checkoutDelivery(checkoutOf(t, map[string]string{"cobranch.yaml": tt.file}))
			if err != nil {
				t.Fatal(err)
			}
			f := releaseFlags{target: "production", namespace: "shop", branch: "main", commit: "3b7d0c4e9f0a", root: tt.root}
			plan, err := planRelease(d.Roots, f)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("planRelease() = %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			r := plan.Roots[0]
			if r.Release != tt.wantRelease || r.ReleaseNamespace != tt.wantNamespace || r.Timeout != tt.wantTimeout || !equalValues(r.Values, tt.wantValues) {
				t.Errorf("planRelease() = release %s in %s, waiting %s, values %v, want %s in %s, %s, %v", r.Release, r.ReleaseNamespace, r.Timeout,
					r.Values, tt.wantRelease, tt.wantNamespace, tt.wantTimeout, tt.wantValues)
			}
		})
	}
}

// equalValues reports whether got holds what want does, with no values as none.
func equalValues(got, want map[string]any) bool {
	if len(got) == 0 || len(want) == 0 {
		return len(got) == len(want)
	}
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return len(got) == len(want)
}
