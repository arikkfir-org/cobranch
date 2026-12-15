package clientdocs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetch(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/client.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"client_id": "x"}`)) })
	mux.HandleFunc("/big.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat(" ", maxBytes+1))) })
	mux.HandleFunc("/moved.json", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/client.json", http.StatusFound) })
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	tests := []struct {
		name        string
		path        string
		except      []string
		plain       bool
		want        string
		wantErr     bool
		unreachable bool
	}{
		{name: "a document", path: "/client.json", want: `{"client_id": "x"}`},
		{name: "none there", path: "/missing.json", wantErr: true},
		{name: "too big", path: "/big.json", wantErr: true},
		{name: "a redirect, not followed", path: "/moved.json", wantErr: true},
		{name: "an address runs may not reach", path: "/client.json", except: []string{"127.0.0.0/8", "::1/128"}, wantErr: true, unreachable: true},
		{name: "not https", path: "/client.json", plain: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, err := New(tt.except)
			if err != nil {
				t.Fatalf("New() = %v", err)
			}
			// Trust the test server's certificate, as a real document's is trusted through the system's roots.
			f.client.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			address := server.URL + tt.path
			if tt.plain {
				address = "http" + strings.TrimPrefix(address, "https")
			}
			got, err := f.Fetch(context.Background(), address)
			if (err != nil) != tt.wantErr || string(got) != tt.want || errors.Is(err, ErrUnreachable) != tt.unreachable {
				t.Errorf("Fetch() = %q, %v; want %q, error %t, unreachable %t", got, err, tt.want, tt.wantErr, tt.unreachable)
			}
		})
	}
}
