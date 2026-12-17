package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"cobranch.dev/internal/services/agents"
)

// defaultTranscriptPage is how many entries a read holds unless it asks for another number.
const defaultTranscriptPage = 100

// transcriptEntry is e as GraphQL shows it, its body decoded with its numbers as the harness wrote them.
func transcriptEntry(e agents.Entry) (*TranscriptEntry, error) {
	d := json.NewDecoder(bytes.NewReader(e.Body))
	d.UseNumber()
	var body map[string]any
	if err := d.Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding entry %d: %w", e.Seq, err)
	}
	return &TranscriptEntry{Seq: e.Seq, Kind: TranscriptEntryKind(strings.ToUpper(string(e.Kind))), Body: body, HTML: text(e.HTML), CreatedAt: e.CreatedAt.UTC()}, nil
}

// entryInput is in as the domain takes it.
func entryInput(in TranscriptEntryInput) (agents.Entry, error) {
	body, err := json.Marshal(in.Body)
	if err != nil {
		return agents.Entry{}, fmt.Errorf("encoding entry %d: %w", in.Seq, err)
	}
	return agents.Entry{Seq: in.Seq, Kind: agents.EntryKind(strings.ToLower(string(in.Kind))), Body: body}, nil
}

// transcriptEvents sends each of a task's stream's events as the API shows it, until the events end or ctx ends, and
// then closes the stream. An event it can't show ends the stream, and it logs it.
func transcriptEvents(ctx context.Context, events <-chan agents.TranscriptEvent, closeStream func()) <-chan *TaskTranscriptEvent {
	out := make(chan *TaskTranscriptEvent)
	go func() {
		defer close(out)
		defer closeStream()
		for e := range events {
			shown, err := transcriptEvent(e)
			if err != nil {
				slog.ErrorContext(ctx, "Showing a task's stream's event failed", "error", err)
				return
			}
			select {
			case out <- shown:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// transcriptEvent is one event of a task's stream as the API shows it.
func transcriptEvent(e agents.TranscriptEvent) (*TaskTranscriptEvent, error) {
	out := &TaskTranscriptEvent{Kind: TaskTranscriptEventKind(strings.ToUpper(string(e.Kind)))}
	switch e.Kind {
	case agents.TranscriptEventState, agents.TranscriptEventEnd:
		out.Task = task(e.Task)
	case agents.TranscriptEventEntries:
		out.Entries = make([]*TranscriptEntry, 0, len(e.Entries))
		for _, entry := range e.Entries {
			shown, err := transcriptEntry(entry)
			if err != nil {
				return nil, err
			}
			out.Entries = append(out.Entries, shown)
		}
	default:
		return nil, fmt.Errorf("a task's stream has no event %q", e.Kind)
	}
	return out, nil
}
