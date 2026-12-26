package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// echo answers with its name and the request's ID.
func echo(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, name+" "+RequestID(r.Context()))
	})
}

func TestHandler(t *testing.T) {
	pass := func(context.Context) error { return nil }
	fail := func(context.Context) error { return errors.New("down") }
	tests := []struct {
		name       string
		pattern    string
		method     string
		path       string
		requestID  string
		checks     map[string]Check
		wantStatus int
		wantBody   string
		wantID     string
	}{
		{name: "liveness", pattern: "/{$}", method: "GET", path: "/healthz", wantStatus: 200, wantBody: "ok\n"},
		{name: "liveness while a check fails", pattern: "/{$}", method: "GET", path: "/healthz", checks: map[string]Check{"database": fail}, wantStatus: 200, wantBody: "ok\n"},
		{name: "ready", pattern: "/{$}", method: "GET", path: "/readyz", checks: map[string]Check{"database": pass, "bucket": pass}, wantStatus: 200, wantBody: "ready\n"},
		{name: "not ready", pattern: "/{$}", method: "GET", path: "/readyz", checks: map[string]Check{"schema": fail, "database": pass, "bucket": fail}, wantStatus: 503, wantBody: "not ready: bucket, schema\n"},
		{name: "an API at every other path", pattern: "/", method: "GET", path: "/v1/version", requestID: "abc-1", wantStatus: 200, wantBody: "api abc-1", wantID: "abc-1"},
		{name: "health beside an API at every other path", pattern: "/", method: "GET", path: "/healthz", wantStatus: 200, wantBody: "ok\n"},
		{name: "an API at the root alone", pattern: "/{$}", method: "POST", path: "/", requestID: "abc.2", wantStatus: 200, wantBody: "api abc.2", wantID: "abc.2"},
		{name: "a path beside an API at the root alone", pattern: "/{$}", method: "GET", path: "/metrics", wantStatus: 404},
		{name: "liveness by POST", pattern: "/{$}", method: "POST", path: "/healthz", wantStatus: 405},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := Handler(tt.pattern, echo("api"), tt.checks)
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.requestID != "" {
				req.Header.Set(RequestIDHeader, tt.requestID)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if tt.wantBody != "" && rec.Body.String() != tt.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tt.wantBody)
			}
			id := rec.Header().Get(RequestIDHeader)
			if id == "" || (tt.wantID != "" && id != tt.wantID) {
				t.Errorf("%s = %q, want %q", RequestIDHeader, id, tt.wantID)
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	tests := []struct {
		name     string
		callerID string
		wantKept bool
	}{
		{name: "none", callerID: ""},
		{name: "a sane ID", callerID: "4bf92f3577b34da6", wantKept: true},
		{name: "too long", callerID: strings.Repeat("a", 129)},
		{name: "a header injection", callerID: "abc\r\nSet-Cookie: x=1"},
		{name: "spaces", callerID: "a b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen string
			h := withRequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = RequestID(r.Context()) }))
			req := httptest.NewRequest("GET", "/", nil)
			req.Header[RequestIDHeader] = []string{tt.callerID}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			got := rec.Header().Get(RequestIDHeader)
			if got != seen || got == "" {
				t.Fatalf("response names %q, the handler saw %q", got, seen)
			}
			if kept := got == tt.callerID; kept != tt.wantKept {
				t.Errorf("request ID %q kept = %t, want %t", got, kept, tt.wantKept)
			}
		})
	}
	if got := RequestID(context.Background()); got != "" {
		t.Errorf("RequestID() outside a request = %q, want none", got)
	}
}

func TestServe(t *testing.T) {
	tests := []struct {
		name     string
		duration time.Duration
		// stream has the request stay open until the server stops (UntilStopping), in place of duration.
		stream  bool
		timeout time.Duration
		wantErr bool
	}{
		{name: "a request finishes within the timeout", duration: 200 * time.Millisecond, timeout: 5 * time.Second},
		{name: "a request outlasts the timeout", duration: 2 * time.Second, timeout: 100 * time.Millisecond, wantErr: true},
		{name: "a stream ends as the server stops", stream: true, timeout: 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ln, err := Listen(ctx, "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			served := make(chan error, 1)
			go func() { served <- Serve(ctx, ln, slowHandler(started, tt.duration, tt.stream), tt.timeout) }()

			got := getBody(ln.Addr().String())
			<-started
			cancel()
			stopping := time.Now()
			if err := <-served; (err != nil) != tt.wantErr {
				t.Fatalf("Serve() error = %v, want error %t", err, tt.wantErr)
			}
			if body := <-got; !tt.wantErr && body != "done" {
				t.Errorf("the request in flight got %q, want it to finish", body)
			}
			if took := time.Since(stopping); tt.stream && took > time.Second {
				t.Errorf("the server took %s to stop, want the stream to end at once", took)
			}
		})
	}
}

// slowHandler answers "done" after duration. With stream, it first waits until the server stops (UntilStopping). It
// closes started once the request arrives.
func slowHandler(started chan<- struct{}, duration time.Duration, stream bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		if stream {
			ctx, done := UntilStopping(r.Context())
			defer done()
			<-ctx.Done()
		}
		time.Sleep(duration)
		_, _ = io.WriteString(w, "done")
	})
}

// getBody asks the server at addr for its root. It sends the body that the server answered, or the error, on the
// channel it answers.
func getBody(addr string) <-chan string {
	got := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + addr) //nolint:noctx // the test's request outlives nothing
		if err != nil {
			got <- err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		got <- string(body)
	}()
	return got
}

func TestHandlerTraces(t *testing.T) {
	const callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	tests := []struct {
		name        string
		path        string
		traceparent string
		requestID   string
		wantSpans   int
		wantID      string // empty: the span's trace ID
	}{
		{name: "a new trace", path: "/v1/version", wantSpans: 1},
		{name: "the caller's trace", path: "/v1/version", traceparent: "00-" + callerTrace + "-00f067aa0ba902b7-01", wantSpans: 1, wantID: callerTrace},
		{name: "the caller's request ID", path: "/v1/version", traceparent: "00-" + callerTrace + "-00f067aa0ba902b7-01", requestID: "abc-1", wantSpans: 1, wantID: "abc-1"},
		{name: "a probe", path: "/healthz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
			otel.SetTextMapPropagator(propagation.TraceContext{})
			h := Handler("/", echo("api"), nil)
			req := httptest.NewRequest("GET", tt.path, nil)
			if tt.traceparent != "" {
				req.Header.Set("traceparent", tt.traceparent)
			}
			if tt.requestID != "" {
				req.Header.Set(RequestIDHeader, tt.requestID)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			spans := recorder.Ended()
			if len(spans) != tt.wantSpans {
				t.Fatalf("recorded %d spans, want %d", len(spans), tt.wantSpans)
			}
			if tt.wantSpans == 1 {
				checkRequestID(t, rec, spans[0], tt.wantID)
			}
		})
	}
}

// checkRequestID checks that rec and span name the request ID want, or span's trace ID when want is empty.
func checkRequestID(t *testing.T, rec *httptest.ResponseRecorder, span sdktrace.ReadOnlySpan, want string) {
	t.Helper()
	if want == "" {
		want = span.SpanContext().TraceID().String()
	}
	if got := rec.Header().Get(RequestIDHeader); got != want {
		t.Errorf("%s = %q, want %q", RequestIDHeader, got, want)
	}
	if got := attributeOf(span, "http.request.id"); got != want {
		t.Errorf("the span's http.request.id = %q, want %q", got, want)
	}
}

// attributeOf returns span's attribute key, or "" when it has none.
func attributeOf(span sdktrace.ReadOnlySpan, key attribute.Key) string {
	for _, kv := range span.Attributes() {
		if kv.Key == key {
			return kv.Value.String()
		}
	}
	return ""
}

// TestHandlerBoundsAStalledBody checks that a handler behind the server's own can bound how long it waits for a body,
// as an upload's does: the body that stalls fails its read, and the caller still gets an answer.
func TestHandlerBoundsAStalledBody(t *testing.T) {
	t.Parallel()
	stalled := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			t.Errorf("SetReadDeadline() = %v", err)
		}
		if _, err := io.ReadAll(r.Body); err == nil {
			t.Error("the stalled body was read whole")
		}
		w.WriteHeader(http.StatusRequestTimeout)
	})
	srv := httptest.NewServer(AllowOrigin(nil, Handler("/", stalled, nil)))
	defer srv.Close()
	body, sender := io.Pipe()
	defer func() { _ = sender.Close() }()
	go func() { _, _ = io.WriteString(sender, "it") }() // the rest never comes
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/files", body)
	if err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusRequestTimeout {
		t.Errorf("status = %d, want %d", res.StatusCode, http.StatusRequestTimeout)
	}
}
