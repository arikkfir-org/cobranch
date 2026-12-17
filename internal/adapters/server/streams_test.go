package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// caller is who opens a stream in TestOpenStream: what they signed in with, or nothing, and the address they came from.
type caller struct {
	viewer  *auth.Authentication
	address string
}

// requestContext is the context of a request that caller makes to a server that holds streams to limits: none when
// limits is nil.
func requestContext(limits *StreamLimits, c caller) context.Context {
	var ctx context.Context
	var api http.Handler = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() })
	if limits != nil {
		api = LimitStreams(limits, api)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = c.address + ":40000"
	if c.viewer != nil {
		r = r.WithContext(auth.WithViewer(r.Context(), *c.viewer))
	}
	LimitVisitors(NewVisitorLimits(0, 0, 0), api).ServeHTTP(httptest.NewRecorder(), r)
	return ctx
}

func TestOpenStream(t *testing.T) {
	person := auth.User{ID: uuid.New()}
	laptop := caller{viewer: &auth.Authentication{User: person, Session: auth.Session{ID: uuid.New()}}, address: "192.0.2.1"}
	phone := caller{viewer: &auth.Authentication{User: person, Session: auth.Session{ID: uuid.New()}}, address: "192.0.2.1"}
	key := caller{viewer: &auth.Authentication{User: auth.User{ID: uuid.New()}, Credential: auth.Credential{ID: uuid.New()}}, address: "192.0.2.1"}
	visitor := caller{address: "192.0.2.1"}
	tests := []struct {
		name string
		// first opens as many streams as the limit allows.
		first caller
		// closeOne closes one of first's streams before next opens one.
		closeOne bool
		next     caller
		noLimits bool
		want     error
	}{
		{name: "past a session's limit", first: laptop, next: laptop, want: ErrTooManyStreams},
		{name: "another session of the same person", first: laptop, next: phone},
		{name: "once one closes", first: laptop, closeOne: true, next: laptop},
		{name: "past an API key's limit", first: key, next: key, want: ErrTooManyStreams},
		{name: "past a visitor's address's limit", first: visitor, next: visitor, want: ErrTooManyStreams},
		{name: "a visitor from another address", first: visitor, next: caller{address: "198.51.100.7"}},
		{name: "a server that holds streams to no limits", first: laptop, next: laptop, noLimits: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var limits *StreamLimits
			if !tt.noLimits {
				limits = NewStreamLimits(2)
			}
			var closers []func()
			for range 2 {
				closeStream, err := OpenStream(requestContext(limits, tt.first))
				if err != nil {
					t.Fatalf("OpenStream() within the limit: %v", err)
				}
				closers = append(closers, closeStream)
			}
			if tt.closeOne {
				closers[0]()
			}
			if _, err := OpenStream(requestContext(limits, tt.next)); !errors.Is(err, tt.want) {
				t.Errorf("OpenStream() error = %v, want %v", err, tt.want)
			}
		})
	}
}
