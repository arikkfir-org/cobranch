package agents

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// TranscriptEventKind names what one event of a task's transcript stream holds
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.mdx, "Agents' runs").
type TranscriptEventKind string

// The kinds of event a transcript stream sends.
const (
	// TranscriptEventState holds the task as it stands. A stream sends it when it opens, and each time the task
	// changes while it works.
	TranscriptEventState TranscriptEventKind = "state"
	// TranscriptEventEntries holds new entries of the task's transcript, in order.
	TranscriptEventEntries TranscriptEventKind = "entries"
	// TranscriptEventEnd holds the task as it ended. It is a stream's last event.
	TranscriptEventEnd TranscriptEventKind = "end"
)

// The size of what a transcript stream reads and sends at once.
const (
	// transcriptReadPage is how many entries a stream reads at once.
	transcriptReadPage = 100
	// transcriptEventBytes is how many bytes of bodies one entries event holds at most. An entry bigger than that
	// goes in an event of its own.
	transcriptEventBytes = 256 << 10
)

// TranscriptEvent is one event of a task's transcript stream (FollowTranscript).
type TranscriptEvent struct {
	Kind TranscriptEventKind
	// Task is the task as it stands, in a state event. In the end event, it is the task as it ended.
	Task Task
	// Entries are new entries of the task's transcript, in order, in an entries event. The number of the last one
	// is the event's ID. A client gives it back to carry on after it, as after is for Transcript.
	Entries []Entry
}

// FollowTranscript streams one of the organization's tasks and its transcript while the task works. Whoever reads the
// task may follow it. The stream sends the task at once, and again each time it changes. To a viewer who reads its
// transcript (Transcript), it also sends the entries numbered above after, then each new entry as it is recorded.
// Once the task ends, it sends the end event and closes the channel. The channel also closes once ctx ends, or once
// the task is gone or no longer the viewer's to read. A task that isn't there is orgs.ErrNotFound. A task's page and
// the run page of an agent's run follow it.
func (s *Service) FollowTranscript(ctx context.Context, v Viewer, orgID uuid.UUID, number int64, after int) (<-chan TranscriptEvent, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.FollowTranscript", onOrg(orgID, attribute.Int64("cobranch.task.number", number)))
	defer span.End()
	t, readsEntries, err := s.followable(ctx, v, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "reading the task", err)
	}
	// The task's own row names its organization when it changes, and so does what it spent. A new entry names the
	// task.
	var wake <-chan struct{}
	stopWaking := func() {}
	if s.notifier != nil {
		wake, stopWaking = s.notifier.Watch(orgID, t.ID)
	}
	out := make(chan TranscriptEvent, 1)
	stream := &transcriptStream{service: s, viewer: v, orgID: orgID, number: number, readsEntries: readsEntries, sent: max(after, 0), out: out}
	go func() {
		defer close(out)
		defer stopWaking()
		stream.stream(ctx, wake)
	}()
	return out, nil
}

// followable finds one of the organization's tasks for v to follow, and whether v reads its transcript. Whoever reads
// the transcript reads the task too (readable). Others who read the task follow it without its entries.
func (s *Service) followable(ctx context.Context, v Viewer, orgID uuid.UUID, number int64) (Task, bool, error) {
	t, err := s.readable(ctx, v, orgID, number)
	if errors.Is(err, auth.ErrForbidden) {
		t, err = s.Task(ctx, v, orgID, number)
		return t, false, err
	}
	if err != nil {
		return Task{}, false, err
	}
	// The task's own token finds its task without its summary rendered.
	if t.Summary != "" && t.SummaryHTML == "" {
		err = s.renderSummary(ctx, &t)
	}
	return t, true, err
}

// transcriptStream is one task's stream, as FollowTranscript sends it. Only its goroutine reads and changes it.
type transcriptStream struct {
	service      *Service
	viewer       Viewer
	orgID        uuid.UUID
	number       int64
	readsEntries bool
	// task is the task as the stream sent it last. sentTask says whether it sent it yet.
	task     Task
	sentTask bool
	// sent is the number of the last entry the stream sent. It counts the entries the client already had too.
	sent int
	out  chan<- TranscriptEvent
}

// stream sends the task's events until the task ends or ctx ends. It reads the task and its new entries again each
// time wake receives. It also reads them every live.Poll, for a change it missed.
func (st *transcriptStream) stream(ctx context.Context, wake <-chan struct{}) {
	poll := time.NewTicker(live.Poll)
	defer poll.Stop()
	for {
		ended, ok := st.read(ctx)
		if !ok {
			return
		}
		if ended {
			st.send(ctx, TranscriptEvent{Kind: TranscriptEventEnd, Task: st.task})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-poll.C:
		}
	}
}

// read reads the task, then the entries recorded since the stream last sent one, and sends what is new. It sends the
// task when the stream opens, and again when it changed while it still works. Once it ended, the end event carries
// it. It reports whether the task ended. It reports false for ok when a read failed or ctx ended.
func (st *transcriptStream) read(ctx context.Context) (ended, ok bool) {
	t, readsEntries, err := st.service.followable(ctx, st.viewer, st.orgID, st.number)
	if err != nil {
		st.failed(ctx, "Reading a streamed task failed", err)
		return false, false
	}
	// A viewer who lost the transcript but still reads the task gets no more entries.
	st.readsEntries = st.readsEntries && readsEntries
	ended = !t.State.Active()
	changed := !st.sentTask || (!ended && !reflect.DeepEqual(t, st.task))
	st.task, st.sentTask = t, true
	if changed && !st.send(ctx, TranscriptEvent{Kind: TranscriptEventState, Task: t}) {
		return false, false
	}
	return ended, st.sendEntries(ctx, t)
}

// sendEntries sends the task's entries numbered above the last one the stream sent, in order, to a viewer who reads
// them. It reports false when a read failed or ctx ended.
func (st *transcriptStream) sendEntries(ctx context.Context, t Task) bool {
	if !st.readsEntries {
		return true
	}
	for {
		entries, err := st.service.entries(ctx, t, st.sent, transcriptReadPage)
		if err != nil {
			st.failed(ctx, "Reading a streamed transcript failed", err)
			return false
		}
		for _, batch := range entryBatches(entries, transcriptEventBytes) {
			if !st.send(ctx, TranscriptEvent{Kind: TranscriptEventEntries, Entries: batch}) {
				return false
			}
			st.sent = batch[len(batch)-1].Seq
		}
		if len(entries) < transcriptReadPage {
			return true
		}
	}
}

// send sends e, and reports whether it did before ctx ended.
func (st *transcriptStream) send(ctx context.Context, e TranscriptEvent) bool {
	select {
	case st.out <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// failed logs a read that failed. It logs nothing once ctx ended, or when the task is gone or no longer the viewer's
// to read: the stream then simply ends.
func (st *transcriptStream) failed(ctx context.Context, message string, err error) {
	if ctx.Err() != nil || errors.Is(err, orgs.ErrNotFound) || errors.Is(err, repos.ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
		return
	}
	slog.ErrorContext(ctx, message, "error", err, "org", st.orgID, "task", st.number)
}

// entryBatches splits entries, in order, into the batches that a stream sends as one event each. A batch holds
// maxBytes of bodies at most. An entry bigger than that goes alone.
func entryBatches(entries []Entry, maxBytes int) [][]Entry {
	var batches [][]Entry
	start, size := 0, 0
	for i, e := range entries {
		if i > start && size+len(e.Body) > maxBytes {
			batches = append(batches, entries[start:i])
			start, size = i, 0
		}
		size += len(e.Body)
	}
	if start < len(entries) {
		batches = append(batches, entries[start:])
	}
	return batches
}
