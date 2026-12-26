package markdown_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// mentionable is a fake code.References: the people and agents of org, by username, and every call it answered.
type mentionable struct {
	org    uuid.UUID
	held   map[string]code.Mention
	asked  [][]string
	failed error
}

func (m *mentionable) Mentionable(_ context.Context, orgID uuid.UUID, usernames []string) ([]code.Mention, error) {
	m.asked = append(m.asked, usernames)
	if m.failed != nil {
		return nil, m.failed
	}
	var out []code.Mention
	for _, name := range usernames {
		if found, ok := m.held[name]; ok && orgID == m.org {
			out = append(out, found)
		}
	}
	return out, nil
}

func (m *mentionable) CitedBranches(context.Context, uuid.UUID, string, []int32) ([]code.CitedBranch, error) {
	return nil, errors.New("no text here cites a branch")
}

func (m *mentionable) CitedIssues(context.Context, uuid.UUID, []code.CitedIssue) ([]code.CitedIssue, error) {
	return nil, errors.New("no text here cites an issue")
}

var (
	mentionOrg = uuid.New()
	dana       = code.Mention{ID: uuid.New(), Kind: auth.KindUser, Username: "dana", DisplayName: "Dana Scully"}
	scout      = code.Mention{ID: uuid.New(), Kind: auth.KindAgent, Username: "scout", DisplayName: "Scout"}
	// danaLink and scoutLink are their mentions as Render writes them.
	danaLink  = `<a href="https://console.example.com/@dana" class="mention" data-username="dana" data-kind="user" data-id="` + dana.ID.String() + `">Dana Scully</a>`
	scoutLink = `<a href="https://console.example.com/@scout" class="mention" data-username="scout" data-kind="agent" data-id="` + scout.ID.String() + `">Scout</a>`
)

// mentionCases are TestMentions': what a text of the organization renders as, and the usernames its one call asks
// about; none for a text that needs no call.
var mentionCases = []struct {
	name      string
	src       string
	want      string
	wantAsked []string
}{
	{name: "a member", src: "Thanks @dana!\n", want: `<p>Thanks ` + danaLink + `!</p>`, wantAsked: []string{"dana"}},
	{name: "an agent", src: "@scout please look\n", want: `<p>` + scoutLink + ` please look</p>`, wantAsked: []string{"scout"}},
	{name: "in any case", src: "cc @Dana\n", want: `<p>cc ` + danaLink + `</p>`, wantAsked: []string{"dana"}},
	{name: "several, asked once", src: "@dana and @scout, and @dana again\n",
		want: `<p>` + danaLink + ` and ` + scoutLink + `, and ` + danaLink + ` again</p>`, wantAsked: []string{"dana", "scout"}},
	{name: "ending a sentence", src: "Ask @dana.\n", want: `<p>Ask ` + danaLink + `.</p>`, wantAsked: []string{"dana"}},
	{name: "in a heading and a list", src: "# For @dana\n\n- @scout\n", want: `<h1 id="user-content-for-dana">For ` + danaLink + `</h1>` + "\n<ul>\n<li>" + scoutLink + `</li>`,
		wantAsked: []string{"dana", "scout"}},
	{name: "a username nobody here holds stays", src: "Hi @nobody\n", want: `<p>Hi @nobody</p>`, wantAsked: []string{"nobody"}},
	{name: "an email", src: "Write to dana@example.com\n", want: `dana@example.com</a>`},
	{name: "after a word", src: "x@dana\n", want: `<p>x@dana</p>`},
	{name: "a package's scope", src: "npm i @dana/tools\n", want: `<p>npm i @dana/tools</p>`},
	{name: "a host", src: "@dana.example.com\n", want: `<p>@dana.example.com</p>`},
	{name: "with an underscore", src: "@dana_x\n", want: `<p>@dana_x</p>`},
	{name: "not a username's shape", src: "@-dana @dana--x\n", want: `<p>@-dana @dana--x</p>`},
	{name: "longer than a username", src: "@" + strings.Repeat("d", 40) + "\n", want: `<p>@` + strings.Repeat("d", 40) + `</p>`},
	{name: "in inline code", src: "`@dana`\n", want: `<p><code>@dana</code></p>`},
	{name: "in a code block", src: "```\n@dana\n```\n", want: `<pre><code>@dana`},
	{name: "in a link's text", src: "[@dana](https://example.org)\n", want: `rel="nofollow">@dana</a>`},
	{name: "a writer's own mention keeps nothing of it", src: `<a href="https://console.example.com/@eve" class="mention" data-username="eve">Eve</a>` + "\n",
		want: `<a href="https://console.example.com/@eve" rel="nofollow">Eve</a>`},
}

func TestMentions(t *testing.T) {
	t.Parallel()
	for _, tt := range mentionCases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &mentionable{org: mentionOrg, held: map[string]code.Mention{"dana": dana, "scout": scout}}
			r := markdown.New(mustURL(t, "https://console.example.com/"), mustURL(t, "https://api.example.com")).WithReferences(m)
			got, err := r.Render(t.Context(), []byte(tt.src), code.Document{Org: "acme", Path: "issues/ACME-1", MentionOrgID: mentionOrg})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, tt.want) {
				t.Errorf("Render() = %s\nwant it to hold %s", got, tt.want)
			}
			if strings.Contains(tt.want, "@") && strings.Contains(got, `class="mention"`) && !strings.Contains(tt.want, `class="mention"`) {
				t.Errorf("Render() = %s\nwant no mention", got)
			}
			var wantCalls [][]string
			if tt.wantAsked != nil {
				wantCalls = [][]string{tt.wantAsked}
			}
			if !slices.EqualFunc(m.asked, wantCalls, slices.Equal) {
				t.Errorf("asked %q, want %q", m.asked, wantCalls)
			}
		})
	}
}

// TestMentionsNowhere checks that a text without an organization to mention in, such as a repository's file, and a
// Renderer without references, mention nobody and ask nothing, and that a failed lookup fails the render.
func TestMentionsNowhere(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		doc       code.Document
		withPort  bool
		failed    error
		wantErr   bool
		wantCalls int
	}{
		{name: "a repository's file", doc: code.Document{Org: "acme", Repo: "website", Ref: "main", Commit: "c1", Path: "README.md"}, withPort: true},
		{name: "a renderer without references", doc: code.Document{Org: "acme", MentionOrgID: mentionOrg}},
		{name: "a lookup that fails", doc: code.Document{Org: "acme", MentionOrgID: mentionOrg}, withPort: true, failed: errors.New("down"),
			wantErr: true, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := &mentionable{org: mentionOrg, held: map[string]code.Mention{"dana": dana}, failed: tt.failed}
			r := markdown.New(nil, nil)
			if tt.withPort {
				r = r.WithReferences(m)
			}
			got, err := r.Render(t.Context(), []byte("Hi @dana\n"), tt.doc)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Render() = %q, %v, want an error: %t", got, err, tt.wantErr)
			}
			if !tt.wantErr && strings.TrimSpace(got) != "<p>Hi @dana</p>" {
				t.Errorf("Render() = %q, want the text as written", got)
			}
			if len(m.asked) != tt.wantCalls {
				t.Errorf("asked %d times, want %d", len(m.asked), tt.wantCalls)
			}
		})
	}
}
