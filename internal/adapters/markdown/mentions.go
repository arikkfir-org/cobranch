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

// WithReferences has r find, with m, the people and agents of its organization that a text someone wrote in Cobranch
// mentions by their @usernames, the branches it cites by their numbers and the issues it cites by their keys (a
// document with a MentionOrgID), and returns r.
func (r *Renderer) WithReferences(m code.References) *Renderer {
	r.references = m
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

// wordByte is whether b, the byte before an @ or a citation, joins it to a word, an address or a path, so that it starts neither.
func wordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("_@./+-=`", b) >= 0
}

// endsWord is whether a mention or a citation that ends at end of text ends a word there: at the text's end, or
// before anything but more of a name, a path or a host.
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

// reference is a part of a text that names something of Cobranch's: the bytes it spans and the link that replaces it.
type reference struct {
	start, end int
	link       *html.Node
}

// refer turns what the words of sanitized, the HTML of doc, name of doc's MentionOrgID into links: its people and
// agents (mentioned), its branches (cited) and its issues (citedIssues). Only text outside links and code names anything, and only once
// sanitized, so no HTML of a writer's own makes a mention, nor looks like one. A document with no MentionOrgID, or a
// Renderer without references, names nothing.
func (r *Renderer) refer(ctx context.Context, sanitized string, doc code.Document) (string, error) {
	if r.references == nil || doc.MentionOrgID == uuid.Nil || !strings.ContainsAny(sanitized, "@#") && !issueCandidate.MatchString(sanitized) {
		return sanitized, nil
	}
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(sanitized), body)
	if err != nil {
		return "", fmt.Errorf("parsing the HTML of %s for its references: %w", doc.Path, err)
	}
	for _, n := range nodes {
		body.AppendChild(n)
	}
	texts := referenceTexts(body, nil)
	references := make(map[*html.Node][]reference, len(texts))
	if err := r.mentioned(ctx, texts, doc, references); err != nil {
		return "", err
	}
	if err := r.cited(ctx, texts, doc, references); err != nil {
		return "", err
	}
	if err := r.citedIssues(ctx, texts, doc, references); err != nil {
		return "", err
	}
	if len(references) == 0 {
		return sanitized, nil
	}
	for t, found := range references {
		replaceReferences(t, found)
	}
	var out strings.Builder
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&out, n); err != nil {
			return "", fmt.Errorf("writing the HTML of %s with its links: %w", doc.Path, err)
		}
	}
	return out.String(), nil
}

// mentioned adds to references each @username in texts that names a member or an agent of doc's MentionOrgID, as a
// link to its address, /@username: an a of class mention, whose data-username, data-kind and data-id name the
// principal, and whose text is its display name. Any other @username stays as written.
func (r *Renderer) mentioned(ctx context.Context, texts []*html.Node, doc code.Document, references map[*html.Node][]reference) error {
	var usernames []string
	for _, t := range texts {
		for _, c := range candidates(t.Data) {
			if !slices.Contains(usernames, c.username) {
				usernames = append(usernames, c.username)
			}
		}
	}
	if len(usernames) == 0 {
		return nil
	}
	found, err := r.references.Mentionable(ctx, doc.MentionOrgID, usernames)
	if err != nil {
		return fmt.Errorf("finding who %s mentions: %w", doc.Path, err)
	}
	byUsername := make(map[string]code.Mention, len(found))
	for _, m := range found {
		byUsername[m.Username] = m
	}
	for _, t := range texts {
		for _, c := range candidates(t.Data) {
			if m, ok := byUsername[c.username]; ok {
				references[t] = append(references[t], reference{start: c.start, end: c.end, link: r.mentionLink(m)})
			}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("cobranch.markdown.mentions", len(found)))
	return nil
}

// referenceTexts appends to texts, and answers, n's descendant text nodes that may name something: those outside a
// link, inline code, a code block and a key.
func referenceTexts(n *html.Node, texts []*html.Node) []*html.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == html.TextNode:
			texts = append(texts, c)
		case c.Type == html.ElementNode && c.DataAtom != atom.A && c.DataAtom != atom.Code && c.DataAtom != atom.Pre && c.DataAtom != atom.Kbd:
			texts = referenceTexts(c, texts)
		}
	}
	return texts
}

// replaceReferences replaces t, a text node, with its text and the links of references, which don't overlap.
func replaceReferences(t *html.Node, references []reference) {
	slices.SortFunc(references, func(a, b reference) int { return a.start - b.start })
	text, at := t.Data, 0
	insert := func(n *html.Node) { t.Parent.InsertBefore(n, t) }
	for _, ref := range references {
		if ref.start > at {
			insert(&html.Node{Type: html.TextNode, Data: text[at:ref.start]})
		}
		insert(ref.link)
		at = ref.end
	}
	if at < len(text) {
		insert(&html.Node{Type: html.TextNode, Data: text[at:]})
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
