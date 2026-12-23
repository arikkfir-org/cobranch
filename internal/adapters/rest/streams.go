package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"cobranch.dev/internal/adapters/server"
)

// The bounds of a stream of server-sent events, such as a running job's log.
const (
	// streamKeepAlive is how long a stream waits without an event before it writes a comment. Proxies close a
	// connection that stays quiet too long, and the comment keeps it open.
	streamKeepAlive = 15 * time.Second
	// maxStream is how long a stream stays open at most. The client then opens it again, from where it stopped.
	maxStream = time.Hour
)

// serverEvent is one event of a stream of server-sent events: its name, its ID when it has one, and its data, which
// the stream writes as one line of JSON.
type serverEvent struct {
	name string
	id   string
	data any
}

// frame writes the event as the stream sends it
// (https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation).
func (e serverEvent) frame() ([]byte, error) {
	data, err := json.Marshal(e.data)
	if err != nil {
		return nil, fmt.Errorf("encoding event %s: %w", e.name, err)
	}
	var b bytes.Buffer
	b.WriteString("event: " + e.name + "\n")
	if e.id != "" {
		b.WriteString("id: " + e.id + "\n")
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	return b.Bytes(), nil
}

// keepAliveFrame is the comment a stream writes while no event comes.
var keepAliveFrame = []byte(": keepalive\n\n")

// openStream opens a stream for the caller of the request ctx belongs to. It answers the stream's context, which ends
// once the stream has lasted maxStream or the server stops, and the function that closes it. Past the caller's limit
// of streams, it refuses with 429 code.
func openStream(ctx context.Context, code string) (context.Context, func(), error) {
	release, err := server.OpenStream(ctx)
	if errors.Is(err, server.ErrTooManyStreams) {
		return nil, nil, refuse(http.StatusTooManyRequests, code, "Close one of your streams, or wait for one to end.")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("opening a stream: %w", err)
	}
	ctx, stop := server.UntilStopping(ctx)
	ctx, cancel := context.WithTimeout(ctx, maxStream)
	return ctx, func() {
		cancel()
		stop()
		release()
	}, nil
}

// eventFrames writes each of a stream's events as event names it, and sends its frame, until the events end or ctx
// ends. An event it can't write ends the stream, and it logs it.
func eventFrames[T any](ctx context.Context, events <-chan T, event func(T) (serverEvent, error)) <-chan []byte {
	out := make(chan []byte)
	go func() {
		defer close(out)
		for e := range events {
			frame, err := frameOf(e, event)
			if err != nil {
				slog.ErrorContext(ctx, "Writing a stream's event failed", "error", err)
				return
			}
			select {
			case out <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// frameOf is the frame of e, as event names it.
func frameOf[T any](e T, event func(T) (serverEvent, error)) ([]byte, error) {
	named, err := event(e)
	if err != nil {
		return nil, err
	}
	return named.frame()
}

// eventStream answers a stream of server-sent events. It writes each frame as frames sends it, and flushes it at once,
// until frames closes. While no frame comes, it writes a comment every keepAlive.
type eventStream struct {
	frames    <-chan []byte
	keepAlive time.Duration
	// close ends what sends the frames, and gives back the caller's stream, once the stream is done.
	close func()
}

// write writes the stream to w. A client that is gone ends it. Streams end that way, so it is no failure.
func (s eventStream) write(w http.ResponseWriter) error {
	defer s.close()
	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher := http.NewResponseController(w)
	if err := flusher.Flush(); err != nil {
		return nil // the client is gone
	}
	keepAlive := time.NewTicker(s.keepAlive)
	defer keepAlive.Stop()
	for {
		frame := keepAliveFrame
		select {
		case next, open := <-s.frames:
			if !open {
				return nil
			}
			frame = next
			keepAlive.Reset(s.keepAlive)
		case <-keepAlive.C:
		}
		if _, err := w.Write(frame); err != nil {
			return nil // the client is gone
		}
		if err := flusher.Flush(); err != nil {
			return nil // the client is gone
		}
	}
}
