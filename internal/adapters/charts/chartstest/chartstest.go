// Package chartstest serves charts over TLS as a chart repository and an OCI registry serve them, for the tests of
// what fetches them.
package chartstest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The media types of a chart in an OCI registry, as Helm pushes it.
const (
	configMediaType   = "application/vnd.cncf.helm.config.v1+json"
	chartMediaType    = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"
	manifestMediaType = "application/vnd.oci.image.manifest.v1+json"
)

// Archive is a chart's archive as `helm package` writes it: files, each under a directory of the chart's name, with
// a Chart.yaml naming name and version unless files hold one.
func Archive(t testing.TB, name, version string, files map[string]string) []byte {
	t.Helper()
	all := maps.Clone(files)
	if all == nil {
		all = map[string]string{}
	}
	if _, ok := all["Chart.yaml"]; !ok {
		all["Chart.yaml"] = fmt.Sprintf("apiVersion: v2\nname: %s\nversion: %s\n", name, version)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, p := range slices.Sorted(maps.Keys(all)) {
		body := []byte(all[p])
		if err := tw.WriteHeader(&tar.Header{Name: name + "/" + p, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Digest is data's digest as a chart repository's index and an OCI registry name it: sha256: then its hash.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Server is a chart repository and an OCI registry over TLS, which its Client trusts: it answers each path Put put
// with its content, as a repository serves its index.yaml and archives, each path PutZeros put with that many zero
// bytes, each path Redirect named with a redirect, and serves what Push pushed as a registry does, anonymously, its
// tags listed in one page. Requests lists the paths it was asked for.
type Server struct {
	*httptest.Server
	mu        sync.Mutex
	files     map[string][]byte
	sizes     map[string]int64
	redirects map[string]string
	manifests map[string][]byte
	blobs     map[string][]byte
	requests  []string
}

// NewServer starts a Server, which the test closes as it ends.
func NewServer(t testing.TB) *Server {
	t.Helper()
	s := &Server{files: map[string][]byte{}, sizes: map[string]int64{}, redirects: map[string]string{}, manifests: map[string][]byte{},
		blobs: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Host is the server's host and port, as an oci:// address names its registry.
func (s *Server) Host() string { return strings.TrimPrefix(s.URL, "https://") }

// Put serves body at p, a path from the server's root.
func (s *Server) Put(p string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[p] = body
}

// PutZeros serves size zero bytes at p, with their length, without holding them: an answer too large to keep.
func (s *Server) PutZeros(p string, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sizes[p] = size
}

// Redirect answers p with a redirect to location.
func (s *Server) Redirect(p, location string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redirects[p] = location
}

// Requests are the paths the server was asked for, in order.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Push pushes a chart's archive to the registry as Helm does, at repository's tag: its metadata as the manifest's
// config, its archive as its one layer. It answers the manifest's digest.
func (s *Server) Push(t testing.TB, repository, tag, name, version string, archive []byte) string {
	t.Helper()
	config, err := json.Marshal(map[string]string{"apiVersion": "v2", "name": name, "version": version})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2, "mediaType": manifestMediaType,
		"config": map[string]any{"mediaType": configMediaType, "digest": Digest(config), "size": len(config)},
		"layers": []map[string]any{{"mediaType": chartMediaType, "digest": Digest(archive), "size": len(archive)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[Digest(config)], s.blobs[Digest(archive)] = config, archive
	s.manifests[repository+":"+tag], s.manifests[repository+"@"+Digest(manifest)] = manifest, manifest
	return Digest(manifest)
}

// serve answers a request as a repository or a registry would.
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.URL.Path)
	if location, ok := s.redirects[r.URL.Path]; ok {
		http.Redirect(w, r, location, http.StatusFound)
		return
	}
	if size, ok := s.sizes[r.URL.Path]; ok {
		w.Header().Set("Content-Length", fmt.Sprint(size))
		_, _ = io.CopyN(w, zeros{}, size) // a test's client that went away fails its own test
		return
	}
	if body, ok := s.files[r.URL.Path]; ok {
		_, _ = w.Write(body) // a test's client that went away fails its own test
		return
	}
	switch rest, isRegistry := strings.CutPrefix(r.URL.Path, "/v2/"); {
	case isRegistry && rest == "":
		w.WriteHeader(http.StatusOK)
	case isRegistry && strings.HasSuffix(rest, "/tags/list"):
		s.writeTags(w, strings.TrimSuffix(rest, "/tags/list"))
	case isRegistry && strings.Contains(rest, "/manifests/"):
		repository, reference, _ := strings.Cut(rest, "/manifests/")
		key := repository + ":" + reference
		if strings.HasPrefix(reference, "sha256:") {
			key = repository + "@" + reference
		}
		s.write(w, r, s.manifests[key], manifestMediaType)
	case isRegistry && strings.Contains(rest, "/blobs/"):
		_, digest, _ := strings.Cut(rest, "/blobs/")
		s.write(w, r, s.blobs[digest], "application/octet-stream")
	default:
		http.NotFound(w, r)
	}
}

// writeTags answers the tags Push pushed to repository, as a registry lists them.
func (s *Server) writeTags(w http.ResponseWriter, repository string) {
	tags := []string{}
	for key := range s.manifests {
		if tag, ok := strings.CutPrefix(key, repository+":"); ok {
			tags = append(tags, tag)
		}
	}
	slices.Sort(tags)
	body, err := json.Marshal(map[string]any{"name": repository, "tags": tags})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body) // a test's client that went away fails its own test
}

// write answers body as content of mediaType, with its digest and length, or 404 without it.
func (s *Server) write(w http.ResponseWriter, r *http.Request, body []byte, mediaType string) {
	if body == nil {
		http.Error(w, `{"errors":[{"code":"NOT_FOUND"}]}`, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Docker-Content-Digest", Digest(body))
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(body) // a test's client that went away fails its own test
}

// zeros reads as endless zero bytes.
type zeros struct{}

// Read fills p with zeros.
func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
