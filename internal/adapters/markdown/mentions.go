package markdown

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"cobranch.dev/internal/services/code"
)

// mentionCandidate matches what may be a mention in a text's words: @ and a run of a username's characters, which
// candidates then checks.
var mentionCandidate = regexp.MustCompile(`@[A-Za-z0-9-]+`)

// usernameShape is a username's shape, as the principals table holds it (auth.ParseUsername).
var usernameShape = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// maxUsernameLength is the longest a username is (auth.MaxUsernameLength).
const maxUsernameLength = 39

// WithMentions has r find, with m, the people and agents of its organization that a text someone wrote in Cobranch
// mentions by their @usernames (a document with a MentionOrgID), and returns r.
func (r *Renderer) WithMentions(m code.Mentions) *Renderer {
	r.mentions = m
	return r
}

// candidate is a possible mention in a text: the bytes it spans, @ included, and its username, lower case.
type candidate struct {
	start, end int
	username   string
}

// candidates are the possible mentions in text: @ and a username's shape at the start of a word, in any case, and
// ending a word, so that an email's @ (dana@example.com), a package's scope (@types/node) and a host
// (@example.com) mention nobody, and a mention may end a sentence (@dana.).
func candidates(text string) []candidate {
	var out []candidate
	for _, m := range mentionCandidate.FindAllStringIndex(text, -1) {
		name := strings.ToLower(text[m[0]+1 : m[1]])
		if m[0] > 0 && wordByte(text[m[0]-1]) || !endsWord(text, m[1]) || len(name) > maxUsernameLength || !usernameShape.MatchString(name) {
			continue
		}
		out = append(out, candidate{start: m[0], end: m[1], username: name})
	}
	return out
}

// wordByte is whether b, the byte before an @, joins it to a word, an address or a path, so that it starts no mention.
func wordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("_@./+-=`", b) >= 0
}

// endsWord is whether a mention that ends at end of text ends a word there: at the text's end, or before anything
// but more of a name, a path or a host.
func endsWord(text string, end int) bool {
	if end == len(text) {
		return true
	}
	switch text[end] {
	case '_', '@', '/':
		return false
	case '.':
		return end+1 == len(text) || !wordByte(text[end+1]) || text[end+1] == '.'
	}
	return true
}

// mention turns each @username in the words of sanitized, the HTML of doc, which names a member or an agent of
// doc's MentionOrgID, into a link to its address, /@username: an a of class mention, whose data-username,
// data-kind and data-id name the principal, and whose text is its display name. Only text outside links and code
// mentions anyone, and only once sanitized, so no HTML of a writer's own makes a mention, nor looks like one. Any
// other @username stays as written. A document with no MentionOrgID, or a Renderer without mentions, mentions nobody.
func (r *Renderer) mention(ctx context.Context, sanitized string, doc code.Document) (string, error) {
	if r.mentions == nil || doc.MentionOrgID == uuid.Nil || !strings.Contains(sanitized, "@") {
		return sanitized, nil
	}
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(sanitized), body)
	if err != nil {
		return "", fmt.Errorf("parsing the HTML of %s for mentions: %w", doc.Path, err)
	}
	for _, n := range nodes {
		body.AppendChild(n)
	}
	texts := mentionableTexts(body, nil)
	var usernames []string
	for _, t := range texts {
		for _, c := range candidates(t.Data) {
			if !slices.Contains(usernames, c.username) {
				usernames = append(usernames, c.username)
			}
		}
	}
	if len(usernames) == 0 {
		return sanitized, nil
	}
	found, err := r.mentions.Mentionable(ctx, doc.MentionOrgID, usernames)
	if err != nil {
		return "", fmt.Errorf("finding who %s mentions: %w", doc.Path, err)
	}
	if len(found) == 0 {
		return sanitized, nil
	}
	byUsername := make(map[string]code.Mention, len(found))
	for _, m := range found {
		byUsername[m.Username] = m
	}
	for _, t := range texts {
		r.replaceMentions(t, byUsername)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("cobranch.markdown.mentions", len(found)))
	var out strings.Builder
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&out, n); err != nil {
			return "", fmt.Errorf("writing the HTML of %s with its mentions: %w", doc.Path, err)
		}
	}
	return out.String(), nil
}

// mentionableTexts appends to texts, and answers, n's descendant text nodes that may mention someone: those outside a
// link, inline code, a code block and a key.
func mentionableTexts(n *html.Node, texts []*html.Node) []*html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode:
			texts = append(texts, c)
		case c.Type == html.ElementNode && c.DataAtom != atom.A && c.DataAtom != atom.Code && c.DataAtom != atom.Pre && c.DataAtom != atom.Kbd:
			texts = mentionableTexts(c, texts)
		}
	}
	return texts
}

// replaceMentions replaces t, a text node, with its text and a mention for each of its candidates that byUsername
// holds, in their order; t stays as it is when it holds none.
func (r *Renderer) replaceMentions(t *html.Node, byUsername map[string]code.Mention) {
	text, at := t.Data, 0
	var parts []*html.Node
	for _, c := range candidates(text) {
		m, ok := byUsername[c.username]
		if !ok {
			continue
		}
		if c.start > at {
			parts = append(parts, &html.Node{Type: html.TextNode, Data: text[at:c.start]})
		}
		parts = append(parts, r.mentionLink(m))
		at = c.end
	}
	if len(parts) == 0 {
		return
	}
	if at < len(text) {
		parts = append(parts, &html.Node{Type: html.TextNode, Data: text[at:]})
	}
	for _, p := range parts {
		t.Parent.InsertBefore(p, t)
	}
	t.Parent.RemoveChild(t)
}

// mentionLink is m's mention: a link to its address, of class mention, naming m by its username, kind and ID, with
// its display name as its text.
func (r *Renderer) mentionLink(m code.Mention) *html.Node {
	a := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: []html.Attribute{
		{Key: "href", Val: r.console + "/@" + m.Username},
		{Key: "class", Val: "mention"},
		{Key: "data-username", Val: m.Username},
		{Key: "data-kind", Val: string(m.Kind)},
		{Key: "data-id", Val: m.ID.String()},
	}}
	a.AppendChild(&html.Node{Type: html.TextNode, Data: m.DisplayName})
	return a
}
