// Package clusterroute serves the cluster route: the controller's door through which a Helm root's pod reaches its
// environment's cluster to install its release, with its delivery token and no credential of the cluster's own. Each
// request is served only while the token's root, a Helm root, runs, as the identity a delivery to that environment
// applies as, and is cut once the root ends or its token expires. A root gets a bounded share of the controller: so
// many requests and watches at once, and bodies up to a size
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "The cluster route").
package clusterroute

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/http/httpguts"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/deliverer"
)

// Routes finds the route a token opens, and whether it is still open: deliverer.Service's.
type Routes interface {
	Route(ctx context.Context, tokenHash []byte) (deliverer.Route, string, error)
	RouteOpen(ctx context.Context, r deliverer.Route) (bool, error)
}

// Limits bound what one root's pod may have the controller do.
type Limits struct {
	// MaxBodyBytes is the largest request body the route forwards.
	MaxBodyBytes int64
	// MaxRequests and MaxWatches are how many requests, and how many watches, one root may have in flight on this
	// controller at once; more are answered 429, which Kubernetes clients try again.
	MaxRequests, MaxWatches int
	// CheckInterval is how often a request still in flight checks that its root runs.
	CheckInterval time.Duration
	// CheckTimeout is how long one look at a token's root may take: a request whose look fails, or takes longer, is
	// refused, or cut once in flight.
	CheckTimeout time.Duration
}

// DefaultLimits are the route's limits: bodies above the API server's own limit of 3 MiB, and room for a release's
// status watcher, which watches each kind it waits for.
var DefaultLimits = Limits{MaxBodyBytes: 4 << 20, MaxRequests: 32, MaxWatches: 32, CheckInterval: 10 * time.Second,
	CheckTimeout: 2 * time.Second}

// CutTimeout is how long past its root's end a request the route forwards may still be in flight: the look that
// admits it ends within CheckTimeout, the request then looks again every CheckInterval, and each look ends within
// CheckTimeout, cutting the request unless it finds the root running.
func (l Limits) CutTimeout() time.Duration {
	return l.CheckInterval + 2*l.CheckTimeout
}

// Handler serves the cluster route.
type Handler struct {
	routes Routes
	limits Limits

	mu sync.Mutex
	// inFlight is what each root has in flight on this controller, by the root's ID.
	inFlight map[uuid.UUID]*load
}

// load is what one root has in flight.
type load struct{ requests, watches int }

// New returns the Handler that serves the routes routes opens, within limits.
func New(routes Routes, limits Limits) *Handler {
	return &Handler{routes: routes, limits: limits, inFlight: map[uuid.UUID]*load{}}
}

// ServeHTTP forwards a Kubernetes API request of a Helm root's pod to its environment's cluster, while its root runs.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	route, ok := h.route(w, r)
	if !ok {
		return
	}
	switch {
	case isUpgrade(r):
		writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden, "the cluster route serves no exec, attach or port-forward")
		return
	case r.ContentLength > h.limits.MaxBodyBytes:
		writeStatus(w, http.StatusRequestEntityTooLarge, metav1.StatusReasonRequestEntityTooLarge, tooLarge(h.limits.MaxBodyBytes))
		return
	}
	watch := isWatch(r)
	release, taken := h.take(route.RootID, watch)
	if !taken {
		w.Header().Set("Retry-After", "1")
		writeStatus(w, http.StatusTooManyRequests, metav1.StatusReasonTooManyRequests, "root "+route.Root+" has as many requests in flight as it may")
		return
	}
	defer release()
	ctx, cancel := context.WithDeadline(ctx, route.Deadline)
	defer cancel()
	go h.follow(ctx, cancel, route)
	r.Body = http.MaxBytesReader(w, r.Body, h.limits.MaxBodyBytes)
	h.proxy(route).ServeHTTP(w, r.WithContext(ctx))
}

// route is the route the request's token opens; false, once it answered why, for a request without one.
func (h *Handler) route(w http.ResponseWriter, r *http.Request) (deliverer.Route, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !auth.ValidSecret(auth.PrefixDeliveryToken, token) {
		writeStatus(w, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, "the cluster route takes a delivery's token")
		return deliverer.Route{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.limits.CheckTimeout)
	defer cancel()
	route, why, err := h.routes.Route(ctx, auth.Hash(token))
	switch {
	case errors.Is(err, deliverer.ErrNoRoute):
		writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden, "the token is no Helm root's that runs")
		return deliverer.Route{}, false
	case err != nil:
		slog.ErrorContext(r.Context(), "Finding a token's route failed", "error", err)
		writeStatus(w, http.StatusServiceUnavailable, metav1.StatusReasonServiceUnavailable, "the controller couldn't find the token's root; try again")
		return deliverer.Route{}, false
	case why != "":
		writeStatus(w, http.StatusServiceUnavailable, metav1.StatusReasonServiceUnavailable, "the environment's cluster can't be reached: "+why)
		return deliverer.Route{}, false
	}
	return route, true
}

// proxy sends a request on to route's cluster as its target, without the pod's credentials, and its answer back as it
// comes: a watch's events as the API server sends them.
func (h *Handler) proxy(route deliverer.Route) *httputil.ReverseProxy {
	apiURL, transport := route.Target.API()
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(apiURL)
			withoutCredentials(r.Out.Header)
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			var tooBig *http.MaxBytesError
			switch {
			case errors.As(err, &tooBig):
				writeStatus(w, http.StatusRequestEntityTooLarge, metav1.StatusReasonRequestEntityTooLarge, tooLarge(h.limits.MaxBodyBytes))
			case r.Context().Err() != nil:
				writeStatus(w, http.StatusGone, metav1.StatusReasonGone, "root "+route.Root+" ended, or its token expired")
			default:
				slog.WarnContext(r.Context(), "Forwarding a request to a cluster failed", "root", route.Root, "method", r.Method, "path", r.URL.Path, "error", err)
				writeStatus(w, http.StatusBadGateway, metav1.StatusReasonServiceUnavailable, "the cluster's API server didn't answer: "+err.Error())
			}
		},
	}
}

// follow cancels a request once a look, every CheckInterval until ctx ends, doesn't find its root running. A look that
// fails, or takes longer than CheckTimeout, cancels it too, as Helm's client tries a request again: the controller
// counts on no request of a root reaching the cluster past CutTimeout after the root ended, to let the next root of
// its release take the release on.
func (h *Handler) follow(ctx context.Context, cancel context.CancelFunc, route deliverer.Route) {
	ticker := time.NewTicker(h.limits.CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !h.routeOpen(ctx, route) {
			cancel()
			return
		}
	}
}

// routeOpen answers whether route's root still runs, looking for at most CheckTimeout; false when the look fails.
func (h *Handler) routeOpen(ctx context.Context, route deliverer.Route) bool {
	lookCtx, cancel := context.WithTimeout(ctx, h.limits.CheckTimeout)
	defer cancel()
	open, err := h.routes.RouteOpen(lookCtx, route)
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "Checking that a root runs failed; cutting its request", "root", route.Root, "error", err)
	}
	return err == nil && open
}

// take counts a request of root rootID, a watch or not, in flight, and answers what ends it; false when the root has
// as many in flight as it may.
func (h *Handler) take(rootID uuid.UUID, watch bool) (func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, ok := h.inFlight[rootID]
	if !ok {
		l = &load{}
		h.inFlight[rootID] = l
	}
	if watch {
		if l.watches >= h.limits.MaxWatches {
			return nil, false
		}
		l.watches++
	} else {
		if l.requests >= h.limits.MaxRequests {
			return nil, false
		}
		l.requests++
	}
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if watch {
			l.watches--
		} else {
			l.requests--
		}
		if l.watches == 0 && l.requests == 0 {
			delete(h.inFlight, rootID)
		}
	}, true
}

// isUpgrade reports whether r asks to switch protocols, as exec, attach and port-forward do.
func isUpgrade(r *http.Request) bool {
	return r.Header.Get("Upgrade") != "" || httpguts.HeaderValuesContainsToken(r.Header["Connection"], "upgrade")
}

// isWatch reports whether r watches: with the watch parameter, or on an old watch path.
func isWatch(r *http.Request) bool {
	switch r.URL.Query().Get("watch") {
	case "true", "1":
		return true
	}
	return strings.Contains(r.URL.Path, "/watch/")
}

// withoutCredentials drops a request's credentials and impersonation, its Authorization and every Impersonate- header,
// before the target's transport adds its own: client-go's adds them only to a request that carries none.
func withoutCredentials(h http.Header) {
	for name := range h {
		if name == "Authorization" || strings.HasPrefix(name, "Impersonate-") {
			delete(h, name)
		}
	}
}

// tooLarge says a request's body is larger than limit bytes.
func tooLarge(limit int64) string {
	return "the cluster route takes request bodies of at most " + strconv.FormatInt(limit, 10) + " bytes"
}

// writeStatus answers a Kubernetes API client with a Status of code, reason and message, which client-go reads as the
// request's error.
func writeStatus(w http.ResponseWriter, code int, reason metav1.StatusReason, message string) {
	status := metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Message: message,
		Reason: reason, Code: int32(code)}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(status) // the client hung up; nothing to tell
}
