package server

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// ErrTooManyStreams refuses a stream to a caller who holds as many open as StreamLimits allow.
var ErrTooManyStreams = errors.New("too many streams open")

// StreamLimits hold each caller to so many streams open at once, such as a running job's log. A stream holds a
// request, and the reads and watches behind it, for as long as it stays open. So a caller may not open them without
// bound. A caller is their session or credential, or the address a visitor came from. A replica holds its own, in
// memory: a caller gets as many on each replica.
type StreamLimits struct {
	perCaller int

	mu           sync.Mutex
	openByCaller map[string]int
}

// NewStreamLimits holds each caller to perCaller streams open at once.
func NewStreamLimits(perCaller int) *StreamLimits {
	return &StreamLimits{perCaller: perCaller, openByCaller: map[string]int{}}
}

// streamLimitsKey keys a request's StreamLimits in its context.
type streamLimitsKey struct{}

// LimitStreams returns next with l in each request's context, so that the API holds each caller's streams to it
// (OpenStream). Serve it inside Authenticate and LimitVisitors: it tells callers apart by what they put there.
func LimitStreams(l *StreamLimits, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), streamLimitsKey{}, l)))
	})
}

// OpenStream counts a stream for the caller of the request ctx belongs to, and answers the function that gives it
// back once the stream closes. Past the caller's limit, it answers ErrTooManyStreams. A request served without
// LimitStreams opens as many as it likes.
func OpenStream(ctx context.Context) (func(), error) {
	l, ok := ctx.Value(streamLimitsKey{}).(*StreamLimits)
	if !ok {
		return func() {}, nil
	}
	caller := callerOf(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.openByCaller[caller] >= l.perCaller {
		return nil, ErrTooManyStreams
	}
	l.openByCaller[caller]++
	var once sync.Once
	return func() { once.Do(func() { l.close(caller) }) }, nil
}

// close gives back one of caller's streams, and forgets a caller who holds none.
func (l *StreamLimits) close(caller string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.openByCaller[caller]--
	if l.openByCaller[caller] <= 0 {
		delete(l.openByCaller, caller)
	}
}

// callerOf names who made the request ctx belongs to: its session, else its credential, else its principal, else
// the address a visitor came from. Requests from an address nobody can read share one name.
func callerOf(ctx context.Context) string {
	if a, ok := auth.Viewer(ctx); ok {
		switch {
		case a.Session.ID != uuid.Nil:
			return "session " + a.Session.ID.String()
		case a.Credential.ID != uuid.Nil:
			return "credential " + a.Credential.ID.String()
		case a.User.ID != uuid.Nil:
			return "principal " + a.User.ID.String()
		}
	}
	draw, _ := ctx.Value(visitorLimitsKey{}).(visitorDraw)
	return "address " + draw.address.String()
}
