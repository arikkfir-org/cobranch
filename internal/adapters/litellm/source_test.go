package litellm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cobranch.dev/internal/services/modelcatalog"
)

// served is what the test server answers: status, the file and its ETag, and whether it streams the file without a
// Content-Length.
type served struct {
	status   int
	body     string
	etag     string
	streamed bool
}

func serve(t *testing.T, answer served, sentETag *string) *Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*sentETag = r.Header.Get("If-None-Match")
		if answer.etag != "" {
			w.Header().Set("ETag", answer.etag)
		}
		if answer.streamed {
			w.Header().Set("Transfer-Encoding", "chunked")
		}
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body)) // the test reads what arrives
	}))
	t.Cleanup(srv.Close)
	return NewSource(srv.URL+"/model_prices_and_context_window.json", srv.Client())
}

func TestFetch(t *testing.T) {
	tooLarge := `{"pad": "` + strings.Repeat("x", MaxFileSize) + `"}`
	tests := []struct {
		name    string
		answer  served
		etag    string
		want    modelcatalog.Fetched
		wantErr string
	}{
		{name: "the file", answer: served{status: 200, body: file, etag: `"v2"`},
			want: modelcatalog.Fetched{ETag: `"v2"`, Models: wantModels(), Providers: Providers()}},
		{name: "the file again, changed", answer: served{status: 200, body: file, etag: `"v2"`}, etag: `"v1"`,
			want: modelcatalog.Fetched{ETag: `"v2"`, Models: wantModels(), Providers: Providers()}},
		{name: "the file unchanged", answer: served{status: 304, etag: `"v1"`}, etag: `"v1"`, want: modelcatalog.Fetched{NotModified: true, ETag: `"v1"`}},
		{name: "unchanged, unasked", answer: served{status: 304}, wantErr: "answered 304 Not Modified"},
		{name: "a failing server", answer: served{status: 503, body: "busy"}, wantErr: "answered 503 Service Unavailable"},
		{name: "a file that isn't JSON", answer: served{status: 200, body: "<html>"}, wantErr: "reading LiteLLM's file"},
		{name: "a file too large", answer: served{status: 200, body: tooLarge}, wantErr: "larger than 32 MiB"},
		{name: "a stream too large", answer: served{status: 200, body: tooLarge, streamed: true}, wantErr: "larger than 32 MiB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sentETag string
			got, err := serve(t, tt.answer, &sentETag).Fetch(context.Background(), tt.etag)
			if sentETag != tt.etag {
				t.Errorf("Fetch() sent If-None-Match %q, want %q", sentETag, tt.etag)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Fetch() = %v, want an error holding %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got.NotModified != tt.want.NotModified || got.ETag != tt.want.ETag || len(got.Models) != len(tt.want.Models) ||
				strings.Join(got.Providers, ",") != strings.Join(tt.want.Providers, ",") {
				t.Errorf("Fetch() = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}
