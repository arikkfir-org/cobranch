package markdown

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"cobranch.dev/internal/services/code"
)

// The classes a rendered diff marks its changes with. The sanitizer keeps no class of a document's own but a code
// block's language, so only RenderDiff writes them, and no document fakes a change.
const (
	// classAdded marks what only the new document holds: a block, or the words of an ins inside a changed block.
	classAdded = "md-added"
	// classRemoved marks what only the old document holds: a block, or the words of a del inside a changed block.
	classRemoved = "md-removed"
	// classChanged marks a block both documents hold whose content differs, and a link whose target does.
	classChanged = "md-changed"
)

// similarEnough is how much of their words two blocks share, of 1, for one to show as the other changed; below it
// they show as one block removed and another added.
const similarEnough = 0.5

// similarContent is how much of their words two blocks that hold blocks or code share, of 1, to be compared inside:
// less than similarEnough, since a list or a table that gained as much as it kept is still that list.
const similarContent = 0.25

// blockAtoms are the elements that stand as blocks of a document, which compare whole before their words do.
var blockAtoms = map[atom.Atom]bool{
	atom.P: true, atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true, atom.Ul: true, atom.Ol: true,
	atom.Li: true, atom.Blockquote: true, atom.Pre: true, atom.Table: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true,
	atom.Tr: true, atom.Td: true, atom.Th: true, atom.Hr: true, atom.Div: true, atom.Details: true, atom.Summary: true, atom.Dl: true,
	atom.Dt: true, atom.Dd: true, atom.Section: true, atom.Caption: true, atom.Figure: true, atom.Figcaption: true,
}

// RenderDiff renders oldSrc and newSrc, the Markdown of one file before and after a change, as one HTML document: the
// new one, with the blocks only it holds marked added, the blocks only the old one holds marked removed where they
// were, and the words that differ marked inside the blocks both hold (code.Renderer). It renders each as Render does,
// sanitized, and compares the two results, so the marks, and the folds over what didn't change (fold), are the only
// things it adds.
func (r *Renderer) RenderDiff(ctx context.Context, oldSrc, newSrc []byte, oldDoc, newDoc code.Document) (code.RenderedDiff, error) {
	ctx, span := tracer.Start(ctx, "markdown.Renderer.RenderDiff")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.path", newDoc.Path), attribute.String("cobranch.commit", newDoc.Commit),
		attribute.String("cobranch.base", oldDoc.Commit))
	fail := func(err error) (code.RenderedDiff, error) {
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
		return code.RenderedDiff{}, err
	}
	oldHTML, err := r.Render(ctx, oldSrc, oldDoc)
	if err != nil {
		return fail(fmt.Errorf("rendering %s before the change: %w", oldDoc.Path, err))
	}
	newHTML, err := r.Render(ctx, newSrc, newDoc)
	if err != nil {
		return fail(fmt.Errorf("rendering %s after the change: %w", newDoc.Path, err))
	}
	// The old document is compared as it renders where the new one is, at its ref and commit, so that a relative link
	// or image the change left alone reads the same on both sides; what was removed is written as it renders where
	// it was.
	comparedDoc := oldDoc
	comparedDoc.Ref, comparedDoc.Commit = newDoc.Ref, newDoc.Commit
	comparedHTML, err := r.Render(ctx, oldSrc, comparedDoc)
	if err != nil {
		return fail(fmt.Errorf("rendering %s before the change, at %s: %w", oldDoc.Path, newDoc.Commit, err))
	}
	oldBody, err := parseBody(comparedHTML)
	if err != nil {
		return fail(fmt.Errorf("parsing the HTML of %s before the change: %w", oldDoc.Path, err))
	}
	writtenBody, err := parseBody(oldHTML)
	if err != nil {
		return fail(fmt.Errorf("parsing the HTML of %s before the change: %w", oldDoc.Path, err))
	}
	newBody, err := parseBody(newHTML)
	if err != nil {
		return fail(fmt.Errorf("parsing the HTML of %s after the change: %w", newDoc.Path, err))
	}
	d := &differ{written: map[*html.Node][]html.Attribute{}}
	d.pairUp(oldBody, writtenBody)
	out := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	d.blocks(out, oldBody, newBody)
	if !d.changed {
		return code.RenderedDiff{HTML: newHTML}, nil
	}
	fold(out)
	var buf strings.Builder
	for n := out.FirstChild; n != nil; n = n.NextSibling {
		if err := html.Render(&buf, n); err != nil {
			return fail(fmt.Errorf("writing the changes of %s: %w", newDoc.Path, err))
		}
	}
	return code.RenderedDiff{HTML: buf.String(), Changed: true}, nil
}

// parseBody parses rendered, a document's HTML, as the children of a body.
func parseBody(rendered string) (*html.Node, error) {
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(rendered), body)
	if err != nil {
		return nil, fmt.Errorf("parsing the document: %w", err)
	}
	for _, n := range nodes {
		body.AppendChild(n)
	}
	return body, nil
}

// differ compares two rendered documents, and records whether it marked anything.
type differ struct {
	changed bool
	// written are the attributes each element of the old document is written with, where they differ from those it
	// is compared with: a relative link's or image's address at the old commit.
	written map[*html.Node][]html.Attribute
}

// pairUp records, for compared and each element under it, the attributes of the element in its place under written,
// the same document rendered where it was, when they differ. Two renderings of one source have one shape; where they
// don't, the compared one stands.
func (d *differ) pairUp(compared, written *html.Node) {
	if compared.Type != written.Type || compared.Data != written.Data {
		return
	}
	if compared.Type == html.ElementNode && !slices.Equal(compared.Attr, written.Attr) {
		d.written[compared] = written.Attr
	}
	for c, w := compared.FirstChild, written.FirstChild; c != nil && w != nil; c, w = c.NextSibling, w.NextSibling {
		d.pairUp(c, w)
	}
}

// copyOf is a copy of n for the document the differ writes, with its children when deep: as clone's, with each
// element of the old document as it renders where it was.
func (d *differ) copyOf(n *html.Node, deep bool) *html.Node {
	c := clone(n, false)
	if attrs, ok := d.written[n]; ok {
		c.Attr = append([]html.Attribute(nil), attrs...)
	}
	if deep {
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			c.AppendChild(d.copyOf(k, true))
		}
	}
	return c
}

// item is one thing a block's content compares as: a block element, or a run of the text and inline elements between
// blocks.
type item struct {
	nodes []*html.Node
	block bool
	key   string
}

// isBlock reports whether n is an element that stands as a block.
func isBlock(n *html.Node) bool {
	return n.Type == html.ElementNode && blockAtoms[n.DataAtom]
}

// holdsBlocks reports whether n has a block among its children, so its content compares block by block.
func holdsBlocks(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			return true
		}
	}
	return false
}

// items are parent's children as they compare: each block, and each run of text and inline elements between blocks
// that isn't white space alone.
func items(parent *html.Node) []item {
	var out []item
	var run []*html.Node
	flush := func() {
		if len(run) > 0 && strings.TrimSpace(textOf(run...)) != "" || holdsElement(run) {
			out = append(out, item{nodes: run, key: reading(run...)})
		}
		run = nil
	}
	for c := parent.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			flush()
			out = append(out, item{nodes: []*html.Node{c}, block: true, key: reading(c)})
			continue
		}
		if c.Type == html.TextNode || c.Type == html.ElementNode {
			run = append(run, c)
		}
	}
	flush()
	return out
}

// holdsElement reports whether nodes hold an element, which shows even without text, as an image does.
func holdsElement(nodes []*html.Node) bool {
	for _, n := range nodes {
		if n.Type == html.ElementNode {
			return true
		}
	}
	return false
}

// serialize is nodes as HTML, which two nodes share only when they render the same.
func serialize(nodes ...*html.Node) string {
	var buf bytes.Buffer
	for _, n := range nodes {
		_ = html.Render(&buf, n) // a bytes.Buffer takes every write
	}
	return buf.String()
}

// reading is nodes as HTML with each run of white space outside a code block as one space: what two nodes share when
// they read the same, however their source wraps its lines.
func reading(nodes ...*html.Node) string {
	var squeeze func(n *html.Node)
	squeeze = func(n *html.Node) {
		if n.Type == html.TextNode {
			n.Data = spaces.ReplaceAllString(n.Data, " ")
		}
		if n.DataAtom == atom.Pre {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			squeeze(c)
		}
	}
	copies := make([]*html.Node, len(nodes))
	for i, n := range nodes {
		copies[i] = clone(n, true)
		squeeze(copies[i])
	}
	return serialize(copies...)
}

// spaces matches a run of white space.
var spaces = regexp.MustCompile(`\s+`)

// textOf is the text nodes hold, without their elements.
func textOf(nodes ...*html.Node) string {
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	for _, n := range nodes {
		walk(n)
	}
	return b.String()
}

// clone is a copy of n that belongs to no document: alone, or with deep, with copies of its descendants.
func clone(n *html.Node, deep bool) *html.Node {
	c := &html.Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace, Attr: append([]html.Attribute(nil), n.Attr...)}
	if deep {
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			c.AppendChild(clone(k, true))
		}
	}
	return c
}

// addClass adds class to e's classes.
func addClass(e *html.Node, class string) {
	for i, a := range e.Attr {
		if a.Key == "class" {
			e.Attr[i].Val = a.Val + " " + class
			return
		}
	}
	e.Attr = append(e.Attr, html.Attribute{Key: "class", Val: class})
}

// element is a new element named by a, with class.
func element(a atom.Atom, class string) *html.Node {
	return &html.Node{Type: html.ElementNode, DataAtom: a, Data: a.String(), Attr: []html.Attribute{{Key: "class", Val: class}}}
}

// dropIDs removes the ids and names of n and its descendants: what a removed block held, which the new document may
// hold again, and an id names one element.
func dropIDs(n *html.Node) {
	if n.Type == html.ElementNode {
		removeAttr(n, "id")
		removeAttr(n, "name")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		dropIDs(c)
	}
}

// blocks writes into dst the content of newParent with what changed from oldParent's marked: what both hold as it is,
// what only one holds marked added or removed, and what both hold changed compared inside.
func (d *differ) blocks(dst, oldParent, newParent *html.Node) {
	olds, news := items(oldParent), items(newParent)
	oldKeys, newKeys := make([]string, len(olds)), make([]string, len(news))
	for i, it := range olds {
		oldKeys[i] = it.key
	}
	for i, it := range news {
		newKeys[i] = it.key
	}
	var removed, added []item
	flush := func() {
		d.run(dst, removed, added)
		removed, added = nil, nil
	}
	for _, op := range compare(oldKeys, newKeys) {
		switch op.kind {
		case opRemoved:
			removed = append(removed, olds[op.old])
		case opAdded:
			added = append(added, news[op.new])
		default:
			flush()
			for _, n := range news[op.new].nodes {
				dst.AppendChild(d.copyOf(n, true))
			}
			newline(dst)
		}
	}
	flush()
}

// newline ends a block's line in dst, as the renderer writes one after each block.
func newline(dst *html.Node) {
	dst.AppendChild(&html.Node{Type: html.TextNode, Data: "\n"})
}

// pairWindow is how many added items after the last match a removed one is compared with, to find the one it changed
// into: a long stretch that differs is then compared once along its length, not each item with every other.
const pairWindow = 8

// run writes into dst a stretch of a block's content that differs: removed, which only the old document holds, and
// added, which only the new one does. A removed item shows as changed into the first added one after the last match
// that is like it, among the next pairWindow; the rest show removed or added whole.
func (d *differ) run(dst *html.Node, removed, added []item) {
	next := 0
	for _, old := range removed {
		match := -1
		for j := next; j < len(added) && j < next+pairWindow; j++ {
			if alike(old, added[j]) {
				match = j
				break
			}
		}
		if match < 0 {
			d.whole(dst, old, atom.Del, classRemoved)
			continue
		}
		for _, it := range added[next:match] {
			d.whole(dst, it, atom.Ins, classAdded)
		}
		d.pair(dst, old, added[match])
		next = match + 1
	}
	for _, it := range added[next:] {
		d.whole(dst, it, atom.Ins, classAdded)
	}
}

// alike reports whether before shows as changed into after rather than removed beside it: two cells of a table always,
// so a row keeps its columns, and its head, body or foot; two blocks of one name that hold blocks or code, when they
// share some of their words; otherwise two blocks, or two runs of text, that share enough of them. A diagram's source never does: it is replaced whole, as an image is, so that what
// draws it finds its source as written.
func alike(before, after item) bool {
	if before.block != after.block {
		return false
	}
	if before.block {
		a, b := before.nodes[0], after.nodes[0]
		if cell(a) && cell(b) || section(a) && a.DataAtom == b.DataAtom {
			return true
		}
		if cell(a) != cell(b) || a.FirstChild == nil || b.FirstChild == nil || diagram(a) || diagram(b) {
			return false
		}
		if holdsBlocks(a) || holdsBlocks(b) || a.DataAtom == atom.Pre || b.DataAtom == atom.Pre {
			return a.DataAtom == b.DataAtom && similarity(textOf(a), textOf(b)) >= similarContent
		}
	}
	return similarity(textOf(before.nodes...), textOf(after.nodes...)) >= similarEnough
}

// section reports whether n is a part a table holds once: its head, its body or its foot.
func section(n *html.Node) bool {
	return n.DataAtom == atom.Thead || n.DataAtom == atom.Tbody || n.DataAtom == atom.Tfoot
}

// diagram reports whether n is a code block whose language is mermaid, the source of a diagram.
func diagram(n *html.Node) bool {
	if n.DataAtom != atom.Pre {
		return false
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if class, _ := attr(c, "class"); c.DataAtom == atom.Code && class == "language-mermaid" {
			return true
		}
	}
	return false
}

// cell reports whether n is a cell of a table.
func cell(n *html.Node) bool {
	return n.DataAtom == atom.Td || n.DataAtom == atom.Th
}

// similarity is how much of their words a and b share, from 0 to 1: twice the words they share over the words of
// both.
func similarity(a, b string) float64 {
	wa, wb := wordsOf(a), wordsOf(b)
	if len(wa)+len(wb) == 0 {
		return 1
	}
	counts := make(map[string]int, len(wa))
	for _, w := range wa {
		counts[w]++
	}
	shared := 0
	for _, w := range wb {
		if counts[w] > 0 {
			counts[w]--
			shared++
		}
	}
	return 2 * float64(shared) / float64(len(wa)+len(wb))
}

// wordsOf are text's words and marks, as a block's content compares, without its white space.
func wordsOf(text string) []string {
	var out []string
	for _, part := range split(text, false) {
		if strings.TrimSpace(part) != "" {
			out = append(out, part)
		}
	}
	return out
}

// whole writes it into dst marked with class, as what only one document holds: a block with the class, a run of text
// inside an element named by wrapper, ins or del. What was removed keeps no id.
func (d *differ) whole(dst *html.Node, it item, wrapper atom.Atom, class string) {
	d.changed = true
	parent := dst
	if !it.block {
		parent = element(wrapper, class)
		dst.AppendChild(parent)
	}
	for _, n := range it.nodes {
		c := d.copyOf(n, true)
		if class == classRemoved {
			dropIDs(c)
		}
		if it.block {
			addClass(c, class)
		}
		parent.AppendChild(c)
	}
	newline(dst)
}

// pair writes into dst after, the newer of two items that are alike, with what changed from before marked inside it:
// block by block when either holds blocks, word by word otherwise, in a block marked changed.
func (d *differ) pair(dst *html.Node, before, after item) {
	d.changed = true
	if !after.block {
		d.words(dst, before.nodes, after.nodes, false)
		newline(dst)
		return
	}
	a, b := before.nodes[0], after.nodes[0]
	e := d.copyOf(b, false)
	dst.AppendChild(e)
	newline(dst)
	if holdsBlocks(a) || holdsBlocks(b) {
		d.blocks(e, a, b)
		return
	}
	addClass(e, classChanged)
	d.words(e, children(a), children(b), b.DataAtom == atom.Pre)
}

// children are n's children.
func children(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

// opKind is how one step of a comparison relates two sequences.
type opKind int

const (
	// opSame is an element both sequences hold.
	opSame opKind = iota
	// opRemoved is an element only the old sequence holds.
	opRemoved
	// opAdded is an element only the new sequence holds.
	opAdded
)

// op is one step of a comparison: the kind, and the element's index in the old sequence, the new one, or both.
type op struct {
	kind opKind
	old  int
	new  int
}

// maxCells is the size of the largest table compare fills to find what two sequences share: past it, what differs
// between their common start and end shows removed and added whole.
const maxCells = 1 << 20

// compare is the steps that turn olds into news: the longest sequence both hold stays, the rest is removed or added,
// removals before additions in each stretch.
func compare(olds, news []string) []op {
	start := 0
	for start < len(olds) && start < len(news) && olds[start] == news[start] {
		start++
	}
	end := 0
	for end < len(olds)-start && end < len(news)-start && olds[len(olds)-1-end] == news[len(news)-1-end] {
		end++
	}
	ops := make([]op, 0, len(olds)+len(news))
	for i := 0; i < start; i++ {
		ops = append(ops, op{kind: opSame, old: i, new: i})
	}
	ops = append(ops, middle(olds[start:len(olds)-end], news[start:len(news)-end], start)...)
	for i := end; i > 0; i-- {
		ops = append(ops, op{kind: opSame, old: len(olds) - i, new: len(news) - i})
	}
	return ops
}

// middle is compare's steps for olds and news, which share no start and no end, their indexes counted from offset.
func middle(olds, news []string, offset int) []op {
	n, m := len(olds), len(news)
	ops := make([]op, 0, n+m)
	if n == 0 || m == 0 || n*m > maxCells {
		for i := range olds {
			ops = append(ops, op{kind: opRemoved, old: offset + i})
		}
		for j := range news {
			ops = append(ops, op{kind: opAdded, new: offset + j})
		}
		return ops
	}
	// shared[i][j] is the length of the longest sequence olds[i:] and news[j:] share.
	shared := make([][]int32, n+1)
	for i := range shared {
		shared[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if olds[i] == news[j] {
				shared[i][j] = shared[i+1][j+1] + 1
			} else {
				shared[i][j] = max(shared[i+1][j], shared[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case olds[i] == news[j]:
			ops = append(ops, op{kind: opSame, old: offset + i, new: offset + j})
			i++
			j++
		case shared[i+1][j] >= shared[i][j+1]:
			ops = append(ops, op{kind: opRemoved, old: offset + i})
			i++
		default:
			ops = append(ops, op{kind: opAdded, new: offset + j})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, op{kind: opRemoved, old: offset + i})
	}
	for ; j < m; j++ {
		ops = append(ops, op{kind: opAdded, new: offset + j})
	}
	return ops
}
