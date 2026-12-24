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
	"cobranch.dev/internal/services/repos"
)

// citationCandidate matches what may cite a branch in a text's words: #412, or acme/website#412 with what looks like
// an organization's slug and a repository's, which cited then checks.
var citationCandidate = regexp.MustCompile(`(?:([a-z0-9-]+)/([a-z0-9][a-z0-9._-]*))?#([1-9][0-9]*)`)

// citation is a possible citation of a branch in a text: the bytes it spans, the organization and the repository it
// names, both empty for the document's own repository, and the branch's number.
type citation struct {
	start, end int
	org, repo  string
	number     int32
}

// citations are the possible citations in text: a number after #, alone or after a repository's place, that starts
// and ends a word, so that a colour (#1f2937), a heading's address (page#4) and an issue of another host's cite no
// branch.
func citations(text string) []citation {
	var out []citation
	for _, m := range citationCandidate.FindAllStringSubmatchIndex(text, -1) {
		number, err := strconv.ParseInt(text[m[6]:m[7]], 10, 32)
		if err != nil || m[0] > 0 && (wordByte(text[m[0]-1]) || text[m[0]-1] == '#') || !endsNumber(text, m[1]) {
			continue // past the numbers there are, or part of a longer word
		}
		c := citation{start: m[0], end: m[1], number: int32(number)}
		if m[2] >= 0 {
			c.org, c.repo = text[m[2]:m[3]], text[m[4]:m[5]]
		}
		out = append(out, c)
	}
	return out
}

// endsNumber is whether a number that ends at end of text ends a word there.
func endsNumber(text string, end int) bool {
	return end == len(text) || text[end] == '.' && endsWord(text, end) || text[end] != '#' && !wordByte(text[end])
}

// cited adds to references each branch that texts cite, as a link to its number's address,
// /<organization>/<repository>/<number>, which opens it live or archived, with the citation as its text. #412 cites a
// branch of doc's own repository that has the number, whose name the link's title says. acme/website#412 cites one of
// any repository of doc's own organization, which nobody looks up: a link says nothing of a repository its reader may
// not see. Any other number stays as written.
func (r *Renderer) cited(ctx context.Context, texts []*html.Node, doc code.Document, references map[*html.Node][]reference) error {
	possible := make([][]citation, len(texts))
	for i, t := range texts {
		possible[i] = citations(t.Data)
	}
	names, err := r.citedNames(ctx, slices.Concat(possible...), doc)
	if err != nil {
		return err
	}
	for i, t := range texts {
		for _, c := range possible[i] {
			name, ok := names[c.number]
			if c.repo != "" {
				name, ok = "", c.org == doc.Org && repos.ValidateSlug(c.repo) == nil
			}
			if ok {
				link := r.citationLink(doc, c, t.Data[c.start:c.end], name)
				references[t] = append(references[t], reference{start: c.start, end: c.end, link: link})
			}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("cobranch.markdown.cited_branches", len(names)))
	return nil
}

// citedNames answers the names of the branches of doc's own repository that those of possible cite by a number alone, by
// number.
func (r *Renderer) citedNames(ctx context.Context, possible []citation, doc code.Document) (map[int32]string, error) {
	var numbers []int32
	asked := map[int32]bool{}
	for _, c := range possible {
		if c.repo == "" && doc.Repo != "" && !asked[c.number] {
			asked[c.number] = true
			numbers = append(numbers, c.number)
		}
	}
	names := map[int32]string{}
	if len(numbers) > 0 {
		found, err := r.references.CitedBranches(ctx, doc.MentionOrgID, doc.Repo, numbers)
		if err != nil {
			return nil, fmt.Errorf("finding the branches %s cites: %w", doc.Path, err)
		}
		for _, b := range found {
			names[b.Number] = b.Name
		}
	}
	return names, nil
}

// citationLink is the link of c, written as text in doc, to its branch, titled with name unless it is empty.
func (r *Renderer) citationLink(doc code.Document, c citation, text, name string) *html.Node {
	repo := c.repo
	if repo == "" {
		repo = doc.Repo
	}
	a := &html.Node{Type: html.ElementNode, Data: "a", DataAtom: atom.A, Attr: []html.Attribute{
		{Key: "href", Val: r.console + "/" + doc.Org + "/" + repo + "/" + strconv.Itoa(int(c.number))},
	}}
	if name != "" {
		a.Attr = append(a.Attr, html.Attribute{Key: "title", Val: name})
	}
	a.AppendChild(&html.Node{Type: html.TextNode, Data: text})
	return a
}
