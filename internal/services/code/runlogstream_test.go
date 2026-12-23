package code_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/repos"
)

// pod is code.LiveLogs over one running run's pod, whose steps and lines a test sends. It records how each log was
// followed, and the contexts of the follows and the watch, to see them end.
type pod struct {
	live
	steps chan []jobs.Step
	lines map[string]chan jobs.LogLine
	mu    sync.Mutex
	// follows say how each log was followed: its container, the lines it skipped and the values it hid.
	follows  []string
	watches  int
	contexts []context.Context
}

func newPod() *pod {
	return &pod{steps: make(chan []jobs.Step), lines: map[string]chan jobs.LogLine{
		code.CheckoutContainer: make(chan jobs.LogLine), "main": make(chan jobs.LogLine)}}
}

func (p *pod) Masked(context.Context, uuid.UUID, uuid.UUID) ([]string, error) {
	return []string{"s3cret"}, nil
}

func (p *pod) FollowLog(ctx context.Context, _, _ uuid.UUID, container string, masked []string, skip int, limit int64) (<-chan jobs.LogLine, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.follows = append(p.follows, fmt.Sprintf("%s after %d hiding %q, at most %d bytes", container, skip, masked, limit))
	p.contexts = append(p.contexts, ctx)
	return p.lines[container], nil
}

func (p *pod) WatchPod(ctx context.Context, _, _ uuid.UUID) (<-chan []jobs.Step, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watches++
	p.contexts = append(p.contexts, ctx)
	return p.steps, nil
}

// runStream is a run's stream under test: the fixture, the run's pod and notifier, and the events it sends.
type runStream struct {
	t        *testing.T
	f        *fixture
	pod      *pod
	notifier *livetest.Notifier
	events   <-chan code.RunLogEvent
	cancel   context.CancelFunc
}

// streamStep is one step of a stream's test: the test plays the run's part, or names the event the stream sends next.
type streamStep struct {
	do   func(s *runStream)
	want string
}

// give sends v on ch, or fails after a few seconds.
func give[T any](t *testing.T, ch chan<- T, v T) {
	t.Helper()
	select {
	case ch <- v:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream took nothing")
	}
}

// podIs has the pod's watch send its steps, each "container:state".
func podIs(steps ...string) streamStep {
	return streamStep{do: func(s *runStream) {
		var out []jobs.Step
		for _, step := range steps {
			name, state, _ := strings.Cut(step, ":")
			out = append(out, jobs.Step{Name: name, State: jobs.StepState(state)})
		}
		give(s.t, s.pod.steps, out)
	}}
}

// logs has a container write texts, each a line.
func logs(container string, texts ...string) streamStep {
	return streamStep{do: func(s *runStream) {
		for _, text := range texts {
			give(s.t, s.pod.lines[container], jobs.LogLine{Text: text, At: now})
		}
	}}
}

// logEnds ends a container's log.
func logEnds(container string) streamStep {
	return streamStep{do: func(s *runStream) { close(s.pod.lines[container]) }}
}

// runIs changes the run's state and tells the stream.
func runIs(state jobs.State) streamStep {
	return streamStep{do: func(s *runStream) {
		r := &s.f.store.RunList[s.f.repo][0]
		r.State = state
		r.Version++
		s.notifier.Wake(s.f.repo)
	}}
}

// sends names the event the stream sends next: "closed" once it closed.
func sends(event string) streamStep {
	return streamStep{want: event}
}

// eventName names e: its kind and what it holds. A lines event of more than three lines names their count.
func eventName(e code.RunLogEvent) string {
	switch e.Kind {
	case code.LogEventSteps:
		var steps []string
		for _, step := range e.Steps {
			steps = append(steps, step.Name+":"+string(step.State))
		}
		return "steps " + strings.Join(steps, " ")
	case code.LogEventLines:
		var texts []string
		for _, line := range e.Lines.Lines {
			texts = append(texts, line.Text)
		}
		lines := fmt.Sprintf("%q", texts)
		if len(texts) > 3 {
			lines = fmt.Sprintf("%d lines", len(texts))
		}
		return fmt.Sprintf("lines %s from %d %s, sent %s", e.Lines.Container, e.Lines.FromLine, lines, e.Sent)
	}
	return string(e.Kind) + " " + string(e.Run.State)
}

// next names the event the stream sends next, or "closed" once it closed. It fails after a few seconds.
func (s *runStream) next() string {
	s.t.Helper()
	select {
	case e, open := <-s.events:
		if !open {
			return "closed"
		}
		return eventName(e)
	case <-time.After(10 * time.Second):
		s.t.Fatal("the stream sent nothing")
		return ""
	}
}

// runStreamCase is a case of TestFollowRunLog: a run in state, of a job of kind (a script's unless it says), whose
// stream opens after the lines that after counts, and goes through steps. It follows the logs wantFollows names, and watches the pod
// wantWatches times.
type runStreamCase struct {
	name        string
	state       jobs.State
	kind        jobs.Kind
	after       code.LineCounts
	steps       []streamStep
	wantFollows []string
	wantWatches int
}

func TestFollowRunLog(t *testing.T) {
	for _, tt := range runStreamCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := openRunStream(t, tt.state, tt.kind, tt.after)
			for _, step := range tt.steps {
				if step.do != nil {
					step.do(s)
				} else if got := s.next(); got != step.want {
					t.Fatalf("the stream sent %s, want %s", got, step.want)
				}
			}
			s.close()
			if !slices.Equal(s.pod.follows, tt.wantFollows) || s.pod.watches != tt.wantWatches {
				t.Errorf("followed %q and watched the pod %d times, want %q and %d", s.pod.follows, s.pod.watches, tt.wantFollows, tt.wantWatches)
			}
		})
	}
}

// runStreamCases are TestFollowRunLog's cases.
func runStreamCases() []runStreamCase {
	thousand := make([]string, 1001)
	for i := range thousand {
		thousand[i] = fmt.Sprint(i + 1)
	}
	return []runStreamCase{
		{name: "an ended run: its state, then its end", state: jobs.StateSucceeded,
			steps: []streamStep{sends("state succeeded"), sends("end succeeded"), sends("closed")}},
		{name: "a running run's steps, and each log's lines of a moment as one event", state: jobs.StateRunning,
			steps: []streamStep{sends("state running"),
				podIs("cobranch-checkout:running", "main:waiting"), sends("steps cobranch-checkout:running main:waiting"),
				logs("cobranch-checkout", "cloning", "cloned"), sends(`lines cobranch-checkout from 1 ["cloning" "cloned"], sent cobranch-checkout:2`),
				logEnds("cobranch-checkout"), podIs("cobranch-checkout:succeeded", "main:running"),
				sends("steps cobranch-checkout:succeeded main:running"),
				logs("main", "make"), sends(`lines main from 1 ["make"], sent cobranch-checkout:2,main:1`)},
			wantFollows: []string{`cobranch-checkout after 0 hiding ["s3cret"], at most 1048576 bytes`, `main after 0 hiding ["s3cret"], at most 1048576 bytes`},
			wantWatches: 1},
		{name: "the lines a client has, skipped", state: jobs.StateRunning, after: code.LineCounts{"main": 3},
			steps: []streamStep{sends("state running"), podIs("main:running"), sends("steps main:running"),
				logs("main", "four"), sends(`lines main from 4 ["four"], sent main:4`)},
			wantFollows: []string{`main after 3 hiding ["s3cret"], at most 1048576 bytes`}, wantWatches: 1},
		{name: "a thousand lines an event at most", state: jobs.StateRunning,
			steps: []streamStep{sends("state running"), podIs("main:running"), sends("steps main:running"),
				logs("main", thousand...), sends("lines main from 1 1000 lines, sent main:1000"), sends(`lines main from 1001 ["1001"], sent main:1001`)},
			wantFollows: []string{`main after 0 hiding ["s3cret"], at most 1048576 bytes`}, wantWatches: 1},
		{name: "the end, after the last lines", state: jobs.StateRunning,
			steps: []streamStep{sends("state running"), podIs("main:running"), sends("steps main:running"),
				logs("main", "done"), logEnds("main"), runIs(jobs.StateSucceeded),
				sends(`lines main from 1 ["done"], sent main:1`), sends("end succeeded"), sends("closed")},
			wantFollows: []string{`main after 0 hiding ["s3cret"], at most 1048576 bytes`}, wantWatches: 1},
		{name: "a queued run, and its pod once it runs", state: jobs.StateQueued,
			steps: []streamStep{sends("state queued"), runIs(jobs.StateRunning), sends("state running"),
				podIs("main:waiting"), sends("steps main:waiting")},
			wantWatches: 1},
		{name: "a webhook's run has no pod", state: jobs.StateRunning, kind: jobs.KindWebhook,
			steps: []streamStep{sends("state running"), runIs(jobs.StateFailed), sends("end failed"), sends("closed")}},
		{name: "an agent's run has no pod", state: jobs.StateRunning, kind: jobs.KindAgent,
			steps: []streamStep{sends("state running"), runIs(jobs.StateSucceeded), sends("end succeeded"), sends("closed")}},
		{name: "a run that is gone ends the stream", state: jobs.StateRunning,
			steps: []streamStep{sends("state running"), {do: func(s *runStream) {
				s.f.store.RunList[s.f.repo] = nil
				s.notifier.Wake(s.f.repo)
			}}, sends("closed")},
			wantWatches: 1},
	}
}

// openRunStream adds a run in state, of a job of kind (a script's unless it says), and opens its stream after the lines
// that after counts.
func openRunStream(t *testing.T, state jobs.State, kind jobs.Kind, after code.LineCounts) *runStream {
	t.Helper()
	f := newFixture()
	run := code.Run{State: state, OrgID: uuid.New(), Definition: jobs.Job{Script: "make"}}
	switch kind {
	case jobs.KindWebhook:
		run.Definition = jobs.Job{Webhook: &jobs.Webhook{URL: "https://hooks.example.com"}}
	case jobs.KindAgent:
		run.Definition = jobs.Job{Agent: &jobs.Agent{Name: "scout"}}
	}
	if state != jobs.StateQueued {
		started := now
		run.StartedAt = &started
	}
	r := f.store.AddRun(f.repo, run)
	s := &runStream{t: t, f: f, pod: newPod(), notifier: &livetest.Notifier{}}
	f.service.WithRunLogs(nil, s.pod, 1<<20).WithNotifier(s.notifier)
	if _, err := f.service.FollowRunLog(t.Context(), f.nia, f.repo, r.Number, nil); !errors.Is(err, repos.ErrNotFound) {
		t.Fatalf("a viewer who doesn't read the repository follows it: %v, want %v", err, repos.ErrNotFound)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	events, err := f.service.FollowRunLog(ctx, f.max, f.repo, r.Number, maps.Clone(after))
	if err != nil {
		t.Fatalf("FollowRunLog() error = %v", err)
	}
	s.events, s.cancel = events, cancel
	return s
}

// close leaves the stream as a client does, and checks that it stopped the pod's watch, the logs' follows and its
// wakes.
func (s *runStream) close() {
	s.t.Helper()
	s.cancel()
	for got := s.next(); got != "closed"; got = s.next() {
		s.t.Logf("the stream sent %s as it closed", got)
	}
	s.pod.mu.Lock()
	defer s.pod.mu.Unlock()
	for _, ctx := range s.pod.contexts {
		if ctx.Err() == nil {
			s.t.Error("a follow or the watch goes on once the stream closed")
		}
	}
	if n := s.notifier.Watching(s.f.repo); n != 0 {
		s.t.Errorf("%d wakes go on once the stream closed", n)
	}
}

func TestLineCounts(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		want    code.LineCounts
		wantErr bool
	}{
		{name: "each log's count, by name", text: "cobranch-checkout:14,main:120", want: code.LineCounts{"cobranch-checkout": 14, "main": 120}},
		{name: "none yet", text: "", want: code.LineCounts{}},
		{name: "a count of none", text: "main:0", want: code.LineCounts{"main": 0}},
		{name: "a log without its count", text: "main", wantErr: true},
		{name: "a count without its log", text: ":3", wantErr: true},
		{name: "a count below none", text: "main:-1", wantErr: true},
		{name: "a count that isn't a number", text: "main:x", wantErr: true},
		{name: "an empty part", text: "main:1,,cobranch-checkout:2", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := code.ParseLineCounts(tt.text)
			if tt.wantErr {
				if !errors.Is(err, code.ErrInvalidLineCounts) {
					t.Fatalf("ParseLineCounts(%q) error = %v, want %v", tt.text, err, code.ErrInvalidLineCounts)
				}
				return
			}
			if err != nil || !maps.Equal(got, tt.want) {
				t.Fatalf("ParseLineCounts(%q) = %v, %v, want %v", tt.text, got, err, tt.want)
			}
			if again := got.String(); again != tt.text {
				t.Errorf("String() = %q, want %q", again, tt.text)
			}
		})
	}
}
