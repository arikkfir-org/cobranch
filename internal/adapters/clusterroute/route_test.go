package clusterroute_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"cobranch.dev/internal/adapters/clusterroute"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/deliverer"
)

// cluster is a Kubernetes API server's stand-in: it answers each request with what it got, and holds a watch, or a
// request to /hold, open until the client goes or release closes.
type cluster struct {
	server  *httptest.Server
	release chan struct{}
	// held counts the requests it holds.
	mu   sync.Mutex
	held int
}

// seen is what the cluster got: the request's method, path, query, body and the headers the route forwards.
type seen struct {
	Method, Path, Query, Body string
	Authorization             string
	Impersonate               []string
}

func newCluster(t *testing.T) *cluster {
	t.Helper()
	c := &cluster{release: make(chan struct{})}
	c.server = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(func() { close(c.release); c.server.Close() })
	return c
}

func (c *cluster) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	got := seen{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(body), Authorization: r.Header.Get("Authorization")}
	for name := range r.Header {
		if strings.HasPrefix(name, "Impersonate-") {
			got.Impersonate = append(got.Impersonate, name+"="+r.Header.Get(name))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Query().Get("watch") != "true" && r.URL.Path != "/hold" {
		_ = json.NewEncoder(w).Encode(got)
		return
	}
	c.mu.Lock()
	c.held++
	c.mu.Unlock()
	_, _ = io.WriteString(w, `{"type":"ADDED"}`+"\n")
	w.(http.Flusher).Flush()
	select {
	case <-r.Context().Done():
	case <-c.release:
	}
}

// holding is how many requests the cluster holds open by now.
func (c *cluster) holding() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

// credentials is the transport of a target that delivers as "cluster-token", impersonating its account, as client-go's
// does: it adds them only to a request that carries none.
type credentials struct{}

func (credentials) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if r.Header.Get("Authorization") == "" {
		r.Header.Set("Authorization", "Bearer cluster-token")
	}
	if r.Header.Get("Impersonate-User") == "" {
		r.Header.Set("Impersonate-User", "system:serviceaccount:shop:deliverer")
	}
	return http.DefaultTransport.RoundTrip(r) //nolint:wrapcheck // the transport's own error, returned to the proxy
}

// target is a deliverer.Target whose API server is the cluster's.
type target struct {
	deliverer.Target
	api *url.URL
}

func (t target) API() (*url.URL, http.RoundTripper) { return t.api, credentials{} }

// routes is the Routes of one Helm root, whose pod holds token, until deadline; open says whether it still runs, and
// why why its environment's cluster can't be reached. Each look fails with lookErr, or, when looks hang, once its
// context ends.
type routes struct {
	token   string
	route   deliverer.Route
	why     string
	mu      sync.Mutex
	open    bool
	lookErr error
	hangs   bool
}

func (r *routes) Route(ctx context.Context, tokenHash []byte) (deliverer.Route, string, error) {
	if err := r.look(ctx); err != nil {
		return deliverer.Route{}, "", err
	}
	switch {
	case string(tokenHash) != string(auth.Hash(r.token)) || !r.isOpen():
		return deliverer.Route{}, "", deliverer.ErrNoRoute
	case r.why != "":
		return deliverer.Route{}, r.why, nil
	}
	return r.route, "", nil
}

func (r *routes) RouteOpen(ctx context.Context, _ deliverer.Route) (bool, error) {
	if err := r.look(ctx); err != nil {
		return false, err
	}
	return r.isOpen(), nil
}

// look fails as the routes' looks are set to.
func (r *routes) look(ctx context.Context) error {
	r.mu.Lock()
	lookErr, hangs := r.lookErr, r.hangs
	r.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return fmt.Errorf("looking at root shop: %w", ctx.Err())
	}
	return lookErr
}

// failLooks has every look from now on fail.
func (r *routes) failLooks() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookErr = errors.New("the database is down")
}

// hang has every look from now on wait for its context to end.
func (r *routes) hang() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hangs = true
}

func (r *routes) isOpen() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open
}

func (r *routes) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open = false
}

// fixture is the route in front of a cluster, for one Helm root's token.
type fixture struct {
	cluster *cluster
	routes  *routes
	route   *httptest.Server
	token   string
}

func newFixture(t *testing.T, limits clusterroute.Limits, change func(*routes)) *fixture {
	t.Helper()
	c := newCluster(t)
	api, err := url.Parse(c.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	token := auth.NewSecret(auth.PrefixDeliveryToken)
	rs := &routes{token: token, open: true, route: deliverer.Route{RootID: uuid.New(), DeliveryID: uuid.New(), Root: "shop",
		Environment: deliverer.Environment{Namespace: "shop"}, Deadline: time.Now().Add(time.Hour), Target: target{api: api}}}
	if change != nil {
		change(rs)
	}
	route := httptest.NewServer(clusterroute.New(rs, limits))
	t.Cleanup(route.Close)
	return &fixture{cluster: c, routes: rs, route: route, token: token}
}

// limits are the route's limits for the tests: one request and one watch at once, bodies of 64 bytes, and a look at
// the root every 20 milliseconds, each of at most 20.
var limits = clusterroute.Limits{MaxBodyBytes: 64, MaxRequests: 1, MaxWatches: 1, CheckInterval: 20 * time.Millisecond,
	CheckTimeout: 20 * time.Millisecond}

// request makes a request of the route as the root's pod would, with header's headers on top.
func (f *fixture) request(t *testing.T, method, path, body string, header http.Header) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(context.Background(), method, f.route.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+f.token)
	for name, values := range header {
		r.Header[name] = values
	}
	return r
}

// do sends r and answers the response's status code and its Status, or what the cluster saw.
func do(t *testing.T, r *http.Request) (int, metav1.Status, seen) {
	t.Helper()
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var status metav1.Status
	var got seen
	if resp.StatusCode == http.StatusOK {
		err = json.Unmarshal(body, &got)
	} else {
		err = json.Unmarshal(body, &status)
	}
	if err != nil {
		t.Fatalf("reading %q: %v", body, err)
	}
	return resp.StatusCode, status, got
}

// TestRouteForwards sends a Helm root's requests on to its cluster as its target, without the pod's credentials or
// impersonation, and refuses every other request, saying why, as a Kubernetes Status.
func TestRouteForwards(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		change     func(*routes)
		header     http.Header
		method     string
		path, body string
		wantCode   int
		wantReason metav1.StatusReason
	}{
		{name: "a request of a Helm root that runs", method: http.MethodPost, path: "/api/v1/namespaces/shop/configmaps?fieldManager=helm",
			body: `{"kind":"ConfigMap"}`, wantCode: http.StatusOK},
		{name: "a request that impersonates", method: http.MethodGet, path: "/api/v1/secrets",
			header:   http.Header{"Impersonate-User": {"system:admin"}, "Impersonate-Group": {"system:masters"}, "Impersonate-Extra-Scopes": {"all"}},
			wantCode: http.StatusOK},
		{name: "no token", method: http.MethodGet, path: "/api", header: http.Header{"Authorization": {""}}, wantCode: http.StatusUnauthorized,
			wantReason: metav1.StatusReasonUnauthorized},
		{name: "another kind of token", method: http.MethodGet, path: "/api", header: http.Header{"Authorization": {"Bearer " + auth.NewSecret(auth.PrefixRunToken)}},
			wantCode: http.StatusUnauthorized, wantReason: metav1.StatusReasonUnauthorized},
		{name: "a token of no Helm root that runs", method: http.MethodGet, path: "/api",
			header: http.Header{"Authorization": {"Bearer " + auth.NewSecret(auth.PrefixDeliveryToken)}}, wantCode: http.StatusForbidden,
			wantReason: metav1.StatusReasonForbidden},
		{name: "a token of a root that ended", change: func(r *routes) { r.open = false }, method: http.MethodGet, path: "/api",
			wantCode: http.StatusForbidden, wantReason: metav1.StatusReasonForbidden},
		{name: "a cluster that can't be reached", change: func(r *routes) { r.why = "this installation has no secrets key" }, method: http.MethodGet,
			path: "/api", wantCode: http.StatusServiceUnavailable, wantReason: metav1.StatusReasonServiceUnavailable},
		{name: "the routes failing", change: (*routes).failLooks, method: http.MethodGet, path: "/api",
			wantCode: http.StatusServiceUnavailable, wantReason: metav1.StatusReasonServiceUnavailable},
		{name: "the routes taking too long", change: (*routes).hang, method: http.MethodGet, path: "/api",
			wantCode: http.StatusServiceUnavailable, wantReason: metav1.StatusReasonServiceUnavailable},
		{name: "exec", method: http.MethodPost, path: "/api/v1/namespaces/shop/pods/web/exec?command=sh",
			header: http.Header{"Connection": {"Upgrade"}, "Upgrade": {"SPDY/3.1"}}, wantCode: http.StatusForbidden, wantReason: metav1.StatusReasonForbidden},
		{name: "a body larger than the limit", method: http.MethodPost, path: "/api/v1/namespaces/shop/configmaps", body: strings.Repeat("x", 65),
			wantCode: http.StatusRequestEntityTooLarge, wantReason: metav1.StatusReasonRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, limits, tt.change)
			code, status, got := do(t, f.request(t, tt.method, tt.path, tt.body, tt.header))
			if code != tt.wantCode || status.Reason != tt.wantReason {
				t.Fatalf("answered %d %+v, want %d %s", code, status, tt.wantCode, tt.wantReason)
			}
			if code != http.StatusOK {
				return
			}
			path, query, _ := strings.Cut(tt.path, "?")
			if got.Method != tt.method || got.Path != path || got.Query != query || got.Body != tt.body {
				t.Errorf("the cluster got %+v, want %s %s", got, tt.method, tt.path)
			}
			if got.Authorization != "Bearer cluster-token" || len(got.Impersonate) != 1 || got.Impersonate[0] != "Impersonate-User=system:serviceaccount:shop:deliverer" {
				t.Errorf("the cluster got credentials %q and impersonation %q, want the target's alone", got.Authorization, got.Impersonate)
			}
		})
	}
}

// TestRouteLimitsBodiesOfNoLength refuses a body larger than the limit that comes in chunks, without a length.
func TestRouteLimitsBodiesOfNoLength(t *testing.T) {
	t.Parallel()
	f := newFixture(t, limits, nil)
	r := f.request(t, http.MethodPost, "/api/v1/namespaces/shop/configmaps", "", nil)
	r.Body, r.ContentLength = io.NopCloser(strings.NewReader(strings.Repeat("x", 65))), -1
	if code, status, _ := do(t, r); code != http.StatusRequestEntityTooLarge || status.Reason != metav1.StatusReasonRequestEntityTooLarge {
		t.Fatalf("answered %d %+v, want 413", code, status)
	}
}

// TestRouteLimitsWhatARootHasInFlight answers a root's request past its limit 429, to be tried again, for requests and
// watches apart, and serves another root's all the same.
func TestRouteLimitsWhatARootHasInFlight(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, held, next string
		wantCode         int
	}{
		{name: "a second request", held: "/hold", next: "/api", wantCode: http.StatusTooManyRequests},
		{name: "a second watch", held: "/api/v1/configmaps?watch=true", next: "/api/v1/secrets?watch=true", wantCode: http.StatusTooManyRequests},
		{name: "a watch beside a request", held: "/hold", next: "/api/v1/watch/configmaps", wantCode: http.StatusOK},
		{name: "a request beside a watch", held: "/api/v1/configmaps?watch=1", next: "/api", wantCode: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, limits, nil)
			held := f.hold(t, tt.held)
			defer held()
			r := f.request(t, http.MethodGet, tt.next, "", nil)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			resp, err := http.DefaultClient.Do(r.WithContext(ctx))
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tt.wantCode {
				t.Fatalf("answered %d, want %d", resp.StatusCode, tt.wantCode)
			}
			if tt.wantCode == http.StatusTooManyRequests && resp.Header.Get("Retry-After") != "1" {
				t.Errorf("Retry-After = %q, want 1", resp.Header.Get("Retry-After"))
			}
		})
	}
}

// hold starts a request the cluster holds open, waits for the cluster to hold it, and answers what lets it go.
func (f *fixture) hold(t *testing.T, path string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	resp, err := http.DefaultClient.Do(f.request(t, http.MethodGet, path, "", nil).WithContext(ctx))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("holding %s: %v, %v", path, resp, err)
	}
	if _, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	return func() { cancel(); _ = resp.Body.Close() }
}

// TestRouteCutsWatches ends a watch once its root ends, its token expires, or a look at its root fails or takes too
// long.
func TestRouteCutsWatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*routes)
		end    func(*routes)
	}{
		{name: "its root ends", end: (*routes).end},
		{name: "its token expires", change: func(r *routes) { r.route.Deadline = time.Now().Add(100 * time.Millisecond) }},
		{name: "a look at its root fails", end: (*routes).failLooks},
		{name: "a look at its root takes too long", end: (*routes).hang},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, limits, tt.change)
			f.watchUntilCut(t, tt.end)
			if f.cluster.holding() != 1 {
				t.Errorf("the cluster held %d requests, want the one", f.cluster.holding())
			}
		})
	}
}

// watchUntilCut watches, has end end the root once the first event is in, when it isn't nil, and fails t unless the
// route cuts the watch within seconds.
func (f *fixture) watchUntilCut(t *testing.T, end func(*routes)) {
	t.Helper()
	resp, err := http.DefaultClient.Do(f.request(t, http.MethodGet, "/api/v1/configmaps?watch=true", "", nil))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("watching: %v, %v", resp, err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := bufio.NewReader(resp.Body)
	if _, err := lines.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if end != nil {
		end(f.routes)
	}
	ended := make(chan error, 1)
	go func() { _, err := lines.ReadString('\n'); ended <- err }()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("the watch went on")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch wasn't cut")
	}
}
