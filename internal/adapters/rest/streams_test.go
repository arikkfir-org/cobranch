package rest

import (
	"errors"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

// goneClient is a client that went away after the stream's header: each write fails.
type goneClient struct{ *httptest.ResponseRecorder }

func (goneClient) Write([]byte) (int, error) { return 0, errors.New("the connection is closed") }

func TestEventStream(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// frames are what the stream sends, each after a pause.
		frames []string
		pause  time.Duration
		gone   bool
		want   string
	}{
		{name: "each frame as it comes, until the frames end", frames: []string{"event: a\ndata: 1\n\n", "event: b\ndata: 2\n\n"},
			want: "event: a\ndata: 1\n\nevent: b\ndata: 2\n\n"},
		{name: "a comment while no frame comes", frames: []string{"event: a\ndata: 1\n\n"}, pause: 120 * time.Millisecond,
			want: ": keepalive\n\nevent: a\ndata: 1\n\n"},
		{name: "the end, once the client is gone", frames: []string{"event: a\ndata: 1\n\n"}, gone: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The test runs on a fake clock. That clock moves only while every goroutine of the test waits. So a busy
			// machine can't put a keep-alive between two frames sent at once.
			synctest.Test(t, func(t *testing.T) {
				frames := sendFrames(tt.frames, tt.pause)
				closed := 0
				rec := httptest.NewRecorder()
				stream := eventStream{frames: frames, keepAlive: 100 * time.Millisecond, close: func() { closed++ }}
				var err error
				if tt.gone {
					err = stream.write(goneClient{rec})
				} else {
					err = stream.write(rec)
				}
				if err != nil || rec.Code != 200 || !rec.Flushed || closed != 1 {
					t.Fatalf("write() = %v, status %d, flushed %t, closed %d times; want nil, 200, flushed, closed once", err, rec.Code, rec.Flushed, closed)
				}
				if got := rec.Body.String(); got != tt.want {
					t.Errorf("stream = %q, want %q", got, tt.want)
				}
			})
		})
	}
}

// sendFrames sends each frame after pause, then closes. It gives up on a frame nobody takes within a second.
func sendFrames(frames []string, pause time.Duration) <-chan []byte {
	out := make(chan []byte)
	go func() {
		defer close(out)
		for _, frame := range frames {
			time.Sleep(pause)
			select {
			case out <- []byte(frame):
			case <-time.After(time.Second):
				return
			}
		}
	}()
	return out
}
