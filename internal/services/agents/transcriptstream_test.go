package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/orgs"
)

// streamedTask is a running task that Mel assigned to Scout, with no repository, in a fixture whose service hears n.
type streamedTask struct {
	f    *fixture
	n    *livetest.Notifier
	task agents.Task
	// recorded counts the entries recorded so far.
	recorded int
}

// newStreamedTask starts a task to stream: Scout's task "Tidy up", assigned by Mel, which the controller started.
func newStreamedTask(t *testing.T) *streamedTask {
	t.Helper()
	f := newFixture(t)
	n := &livetest.Notifier{}
	f.service.WithNotifier(n)
	task := f.assign(t, f.mel, f.agent(t, f.olive, "Scout"), "Tidy up", uuid.Nil)
	f.store.SetState(f.org, task.Number, agents.TaskRunning)
	return &streamedTask{f: f, n: n, task: task}
}

// record records the task's next entry, of kind, with body, as its own token does.
func (s *streamedTask) record(t *testing.T, kind agents.EntryKind, body string) {
	t.Helper()
	e := agents.Entry{Seq: s.recorded + 1, Kind: kind, Body: json.RawMessage(body)}
	if _, _, err := s.f.service.Append(working(context.Background(), s.task), agentViewer(s.task), s.f.org, s.task.Number, e); err != nil {
		t.Fatalf("Append(%d) = %v", e.Seq, err)
	}
	s.recorded++
}

// turns records count turns of the model, each with a body of about size bytes.
func (s *streamedTask) turns(t *testing.T, count, size int) {
	t.Helper()
	for range count {
		s.record(t, agents.EntryTurn, `{"text":"`+strings.Repeat("x", size)+`"}`)
	}
}

// finish records that the task succeeded.
func (s *streamedTask) finish(t *testing.T) {
	t.Helper()
	s.record(t, agents.EntryState, `{"state":"succeeded","summary":"Tidied"}`)
}

// described is a transcript stream's event as a test names it: "state running", "entries 1-3" or "end succeeded".
func described(e agents.TranscriptEvent) string {
	switch {
	case e.Kind != agents.TranscriptEventEntries:
		return string(e.Kind) + " " + string(e.Task.State)
	case len(e.Entries) == 1:
		return fmt.Sprintf("entries %d", e.Entries[0].Seq)
	}
	return fmt.Sprintf("entries %d-%d", e.Entries[0].Seq, e.Entries[len(e.Entries)-1].Seq)
}

// received names the next count events the stream sends, and "closed" once it closes, waiting a few seconds at most
// for each, then any more it sends before it falls quiet for a moment: a busy machine can slow a stream past a moment
// between two events.
func received(events <-chan agents.TranscriptEvent, count int) []string {
	out := []string{}
	for {
		wait := 5 * time.Second
		if len(out) >= count {
			wait = 300 * time.Millisecond
		}
		select {
		case e, open := <-events:
			if !open {
				return append(out, "closed")
			}
			out = append(out, described(e))
		case <-time.After(wait):
			return out
		}
	}
}

// followTranscriptCase is a case of TestFollowTranscript.
type followTranscriptCase struct {
	name string
	// before records what the task's transcript holds before the stream opens.
	before func(t *testing.T, s *streamedTask)
	viewer func(f *fixture) agents.Viewer
	after  int
	want   []string
	// then changes the task while the stream is open, and wakes the stream as PostgreSQL would.
	then     func(t *testing.T, s *streamedTask)
	wantThen []string
}

// followTranscriptCases are the cases of TestFollowTranscript.
var followTranscriptCases = []followTranscriptCase{
	{name: "a task that ended sends its entries, then its end", before: func(t *testing.T, s *streamedTask) { s.turns(t, 2, 10); s.finish(t) },
		want: []string{"state succeeded", "entries 1-3", "end succeeded", "closed"}},
	{name: "an entry recorded while the stream is open", before: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10) },
		want: []string{"state running", "entries 1"},
		then: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10); s.n.Wake(s.task.ID) }, wantThen: []string{"entries 2"}},
	{name: "the task's end while the stream is open", before: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10) },
		want: []string{"state running", "entries 1"},
		then: func(t *testing.T, s *streamedTask) { s.finish(t); s.n.Wake(s.task.ID) }, wantThen: []string{"entries 2", "end succeeded", "closed"}},
	{name: "a change of the task while the stream is open", before: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10) },
		want: []string{"state running", "entries 1"},
		then: func(_ *testing.T, s *streamedTask) {
			s.f.store.SetState(s.f.org, s.task.Number, agents.TaskWaiting)
			s.n.Wake(s.f.org)
		}, wantThen: []string{"state waiting"}},
	{name: "a wake that changed nothing", before: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10) },
		want: []string{"state running", "entries 1"}, then: func(_ *testing.T, s *streamedTask) { s.n.Wake(s.f.org) }, wantThen: []string{}},
	{name: "a resume sends only the entries after the last one", before: func(t *testing.T, s *streamedTask) { s.turns(t, 3, 10) },
		after: 2, want: []string{"state running", "entries 3"}},
	{name: "a resume past the end", before: func(t *testing.T, s *streamedTask) { s.turns(t, 2, 10); s.finish(t) },
		after: 3, want: []string{"state succeeded", "end succeeded", "closed"}},
	{name: "big entries go in events of their own", before: func(t *testing.T, s *streamedTask) { s.turns(t, 3, 200<<10); s.finish(t) },
		want: []string{"state succeeded", "entries 1", "entries 2", "entries 3-4", "end succeeded", "closed"}},
	{name: "a viewer who reads the task but not its transcript", before: func(t *testing.T, s *streamedTask) { s.turns(t, 2, 10); s.finish(t) },
		viewer: func(f *fixture) agents.Viewer { return f.max }, want: []string{"state succeeded", "end succeeded", "closed"}},
	{name: "the organization's admin", before: func(t *testing.T, s *streamedTask) { s.turns(t, 1, 10); s.finish(t) },
		viewer: func(f *fixture) agents.Viewer { return f.stu }, want: []string{"state succeeded", "entries 1-2", "end succeeded", "closed"}},
}

func TestFollowTranscript(t *testing.T) {
	t.Parallel()
	for _, tt := range followTranscriptCases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newStreamedTask(t)
			tt.before(t, s)
			v := s.f.mel
			if tt.viewer != nil {
				v = tt.viewer(s.f)
			}
			events, err := s.f.service.FollowTranscript(t.Context(), v, s.f.org, s.task.Number, tt.after)
			if err != nil {
				t.Fatal(err)
			}
			if got := received(events, len(tt.want)); strings.Join(got, ", ") != strings.Join(tt.want, ", ") {
				t.Errorf("events = %v; want %v", got, tt.want)
			}
			if tt.then == nil {
				return
			}
			tt.then(t, s)
			if got := received(events, len(tt.wantThen)); strings.Join(got, ", ") != strings.Join(tt.wantThen, ", ") {
				t.Errorf("events after the change = %v; want %v", got, tt.wantThen)
			}
		})
	}
}

func TestFollowTranscriptRefuses(t *testing.T) {
	t.Parallel()
	s := newStreamedTask(t)
	tests := []struct {
		name   string
		viewer agents.Viewer
		number int64
		want   error
	}{
		{name: "someone outside the organization", viewer: s.f.nia, number: s.task.Number, want: orgs.ErrNotFound},
		{name: "a task that isn't there", viewer: s.f.mel, number: s.task.Number + 10, want: orgs.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := s.f.service.FollowTranscript(t.Context(), tt.viewer, s.f.org, tt.number, 0); !errors.Is(err, tt.want) {
				t.Errorf("FollowTranscript() = %v; want %v", err, tt.want)
			}
		})
	}
}

// TestFollowTranscriptStops checks that closing a stream stops it, and drops what wakes it.
func TestFollowTranscriptStops(t *testing.T) {
	t.Parallel()
	s := newStreamedTask(t)
	ctx, cancel := context.WithCancel(t.Context())
	events, err := s.f.service.FollowTranscript(ctx, s.f.mel, s.f.org, s.task.Number, 0)
	if err != nil {
		t.Fatal(err)
	}
	<-events
	if s.n.Watching(s.task.ID) != 1 || s.n.Watching(s.f.org) != 1 {
		t.Fatalf("watchers of the task and its organization = %d, %d; want 1 each", s.n.Watching(s.task.ID), s.n.Watching(s.f.org))
	}
	cancel()
	if got := received(events, 1); len(got) == 0 || got[len(got)-1] != "closed" {
		t.Fatalf("events after closing = %v; want the channel closed", got)
	}
	deadline := time.Now().Add(time.Second)
	for (s.n.Watching(s.task.ID) != 0 || s.n.Watching(s.f.org) != 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.n.Watching(s.task.ID) != 0 || s.n.Watching(s.f.org) != 0 {
		t.Errorf("watchers left of the task and its organization = %d, %d; want 0", s.n.Watching(s.task.ID), s.n.Watching(s.f.org))
	}
}
