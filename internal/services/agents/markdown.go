package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/google/uuid"
)

// Markdown renders what people and agents write about a task in Markdown, its instructions, the agent's messages and
// its summary, as HTML that runs nothing, as a chat message's is: an adapter implements it.
type Markdown interface {
	// RenderText renders text, written in organization orgID, whose slug is org, on its Console page at path, a
	// path under the organization's pages: its relative links resolve beside that page, its @usernames mention
	// the organization's people and agents, and its citations link the organization's branches.
	RenderText(ctx context.Context, text, org string, orgID uuid.UUID, path string) (string, error)
}

// WithMarkdown has s render the Markdown of its tasks' summaries and transcripts with m. Call it while wiring, before
// the service serves; without it, their HTML stays empty.
func (s *Service) WithMarkdown(m Markdown) *Service {
	s.markdown = m
	return s
}

// taskPage is the path of t's Console page under its organization's pages, beside which its Markdown's relative
// links resolve.
func taskPage(t Task) string {
	return "agents/" + t.Agent.ID.String() + "/tasks/" + strconv.FormatInt(t.Number, 10)
}

// render renders text, written on task t, as HTML; empty for no text, or where s renders no Markdown.
func (s *Service) render(ctx context.Context, t Task, text string) (string, error) {
	if s.markdown == nil || text == "" {
		return "", nil
	}
	html, err := s.markdown.RenderText(ctx, text, t.OrgSlug, t.OrgID, taskPage(t))
	if err != nil {
		return "", fmt.Errorf("rendering the Markdown of task %d: %w", t.Number, err)
	}
	return html, nil
}

// renderSummary renders t's summary into its SummaryHTML.
func (s *Service) renderSummary(ctx context.Context, t *Task) error {
	html, err := s.render(ctx, *t, t.Summary)
	t.SummaryHTML = html
	return err
}

// entryText is the Markdown an entry's body says: an input's or a turn's text, or a state entry's summary. A tool's
// result is its output, which no one wrote as Markdown, and a body that isn't an object says nothing.
func entryText(e Entry) string {
	var body struct {
		Text    string `json:"text"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(e.Body, &body); err != nil {
		return "" // a body whose text isn't text says nothing to render
	}
	switch e.Kind {
	case EntryInput, EntryTurn:
		return body.Text
	case EntryState:
		return body.Summary
	default:
		return ""
	}
}

// renderEntries renders what each of entries, of task t's transcript, says in Markdown into its HTML.
func (s *Service) renderEntries(ctx context.Context, t Task, entries []Entry) error {
	for i := range entries {
		html, err := s.render(ctx, t, entryText(entries[i]))
		if err != nil {
			return fmt.Errorf("rendering entry %d: %w", entries[i].Seq, err)
		}
		entries[i].HTML = html
	}
	return nil
}
