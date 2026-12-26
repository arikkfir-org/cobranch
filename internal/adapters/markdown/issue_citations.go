package markdown

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"cobranch.dev/internal/services/code"
)

// issueCandidate matches what may cite an issue in a text's words: an organization's issue key, as the organizations
// table holds it, and a number, ACME-42. UTF-8 looks like one too, so citedIssues looks each up.
var issueCandidate = regexp.MustCompile(`([A-Z][A-Z0-9]{0,9})-([1-9][0-9]*)`)

// issueCitation is a possible citation of an issue in a text: the bytes it spans and the issue it names.
type issueCitation struct {
	start, end int
	issue      code.CitedIssue
}

// issueCitations are the possible citations of issues in text: a key and a number that start and end a word, so that a
// branch's name (ACME-42-login) and an address cite no issue.
func issueCitations(text string) []issueCitation {
	var out []issueCitation
	for _, m := range issueCandidate.FindAllStringSubmatchIndex(text, -1) {
		number, err := strconv.ParseInt(text[m[4]:m[5]], 10, 32)
		if err != nil || m[0] > 0 && (wordByte(text[m[0]-1]) || text[m[0]-1] == '#') || !endsNumber(text, m[1]) {
			continue // past the numbers there are, or part of a longer word
		}
		out = append(out, issueCitation{start: m[0], end: m[1], issue: code.CitedIssue{Key: text[m[2]:m[3]], Number: int32(number)}})
	}
	return out
}

// citedIssues adds to references each issue of doc's own organization that texts cite by its key, as a link to its
// address, /<organization>/issues/ACME-42, with the key as its text. The link says nothing else of the issue, which its
// reader may not be allowed to read. A key that names no issue stays as written.
func (r *Renderer) citedIssues(ctx context.Context, texts []*html.Node, doc code.Document, references map[*html.Node][]reference) error {
	possible := make([][]issueCitation, len(texts))
	var asked []code.CitedIssue
	for i, t := range texts {
		possible[i] = issueCitations(t.Data)
		for _, c := range possible[i] {
			if !slices.Contains(asked, c.issue) {
				asked = append(asked, c.issue)
			}
		}
	}
	if len(asked) == 0 {
		return nil
	}
	found, err := r.references.CitedIssues(ctx, doc.MentionOrgID, asked)
	if err != nil {
		return fmt.Errorf("finding the issues %s cites: %w", doc.Path, err)
	}
	for i, t := range texts {
		for _, c := range possible[i] {
			if slices.Contains(found, c.issue) {
				references[t] = append(references[t], reference{start: c.start, end: c.end, link: r.issueLink(doc, t.Data[c.start:c.end])})
			}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("cobranch.markdown.cited_issues", len(found)))
	return nil
}

// issueLink is the link to the issue of doc's organization that identifier, such as ACME-42, names.
func (r *Renderer) issueLink(doc code.Document, identifier string) *html.Node {
	a := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: []html.Attribute{
		{Key: "href", Val: r.console + "/" + doc.Org + "/issues/" + identifier},
	}}
	a.AppendChild(&html.Node{Type: html.TextNode, Data: identifier})
	return a
}
