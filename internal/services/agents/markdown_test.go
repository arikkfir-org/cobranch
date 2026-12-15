package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
)

// markdown is a Markdown that renders text as its organization's slug, its page and the text, and fails on "fail".
type markdown struct{ orgID uuid.UUID }

func (m markdown) RenderText(_ context.Context, text, org string, orgID uuid.UUID, path string) (string, error) {
	if text == "fail" {
		return "", errors.New("cannot render")
	}
	if orgID != m.orgID {
		return "", errors.New("another organization's text")
	}
	return "<p>" + org + " " + path + ": " + text + "</p>", nil
}

// ended has task end with summary, or with a failure for an empty summary, through its own token.
func ended(t *testing.T, f *fixture, task agents.Task, summary string) {
	t.Helper()
	f.store.SetState(f.org, task.Number, agents.TaskRunning)
	body := `{"state":"failed","reason":"broke"}`
	if summary != "" {
		raw, err := json.Marshal(map[string]string{"state": "succeeded", "summary": summary})
		if err != nil {
			t.Fatal(err)
		}
		body = string(raw)
	}
	if _, _, err := f.service.Append(working(context.Background(), task), agentViewer(task), f.org, task.Number,
		agents.Entry{Seq: 1, Kind: agents.EntryState, Body: json.RawMessage(body)}); err != nil {
		t.Fatal(err)
	}
}

func TestTaskSummaryHTML(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.OrgSlugs[f.org] = "acme"
	scout := f.agent(t, f.olive, "Scout")
	done, failed, broken := f.assign(t, f.mel, scout, "Tidy up", uuid.Nil), f.assign(t, f.mel, scout, "Sweep", uuid.Nil), f.assign(t, f.mel, scout, "Mop", uuid.Nil)
	ended(t, f, done, "Tidied **all** of it")
	ended(t, f, failed, "")
	ended(t, f, broken, "fail")
	f.service.WithMarkdown(markdown{orgID: f.org})
	page := "agents/" + scout.ID.String() + "/tasks/"
	tests := []struct {
		name    string
		task    agents.Task
		want    string
		wantErr bool
	}{
		{name: "a summary, rendered on its task's page", task: done, want: "<p>acme " + page + "1: Tidied **all** of it</p>"},
		{name: "no summary", task: failed, want: ""},
		{name: "a summary that fails to render", task: broken, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.service.Task(context.Background(), f.mel, f.org, tt.task.Number)
			if (err != nil) != tt.wantErr || got.SummaryHTML != tt.want {
				t.Errorf("Task() = %q, %v; want %q, error %v", got.SummaryHTML, err, tt.want, tt.wantErr)
			}
		})
	}
	t.Run("a list renders each summary", func(t *testing.T) {
		page, err := f.service.Tasks(context.Background(), f.mel, f.org, agents.TaskFilter{Before: broken.Number}, 10)
		if err != nil || len(page.Tasks) != 2 || page.Tasks[1].SummaryHTML != tests[0].want || page.Tasks[0].SummaryHTML != "" {
			t.Errorf("Tasks() = %+v, %v", page.Tasks, err)
		}
	})
}

func TestTranscriptHTML(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.OrgSlugs[f.org] = "acme"
	scout := f.agent(t, f.olive, "Scout")
	task := f.assign(t, f.mel, scout, "Tidy up", uuid.Nil)
	f.store.SetState(f.org, task.Number, agents.TaskRunning)
	bodies := []struct {
		kind agents.EntryKind
		body string
	}{
		{agents.EntryInput, `{"text":"Tidy **up**"}`},
		{agents.EntryTurn, `{"text":"On it","calls":[{"id":"c1","name":"shell"}]}`},
		{agents.EntryResult, `{"callId":"c1","text":"**not** Markdown"}`},
		{agents.EntryTurn, `{"calls":[]}`},
		{agents.EntryTurn, `{"text":7}`},
		{agents.EntryState, `{"state":"succeeded","summary":"Tidied"}`},
	}
	for i, b := range bodies {
		if _, _, err := f.service.Append(working(context.Background(), task), agentViewer(task), f.org, task.Number,
			agents.Entry{Seq: i + 1, Kind: b.kind, Body: json.RawMessage(b.body)}); err != nil {
			t.Fatal(err)
		}
	}
	page := "acme agents/" + scout.ID.String() + "/tasks/1: "
	tests := []struct {
		name     string
		markdown agents.Markdown
		want     []string
	}{
		{name: "without Markdown, no HTML", want: []string{"", "", "", "", "", ""}},
		{name: "inputs, turns and summaries rendered; results, no text and text that isn't text not",
			markdown: markdown{orgID: f.org}, want: []string{"<p>" + page + "Tidy **up**</p>", "<p>" + page + "On it</p>", "", "", "", "<p>" + page + "Tidied</p>"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f.service.WithMarkdown(tt.markdown)
			entries, err := f.service.Transcript(context.Background(), f.mel, f.org, task.Number, 0, 10)
			if err != nil || len(entries) != len(tt.want) {
				t.Fatalf("Transcript() = %d entries, %v; want %d", len(entries), err, len(tt.want))
			}
			for i, e := range entries {
				if e.HTML != tt.want[i] {
					t.Errorf("entry %d HTML = %q, want %q", e.Seq, e.HTML, tt.want[i])
				}
			}
		})
	}
}

func TestAppendHTML(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.store.OrgSlugs[f.org] = "acme"
	f.service.WithMarkdown(markdown{orgID: f.org})
	scout := f.agent(t, f.olive, "Scout")
	task := f.assign(t, f.mel, scout, "Tidy up", uuid.Nil)
	f.store.SetState(f.org, task.Number, agents.TaskRunning)
	page := "acme agents/" + scout.ID.String() + "/tasks/1: "
	tests := []struct {
		name  string
		entry agents.Entry
		want  string
	}{
		{name: "a turn's text, rendered", entry: agents.Entry{Seq: 1, Kind: agents.EntryTurn, Body: json.RawMessage(`{"text":"On **it**"}`)}, want: "<p>" + page + "On **it**</p>"},
		{name: "the same turn again, rendered as it was", entry: agents.Entry{Seq: 1, Kind: agents.EntryTurn, Body: json.RawMessage(`{"text":"On **it**"}`)}, want: "<p>" + page + "On **it**</p>"},
		{name: "a summary, rendered", entry: agents.Entry{Seq: 2, Kind: agents.EntryState, Body: json.RawMessage(`{"state":"succeeded","summary":"Tidied"}`)}, want: "<p>" + page + "Tidied</p>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := f.service.Append(working(context.Background(), task), agentViewer(task), f.org, task.Number, tt.entry)
			if err != nil || got.HTML != tt.want {
				t.Errorf("Append() = %q, %v; want %q", got.HTML, err, tt.want)
			}
		})
	}
}
