package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// checkoutOf is a checkout of a temporary directory, holding files, by path.
func checkoutOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRunRender(t *testing.T) {
	t.Parallel()
	checkout := checkoutOf(t, map[string]string{
		"cobranch.yaml": "delivery:\n  targets:\n    previews:\n      branches: [\"feature/**\"]\n      namespace: shop-${branch.slug}\n    broken:\n      branches: [main]\n      namespace: ${branch}\n" +
			"  roots:\n    - path: deploy\n      substitute: true\n",
		"deploy/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: ${namespace}\ndata:\n  commit: ${commit.short}\n",
	})
	missing, bad := t.TempDir(), checkoutOf(t, map[string]string{"cobranch.yaml": "delivery: [x]\n"})
	flags := []string{"render", "--dir", checkout, "--branch", "feature/Login", "--commit", "3b7d0c4e9f0a"}
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "a render", args: slices.Concat(flags, []string{"--target", "previews"}), wantCode: 0,
			wantStdout: "---\napiVersion: v1\ndata:\n  commit: 3b7d0c4\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: shop-feature-login\n"},
		{name: "main's target", args: slices.Concat(flags, []string{"--target", "staging", "--namespace", "shop-staging"}), wantCode: 0,
			wantStdout: "---\napiVersion: v1\ndata:\n  commit: 3b7d0c4\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: shop-staging\n"},
		{name: "a namespace that isn't one", args: slices.Concat(flags, []string{"--target", "staging", "--namespace", "Shop"}), wantCode: 1,
			wantStderr: "cobranch render: planning: invalid delivery: target staging's namespace \"Shop\" is not a DNS label: 1 to 63 lowercase letters, digits and '-'\n"},
		{name: "no target", args: flags, wantCode: 2, wantStderr: renderUsage + "\n"},
		{name: "a branch and a tag", args: slices.Concat(flags, []string{"--target", "previews", "--tag", "v1.2.3"}), wantCode: 2, wantStderr: renderUsage + "\n"},
		{name: "neither a branch nor a tag", args: []string{"render", "--dir", checkout, "--target", "previews", "--commit", "abc"}, wantCode: 2,
			wantStderr: renderUsage + "\n"},
		{name: "no flags", args: []string{"render"}, wantCode: 2, wantStderr: renderUsage + "\n"},
		{name: "an unknown flag", args: slices.Concat(flags, []string{"--target", "previews", "--context", "prod"}), wantCode: 2, wantStderr: renderUsage + "\n"},
		{name: "an argument", args: slices.Concat(flags, []string{"--target", "previews", "deploy"}), wantCode: 2, wantStderr: renderUsage + "\n"},
		{name: "a target the file lacks", args: slices.Concat(flags, []string{"--target", "staging"}), wantCode: 1,
			wantStderr: "cobranch render: planning: invalid delivery: no target staging: give the environment's namespace, or name a target the checkout declares\n"},
		{name: "a target's namespace that isn't one", args: slices.Concat(flags, []string{"--target", "broken"}), wantCode: 1,
			wantStderr: "cobranch render: planning: invalid delivery: target broken's namespace \"feature/Login\" is not a DNS label: 1 to 63 lowercase letters, digits and '-'\n"},
		{name: "no settings, for main's target", args: []string{"render", "--dir", missing, "--target", "t", "--namespace", "shop", "--branch", "main",
			"--commit", "abc"}, wantCode: 0},
		{name: "no settings", args: []string{"render", "--dir", missing, "--target", "t", "--branch", "main", "--commit", "abc"}, wantCode: 1,
			wantStderr: "cobranch render: planning: invalid delivery: no target t: give the environment's namespace, or name a target the checkout declares\n"},
		{name: "settings that don't parse", args: []string{"render", "--dir", bad, "--target", "t", "--branch", "main", "--commit", "abc"}, wantCode: 1,
			wantStderr: "cobranch render: parsing: /cobranch.yaml: line 1: delivery must be a mapping\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), variables{}.lookup, tt.args, &stdout, &stderr); got != tt.wantCode {
				t.Errorf("run(%q) = %d, want %d", tt.args, got, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout {
				t.Errorf("run(%q) stdout = %q, want %q", tt.args, stdout.String(), tt.wantStdout)
			}
			if stderr.String() != tt.wantStderr {
				t.Errorf("run(%q) stderr = %q, want %q", tt.args, stderr.String(), tt.wantStderr)
			}
		})
	}
}

// TestRunRenderRoot renders one root of an environment's, as the pod of that root does, whatever the commit's other
// roots need.
func TestRunRenderRoot(t *testing.T) {
	t.Parallel()
	checkout := checkoutOf(t, map[string]string{
		"cobranch.yaml": "delivery:\n  roots:\n    terraform:\n      cloud: {path: infra}\n    manifests:\n" +
			"      app: {path: deploy, dependsOn: [cloud]}\n      extra: {path: extra}\n    helm:\n      web: {path: chart}\n",
		"deploy/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n",
		"extra/cm.yaml":  "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: extra\n",
	})
	flags := []string{"render", "--dir", checkout, "--branch", "main", "--commit", "3b7d0c4e9f0a", "--target", "production", "--namespace", "shop"}
	tests := []struct {
		name       string
		root       string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "one of the roots", root: "app", wantStdout: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n"},
		{name: "a root the commit doesn't declare", root: "chart", wantCode: 1,
			wantStderr: "cobranch render: planning: invalid delivery: target production delivers no root chart in this commit's /cobranch.yaml\n"},
		{name: "a Helm root", root: "web", wantCode: 1,
			wantStderr: "cobranch render: planning: root web is a Helm root, which installs as a release and renders nothing\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), variables{}.lookup, append(slices.Clone(flags), "--root", tt.root), &stdout, &stderr); got != tt.wantCode {
				t.Errorf("run() = %d, want %d", got, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("run() printed %q and %q, want %q and %q", stdout.String(), stderr.String(), tt.wantStdout, tt.wantStderr)
			}
		})
	}
}

// TestRunRenderTag renders a root of an environment that delivers tags, as its pod does, with the tag delivered.
func TestRunRenderTag(t *testing.T) {
	t.Parallel()
	checkout := checkoutOf(t, map[string]string{
		"cobranch.yaml": "delivery:\n  roots:\n    manifests:\n      app: {path: deploy, substitute: true, environments: [release]}\n" +
			"  environments:\n    release:\n      tags: [\"v*\"]\n",
		"deploy/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\ndata:\n  version: ${tag}\n",
	})
	args := []string{"render", "--dir", checkout, "--tag", "v1.2.3", "--commit", "3b7d0c4e9f0a", "--target", "release", "--namespace", "shop", "--root", "app"}
	var stdout, stderr bytes.Buffer
	want := "---\napiVersion: v1\ndata:\n  version: v1.2.3\nkind: ConfigMap\nmetadata:\n  name: settings\n"
	if got := run(context.Background(), variables{}.lookup, args, &stdout, &stderr); got != 0 || stdout.String() != want {
		t.Errorf("run() = %d, printing %q and %q, want 0 and %q", got, stdout.String(), stderr.String(), want)
	}
}

// TestRunRenderUploads posts the render to its delivery with its token, as a render pod does, and prints none of it.
func TestRunRenderUploads(t *testing.T) {
	t.Parallel()
	checkout := checkoutOf(t, map[string]string{"cobranch.yaml": "delivery:\n  roots:\n    - path: deploy\n",
		"deploy/cm.yaml": "apiVersion: v1\nkind: Secret\nmetadata:\n  name: keys\n"})
	tests := []struct {
		name                   string
		status                 int
		body                   string
		wantCode               int
		wantStdout, wantStderr string
	}{
		{name: "kept", status: http.StatusCreated, wantStdout: "Uploaded the render, 55 bytes.\n"},
		{name: "a delivery that no longer renders", status: http.StatusConflict, wantCode: 1,
			body:       `{"title":"Conflict","detail":"delivery #7 doesn't render"}`,
			wantStderr: "cobranch render: uploading the render: 409 Conflict: Conflict: delivery #7 doesn't render\n"},
		{name: "a server that says nothing more", status: http.StatusBadGateway, wantCode: 1,
			wantStderr: "cobranch render: uploading the render: 502 Bad Gateway\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body) // the test reads what it can
				got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Content-Type")+" "+string(body))
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body) // the client reads what it can
			}))
			defer srv.Close()
			env := variables{"COBRANCH_UPLOAD_URL": srv.URL + "/v1/orgs/acme/repos/site/deliveries/7/manifests", "COBRANCH_TOKEN": "cbd_token"}
			var stdout, stderr bytes.Buffer
			args := []string{"render", "--dir", checkout, "--target", "preview", "--namespace", "shop", "--branch", "main", "--commit", "abc"}
			if code := run(context.Background(), env.lookup, args, &stdout, &stderr); code != tt.wantCode {
				t.Errorf("run() = %d, want %d", code, tt.wantCode)
			}
			want := []string{"POST /v1/orgs/acme/repos/site/deliveries/7/manifests Bearer cbd_token application/yaml " +
				"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: keys\n"}
			if !slices.Equal(got, want) {
				t.Errorf("requests = %q, want %q", got, want)
			}
			if stdout.String() != tt.wantStdout || stderr.String() != tt.wantStderr {
				t.Errorf("stdout = %q, stderr = %q, want %q and %q", stdout.String(), stderr.String(), tt.wantStdout, tt.wantStderr)
			}
		})
	}
}
