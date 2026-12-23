package rest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// logArchive is code.ArchivedLogs over a map of runs' logs, by run ID.
type logArchive map[uuid.UUID]map[string][]byte

func (a logArchive) Read(_ context.Context, _, runID uuid.UUID) (map[string][]byte, error) {
	return a[runID], nil
}

// withLogs keeps the steps and logs of #1, which withRuns adds, as it ended: its checkout's, its lines with their
// times, and its script's, kept without them, which isn't UTF-8.
func withLogs(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withRuns(func(f *orgFixture) *auth.Authentication {
		first := &f.codeStore.RunList[f.website.ID][0]
		started := first.QueuedAt
		first.StartedAt = &started
		f.codeStore.Steps[first.ID] = []jobs.Step{{Name: "cobranch-checkout", State: jobs.StepSucceeded, StartedAt: &started, EndedAt: &started},
			{Name: "main", State: jobs.StepFailed, ExitCode: 2, Reason: "OOMKilled", StartedAt: &started}}
		f.code.WithRunLogs(logArchive{first.ID: {"main": []byte("go build\nbuilt \xff\n"), "cobranch-checkout": []byte(checkedOutAt + " checked out\n")}}, nil, 0)
		if viewer == nil {
			return nil
		}
		return viewer(f)
	})
}

func TestRunLogsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader reads a run's logs, the checkout's first", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[RunLogs](t, body)
				if len(got.Logs) != 2 || got.Logs[0].Container != "cobranch-checkout" || got.Logs[0].Text != "checked out\n" || got.Logs[0].Times == nil ||
					len(*got.Logs[0].Times) != 1 || (*got.Logs[0].Times)[0].Format(time.RFC3339Nano) != checkedOutAt ||
					got.Logs[1] != (RunLog{Container: "main", Text: "go build\nbuilt �\n"}) {
					t.Errorf("logs = %s", body)
				}
			}},
		{name: "none of a run that hasn't started", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/3/logs"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[RunLogs](t, body); got.Logs == nil || len(got.Logs) != 0 {
					t.Errorf("logs = %s, want an empty list", body)
				}
			}},
		{name: "a run that isn't there", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/9/logs"), wantStatus: 404},
		{name: "someone who can't read it", viewer: withLogs(nia), method: http.MethodGet, path: fixed(runsPath + "/1/logs"), wantStatus: 404},
		{name: "a container's, as UTF-8", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs/main"), wantStatus: 200,
			wantHeader: http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "go build\nbuilt \uFFFD\n" {
					t.Errorf("log = %q", body)
				}
			}},
		{name: "a container's last line", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs/main?lineCount=1"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "built \uFFFD\n" {
					t.Errorf("log = %q, want its last line", body)
				}
			}},
		{name: "a container's lines from the first", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs/main?fromLine=1&lineCount=1"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "go build\n" {
					t.Errorf("log = %q, want its first line", body)
				}
			}},
		{name: "every container's last line, with its time", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs?lineCount=1"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[RunLogs](t, body)
				if len(got.Logs) != 2 || got.Logs[0].Text != "checked out\n" || got.Logs[0].Times == nil || len(*got.Logs[0].Times) != 1 ||
					got.Logs[1] != (RunLog{Container: "main", Text: "built �\n"}) {
					t.Errorf("logs = %s, want each one's last line", body)
				}
			}},
		{name: "no lines", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs/main?lineCount=0"), wantStatus: 400, wantCode: "lines.invalid"},
		{name: "a line before the first", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs?fromLine=0"), wantStatus: 400,
			wantCode: "lines.invalid"},
		{name: "a container that hasn't logged", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/logs/sidecar"),
			wantStatus: 404, wantCode: "log.not_found"},
		{name: "anonymous, who visits a private repository", viewer: withLogs(nil), method: http.MethodGet, path: fixed(runsPath + "/1/logs/main"), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

// checkedOutAt is when #1's checkout logged its one line, in UTC.
const checkedOutAt = "2026-11-01T07:00:03.5Z"

func TestRunStepsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader reads an ended run's steps as they were kept", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/1/steps"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[RunSteps](t, body).Steps
				if len(got) != 2 || got[0].Name != "cobranch-checkout" || got[0].State != RunStepStateSucceeded || got[0].EndedAt == nil ||
					got[1].Name != "main" || got[1].State != RunStepStateFailed || got[1].ExitCode != 2 || got[1].Reason != "OOMKilled" ||
					got[1].StartedAt == nil || got[1].StartedAt.Location() != time.UTC || got[1].EndedAt != nil {
					t.Errorf("steps = %s", body)
				}
			}},
		{name: "none of a run that hasn't started", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/3/steps"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[RunSteps](t, body); got.Steps == nil || len(got.Steps) != 0 {
					t.Errorf("steps = %s, want an empty list", body)
				}
			}},
		{name: "a run that isn't there", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/9/steps"), wantStatus: 404},
		{name: "someone who can't read it", viewer: withLogs(nia), method: http.MethodGet, path: fixed(runsPath + "/1/steps"), wantStatus: 404},
		{name: "anonymous, who visits a private repository", viewer: withLogs(nil), method: http.MethodGet, path: fixed(runsPath + "/1/steps"), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestRunLogStreamAPI(t *testing.T) {
	t.Parallel()
	stream := runsPath + "/1/log-stream"
	runOrgCases(t, []orgCase{
		{name: "an ended run's state, then its end", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(stream), wantStatus: 200,
			wantHeader: http.Header{"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-store"}, "X-Accel-Buffering": {"no"}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := strings.Split(strings.TrimSuffix(string(body), "\n\n"), "\n\n")
				if len(events) != 2 || !strings.HasPrefix(events[0], "event: state\ndata: {") || !strings.HasPrefix(events[1], "event: end\ndata: {") ||
					!strings.Contains(events[1], `"number":1,`) || !strings.Contains(events[1], `"state":"succeeded"`) {
					t.Errorf("stream = %q, want the run's state, then its end", body)
				}
			}},
		{name: "after the lines a client has", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(stream),
			header: http.Header{"Last-Event-Id": {"cobranch-checkout:1,main:2"}}, wantStatus: 200},
		{name: "after an ID the stream never sends", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(stream),
			header: http.Header{"Last-Event-Id": {"main"}}, wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "past the caller's limit of streams", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(stream),
			before: func(f *orgFixture) { f.streamLimits = server.NewStreamLimits(0) }, wantStatus: 429, wantCode: "log_stream.limit"},
		{name: "a run that isn't there", viewer: withLogs(maxReading), method: http.MethodGet, path: fixed(runsPath + "/9/log-stream"), wantStatus: 404},
		{name: "someone who can't read it", viewer: withLogs(nia), method: http.MethodGet, path: fixed(stream), wantStatus: 404},
		{name: "anonymous, who visits a private repository", viewer: withLogs(nil), method: http.MethodGet, path: fixed(stream), wantStatus: 404,
			wantCode: "repository.not_found"},
	})
}

func TestRunLogEvent(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 17, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
	tests := []struct {
		name      string
		event     code.RunLogEvent
		wantFrame string
		wantErr   bool
	}{
		{name: "a log's new lines, with the counts sent as its ID", event: code.RunLogEvent{Kind: code.LogEventLines,
			Lines: code.LogLines{Container: "main", FromLine: 4, Lines: []jobs.LogLine{{Text: "go test", At: at}, {Text: "ok \xff", At: at}}},
			Sent:  code.LineCounts{"main": 5, "cobranch-checkout": 2}},
			wantFrame: "event: lines\nid: cobranch-checkout:2,main:5\n" +
				`data: {"container":"main","fromLine":4,"lines":["go test","ok �"],"times":["2026-12-17T07:00:00Z","2026-12-17T07:00:00Z"]}` + "\n\n"},
		{name: "the run's steps", event: code.RunLogEvent{Kind: code.LogEventSteps, Steps: []jobs.Step{{Name: "main", State: jobs.StepRunning}}},
			wantFrame: "event: steps\n" + `data: {"steps":[{"exitCode":0,"name":"main","reason":"","state":"running"}]}` + "\n\n"},
		{name: "an event a run's stream doesn't have", event: code.RunLogEvent{Kind: "transcript"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame, err := frameOf(tt.event, runLogEvent)
			if (err != nil) != tt.wantErr || string(frame) != tt.wantFrame {
				t.Errorf("frame = %q, %v, want %q, error %t", frame, err, tt.wantFrame, tt.wantErr)
			}
		})
	}
}
