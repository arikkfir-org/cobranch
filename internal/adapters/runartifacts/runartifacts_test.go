package runartifacts

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// tree makes a directory of files: a name ending in / is a directory, one holding -> a link, one ending in | a pipe,
// any other a file.
func tree(t *testing.T, entries ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, e := range entries {
		name, target, link := strings.Cut(e, "->")
		at := filepath.Join(dir, name)
		var err error
		switch {
		case link:
			err = os.Symlink(target, at)
		case strings.HasSuffix(name, "/"):
			err = os.MkdirAll(at, 0o755)
		case strings.HasSuffix(name, "|"):
			err = syscall.Mkfifo(strings.TrimSuffix(at, "|"), 0o644)
		default:
			err = os.WriteFile(at, []byte("content of "+name), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// listing names an archive's entries, each link with its target.
func listing(t *testing.T, archived []byte) []string {
	t.Helper()
	var names []string
	for r := tar.NewReader(bytes.NewReader(archived)); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		name := h.Name
		if h.Typeflag == tar.TypeSymlink {
			name += "->" + h.Linkname
		}
		if content, _ := io.ReadAll(r); h.Typeflag == tar.TypeReg && string(content) != "content of "+h.Name {
			t.Errorf("%s holds %q", h.Name, content)
		}
		names = append(names, name)
	}
}

func TestArchive(t *testing.T) {
	outside := tree(t, "secret")
	tests := []struct {
		name    string
		entries []string
		// workspace archives a directory of the workspace, not a volume.
		workspace bool
		want      []string
		wantErr   string
	}{
		{name: "empty"},
		{name: "only the file system's own", entries: []string{"lost+found/", "lost+found/x"}},
		{name: "a file named as the file system's own", entries: []string{"a", "lost+found", "z"}, want: []string{"a", "lost+found", "z"}},
		{name: "the workspace's lost+found is the commit's", entries: []string{"lost+found/", "lost+found/x"}, workspace: true,
			want: []string{"lost+found/", "lost+found/x"}},
		{name: "files and directories", entries: []string{"a", "lib/", "lib/b", "lib/deep/", "lib/deep/c"},
			want: []string{"a", "lib/", "lib/b", "lib/deep/", "lib/deep/c"}},
		{name: "links, kept as links", entries: []string{"a", "bin/", "bin/a->../a", "out->" + outside + "/secret"},
			want: []string{"a", "bin/", "bin/a->../a", "out->" + outside + "/secret"}},
		{name: "a link to a directory outside, not followed", entries: []string{"out->" + outside}, want: []string{"out->" + outside}},
		{name: "a pipe", entries: []string{"a", "pipe|"}, wantErr: "archiving its directory: pipe is no file, directory or link"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tree(t, tt.entries...)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			var archived bytes.Buffer
			entries, err := archive(&archived, root, !tt.workspace)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("archive() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			// The directory itself comes first, for its owner and mode, and isn't counted.
			if got := listing(t, archived.Bytes()); err != nil || entries != len(tt.want) || !slices.Equal(got, append([]string{"./"}, tt.want...)) {
				t.Errorf("archive() = %d entries %v, %v, want %v", entries, got, err, tt.want)
			}
		})
	}
}

// server is Cobranch's REST API and, at /store, an object store: it registers artifacts and takes their archives.
type server struct {
	// signs is whether registering answers the store's URL; refuses makes registering fail, and full fail for a limit.
	signs, refuses, full bool
	// store is the object store's URL, when it isn't this server.
	store string
	// uploads are the registrations, and the requests that put an archive: where, with what token, and how many
	// entries it holds.
	uploads []string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && s.full:
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"limit.run_artifacts","detail":"This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB."}`)
	case r.Method == http.MethodPost && s.refuses:
		http.Error(w, `{"title":"Not found"}`, http.StatusNotFound)
	case r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.uploads = append(s.uploads, fmt.Sprintf("registered %v of %v bytes", body["name"], body["sizeBytes"]))
		answer := map[string]string{}
		if s.signs {
			answer["uploadURL"] = cmp.Or(s.store, "http://"+r.Host) + "/store/" + body["name"].(string)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(answer)
	case r.Method == http.MethodPut:
		archived, _ := io.ReadAll(r.Body)
		entries := 0
		for tr := tar.NewReader(bytes.NewReader(archived)); ; entries++ {
			if _, err := tr.Next(); err != nil {
				break
			}
		}
		sized := int64(len(archived)) == r.ContentLength
		s.uploads = append(s.uploads, strings.Join([]string{r.URL.Path, r.Header.Get("Authorization"), string(rune('0' + entries)), map[bool]string{true: "whole"}[sized]}, " "))
		w.WriteHeader(http.StatusNoContent)
	}
}

func TestKeep(t *testing.T) {
	dir := t.TempDir()
	for name, entries := range map[string][]string{"dist": {"a", "lib/", "lib/b"}, "empty": nil} {
		if err := os.Rename(tree(t, entries...), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	runKeep(t, dir, "", []keepTest{
		{name: "through the API", artifacts: []jobs.Artifact{{Name: "dist", SaveOnFailures: true, Required: true}},
			wantUploads: []string{"registered dist of 4096 bytes", "/runs/7/artifacts/dist/content Bearer cbr_token 4 whole"},
			wantLog:     "kept artifact dist, 4096 bytes\n"},
		{name: "to the store, without the token", server: server{signs: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			wantUploads: []string{"registered dist of 4096 bytes", "/store/dist  4 whole"}, wantLog: "kept artifact dist, 4096 bytes\n"},
		{name: "an empty directory that isn't required", artifacts: []jobs.Artifact{{Name: "empty"}, {Name: "dist"}},
			wantUploads: []string{"registered dist of 4096 bytes", "/runs/7/artifacts/dist/content Bearer cbr_token 4 whole"},
			wantLog:     "skipped artifact empty: its directory is empty\nkept artifact dist, 4096 bytes\n"},
		{name: "an empty directory that is required, and the rest kept", artifacts: []jobs.Artifact{{Name: "empty", Required: true}, {Name: "dist"}},
			wantErr:     "artifact empty wasn't kept: its directory is empty",
			wantUploads: []string{"registered dist of 4096 bytes", "/runs/7/artifacts/dist/content Bearer cbr_token 4 whole"},
			wantLog:     "artifact empty wasn't kept: its directory is empty\nkept artifact dist, 4096 bytes\n"},
		{name: "a directory that isn't there", artifacts: []jobs.Artifact{{Name: "none", Required: true}},
			wantErr: "artifact none wasn't kept: opening its directory: open " + filepath.Join(dir, "none") + ": no such file or directory"},
		{name: "refused", server: server{refuses: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}, {Name: "empty", Required: true}},
			wantErr: "artifact dist wasn't kept: registering it: 404 Not Found: {\"title\":\"Not found\"}; artifact empty wasn't kept: its directory is empty",
			wantLog: "artifact dist wasn't kept: registering it: 404 Not Found: {\"title\":\"Not found\"}\nartifact empty wasn't kept: its directory is empty\n"},
		{name: "no room under a limit", server: server{full: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			wantErr: "artifact dist wasn't kept: registering it: 409 Conflict: This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB.",
			wantLog: "artifact dist wasn't kept: registering it: 409 Conflict: This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB.\n"},
		{name: "refused, and not required", server: server{refuses: true}, artifacts: []jobs.Artifact{{Name: "dist"}},
			wantLog: "skipped artifact dist: registering it: 404 Not Found: {\"title\":\"Not found\"}\n"},
	})
}

// TestKeepInWorkspace keeps artifacts whose source is in the workspace: docs is a directory of the checkout, and out a
// link that leaves the workspace.
func TestKeepInWorkspace(t *testing.T) {
	workspace := tree(t, "docs/", "docs/page", "out->"+t.TempDir())
	runKeep(t, t.TempDir(), workspace, []keepTest{
		{name: "a directory of the workspace", artifacts: []jobs.Artifact{{Name: "docs", Source: workspace + "/docs", Size: 1 << 20, Required: true}},
			wantUploads: []string{"registered docs of 2560 bytes", "/runs/7/artifacts/docs/content Bearer cbr_token 2 whole"},
			wantLog:     "kept artifact docs, 2560 bytes\n"},
		{name: "a directory of the workspace larger than its size", artifacts: []jobs.Artifact{{Name: "docs", Source: workspace + "/docs", Size: 1024, Required: true}},
			wantErr: "artifact docs wasn't kept: its archive is 2560 bytes, more than its size, 1024"},
		{name: "a directory the workspace lacks", artifacts: []jobs.Artifact{{Name: "none", Source: workspace + "/none", Required: true}},
			wantErr: "artifact none wasn't kept: opening its directory: openat none: no such file or directory"},
		{name: "a link out of the workspace", artifacts: []jobs.Artifact{{Name: "out", Source: workspace + "/out", Required: true}},
			wantErr: "artifact out wasn't kept: opening its directory: openat out: path escapes from parent"},
	})
}

// keepTest is one call of Keep: what the server does, the artifacts, and what is uploaded, failed and logged.
type keepTest struct {
	name        string
	server      server
	artifacts   []jobs.Artifact
	wantUploads []string
	wantErr     string
	wantLog     string
}

// runKeep runs tests against a Keeper whose artifacts' volumes are in dir, beside workspace.
func runKeep(t *testing.T, dir, workspace string, tests []keepTest) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := httptest.NewServer(&tt.server)
			defer api.Close()
			var log bytes.Buffer
			keeper := Keeper{URL: api.URL + "/runs/7/artifacts", Token: "cbr_token", Dir: dir, Workspace: workspace, Client: api.Client(), Stdout: &log}
			err := keeper.Keep(context.Background(), tt.artifacts)
			if (err == nil) != (tt.wantErr == "") || (err != nil && err.Error() != tt.wantErr) {
				t.Fatalf("Keep() = %v, want %q", err, tt.wantErr)
			}
			if !slices.Equal(tt.server.uploads, tt.wantUploads) || (tt.wantLog != "" && log.String() != tt.wantLog) {
				t.Errorf("Keep() = %v, uploads %q, log %q; want uploads %q, log %q", err, tt.server.uploads, log.String(), tt.wantUploads, tt.wantLog)
			}
		})
	}
}

func TestAddressOf(t *testing.T) {
	tests := []struct{ name, url, want string }{
		{name: "https", url: "https://bucket.s3.amazonaws.com/key?X-Amz-Signature=x", want: "bucket.s3.amazonaws.com:443"},
		{name: "http", url: "http://minio/key", want: "minio:80"},
		{name: "its own port", url: "https://store.example.com:9000/key", want: "store.example.com:9000"},
		{name: "an IPv6 host", url: "https://[::1]/key", want: "[::1]:443"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := addressOf(tt.url); err != nil || got != tt.want {
				t.Errorf("addressOf(%s) = %s, %v, want %s", tt.url, got, err, tt.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	// A port nothing listens on: one that was just closed.
	closed := httptest.NewServer(nil)
	closed.Close()
	tests := []struct {
		name      string
		server    server
		artifacts []jobs.Artifact
		want      []string
		wantErr   string
	}{
		{name: "nothing required", server: server{refuses: true}, artifacts: []jobs.Artifact{{Name: "dist"}}},
		{name: "through the API", artifacts: []jobs.Artifact{{Name: "report"}, {Name: "dist", Required: true, SaveOnFailures: true}},
			want: []string{"registered dist of 1 bytes"}},
		{name: "a store within reach", server: server{signs: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			want: []string{"registered dist of 1 bytes"}},
		{name: "a store out of reach", server: server{signs: true, store: closed.URL}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			wantErr: "this run can't keep its artifacts: reaching the object store: "},
		{name: "refused", server: server{refuses: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			wantErr: "this run can't keep its artifacts: registering it: 404 Not Found"},
		{name: "no room under a limit", server: server{full: true}, artifacts: []jobs.Artifact{{Name: "dist", Required: true}},
			wantErr: "this run can't keep its artifacts: registering it: 409 Conflict: This organization keeps 9 GiB of run artifacts, and this one adds 2 GiB: over its limit of 10 GiB."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			api := httptest.NewServer(&tt.server)
			defer api.Close()
			keeper := Keeper{URL: api.URL + "/runs/7/artifacts", Token: "cbr_token", Client: api.Client(), Patience: time.Second}
			err := keeper.Check(context.Background(), tt.artifacts)
			if tt.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Fatalf("Check() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !slices.Equal(tt.server.uploads, tt.want) {
				t.Errorf("Check() = %v, registered %q, want %q", err, tt.server.uploads, tt.want)
			}
		})
	}
}

// Only where the namespaces refuse root is the keeper anyone else, so a file it may not read says so.
func TestKeepSaysWhyItMayNotRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	if err := os.Rename(tree(t, "blob"), filepath.Join(dir, "image")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "image", "blob"), 0); err != nil {
		t.Fatal(err)
	}
	err := Keeper{Dir: dir, Stdout: io.Discard}.Keep(context.Background(), []jobs.Artifact{{Name: "image", Required: true}})
	want := "artifact image wasn't kept: archiving its directory: opening blob: openat blob: permission denied: " +
		"Cobranch reads artifacts as root, which Pod Security level restricted forbids in this namespace"
	if err == nil || err.Error() != want {
		t.Errorf("Keep() = %v, want %q", err, want)
	}
}
