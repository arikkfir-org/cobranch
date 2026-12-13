package markdown

import (
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// token is the smallest thing a block's content compares as: a word, a run of white space, a punctuation mark, a line
// of a code block, or an element that holds nothing, such as an image; with the inline elements it sits in.
type token struct {
	// text is a word, white space, a mark or a line; empty for an element.
	text string
	// node is the element that holds nothing; nil for text.
	node *html.Node
	// path is the inline elements the token sits in within its block, outermost first.
	path []*html.Node
	// key is what two tokens share when they read the same in the same formatting, whatever their links' targets
	// and however their white space is written.
	key string
}

// blank reports whether t is white space.
func (t token) blank() bool {
	return t.node == nil && strings.TrimSpace(t.text) == ""
}

// tokens are the tokens of nodes, a block's content, in order; with lines, its text splits into lines, as a code
// block compares, rather than words.
func tokens(nodes []*html.Node, lines bool) []token {
	var out []token
	var walk func(n *html.Node, path []*html.Node)
	walk = func(n *html.Node, path []*html.Node) {
		names := make([]string, len(path))
		for i, p := range path {
			names[i] = p.Data
		}
		formatting := strings.Join(names, "/")
		switch {
		case n.Type == html.TextNode:
			for _, part := range split(n.Data, lines) {
				read := part
				if !lines && strings.TrimSpace(part) == "" {
					read = " "
				}
				out = append(out, token{text: part, path: path, key: formatting + "\x00" + read})
			}
		case n.Type == html.ElementNode && n.FirstChild == nil:
			out = append(out, token{node: n, path: path, key: formatting + "\x01" + serialize(n)})
		case n.Type == html.ElementNode:
			inner := append(append([]*html.Node(nil), path...), n)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c, inner)
			}
		}
	}
	for _, n := range nodes {
		walk(n, nil)
	}
	return out
}

// split cuts text into what compares: its lines, each with its line end, or its words, its runs of white space and
// each of its other characters alone, so a full stop after a word isn't part of it.
func split(text string, lines bool) []string {
	if lines {
		parts := strings.SplitAfter(text, "\n")
		if parts[len(parts)-1] == "" {
			parts = parts[:len(parts)-1]
		}
		return parts
	}
	var parts []string
	start, kind := 0, 0
	for i, r := range text {
		k := 3
		switch {
		case unicode.IsSpace(r):
			k = 1
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			k = 2
		}
		if i > start && (k != kind || k == 3) {
			parts = append(parts, text[start:i])
			start = i
		}
		kind = k
	}
	if start < len(text) {
		parts = append(parts, text[start:])
	}
	return parts
}

// stretch is a run of a block's tokens that both documents hold (same, olds and news in step), or that differs: olds
// removed, news added.
type stretch struct {
	same bool
	olds []token
	news []token
}

// stretches groups the steps ops, which turn olds into news, into runs of what stays and what differs.
func stretches(ops []op, olds, news []token) []stretch {
	var out []stretch
	for _, o := range ops {
		same := o.kind == opSame
		if len(out) == 0 || out[len(out)-1].same != same {
			out = append(out, stretch{same: same})
		}
		s := &out[len(out)-1]
		if o.kind != opAdded {
			s.olds = append(s.olds, olds[o.old])
		}
		if o.kind != opRemoved {
			s.news = append(s.news, news[o.new])
		}
	}
	return out
}

// joined joins the stretches that differ across the white space between them, where both removed or both added
// something: "a few commands" turned into "one Helm chart" shows as one phrase replaced, not as three words replaced
// one by one.
func joined(in []stretch) []stretch {
	var out []stretch
	for i := 0; i < len(in); i++ {
		s := in[i]
		if s.same && len(out) > 0 && !out[len(out)-1].same && i+1 < len(in) && !in[i+1].same && allBlank(s.news) {
			before, after := &out[len(out)-1], in[i+1]
			if (len(before.olds) > 0 && len(after.olds) > 0) || (len(before.news) > 0 && len(after.news) > 0) {
				before.olds = append(append(before.olds, s.olds...), after.olds...)
				before.news = append(append(before.news, s.news...), after.news...)
				i++
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// allBlank reports whether every one of ts is white space.
func allBlank(ts []token) bool {
	for _, t := range ts {
		if !t.blank() {
			return false
		}
	}
	return true
}

// words writes into dst the content news with what changed from olds marked: the words only olds holds in a del, the
// words only news holds in an ins, each inside the formatting it had; with lines, line by line.
func (d *differ) words(dst *html.Node, olds, news []*html.Node, lines bool) {
	oldTokens, newTokens := tokens(olds, lines), tokens(news, lines)
	oldKeys, newKeys := make([]string, len(oldTokens)), make([]string, len(newTokens))
	for i, t := range oldTokens {
		oldKeys[i] = t.key
	}
	for i, t := range newTokens {
		newKeys[i] = t.key
	}
	runs := stretches(compare(oldKeys, newKeys), oldTokens, newTokens)
	if !lines {
		runs = joined(runs)
	}
	w := &writer{root: dst, differ: d}
	for _, s := range runs {
		if s.same {
			for i, t := range s.news {
				w.write(t, opSame, s.olds[i].path)
			}
			continue
		}
		for _, t := range s.olds {
			w.write(t, opRemoved, nil)
		}
		for _, t := range s.news {
			w.write(t, opAdded, nil)
		}
	}
}

// writer writes a block's tokens into root, each inside copies of the inline elements it sat in, which tokens that
// follow each other share, and inside an ins or a del when it was added or removed.
type writer struct {
	root *html.Node
	// differ copies the tokens' nodes as the document it writes holds them.
	differ *differ
	// source are the elements the open copies were made of, outermost first; removed tells which are the old
	// document's, and open are the copies.
	source  []*html.Node
	removed []bool
	open    []*html.Node
	// mark is the ins or del open in the innermost copy, of markKind; nil when none is.
	mark     *html.Node
	markKind opKind
}

// write writes t, which stays, was removed or was added as kind tells. before is the path a token that stays had in
// the old document, where a link of the same text may have had another target: the link is then marked changed.
func (w *writer) write(t token, kind opKind, before []*html.Node) {
	old := kind == opRemoved
	w.enter(t, kind, before)
	parent := w.marked(kind)
	if t.node != nil {
		c := w.differ.copyOf(t.node, true)
		if old {
			dropIDs(c)
		}
		parent.AppendChild(c)
		return
	}
	if last := parent.LastChild; last != nil && last.Type == html.TextNode {
		last.Data += t.text
		return
	}
	parent.AppendChild(&html.Node{Type: html.TextNode, Data: t.text})
}

// enter leaves the open copies t doesn't sit in and opens a copy of each inline element it does that isn't open yet;
// kind and before are write's. A copy that the old document's tokens and the new one's share is the new document's
// element, whichever opened it.
func (w *writer) enter(t token, kind opKind, before []*html.Node) {
	old := kind == opRemoved
	shared := 0
	for shared < len(w.source) && shared < len(t.path) && w.shares(shared, t.path[shared], old) {
		if e := t.path[shared]; w.removed[shared] && !old {
			// A copy opened for removed words now holds the new document's too: it reads as the new document's
			// element, so a link in it leads where the new one does.
			w.open[shared].Attr = append([]html.Attribute(nil), e.Attr...)
			w.source[shared], w.removed[shared] = e, false
		}
		shared++
	}
	if shared < len(w.source) || shared < len(t.path) {
		w.source, w.removed, w.open, w.mark = w.source[:shared], w.removed[:shared], w.open[:shared], nil
	}
	for _, e := range t.path[shared:] {
		c := w.differ.copyOf(e, false)
		if old {
			dropIDs(c)
		}
		if kind == opSame && e.DataAtom == atom.A {
			w.differ.retarget(c, before)
		}
		w.innermost().AppendChild(c)
		w.source, w.removed, w.open = append(w.source, e), append(w.removed, old), append(w.open, c)
	}
}

// marked is the element a token of kind goes into: the innermost open copy for one that stays, and inside it the ins
// or del of its kind, opened when the last token's wasn't it.
func (w *writer) marked(kind opKind) *html.Node {
	parent := w.innermost()
	if kind == opSame {
		w.mark = nil
		return parent
	}
	if w.mark == nil || w.markKind != kind {
		w.mark, w.markKind = element(atom.Ins, classAdded), kind
		if kind == opRemoved {
			w.mark = element(atom.Del, classRemoved)
		}
		parent.AppendChild(w.mark)
	}
	return w.mark
}

// innermost is the innermost open copy, or the root when none is open.
func (w *writer) innermost() *html.Node {
	if len(w.open) == 0 {
		return w.root
	}
	return w.open[len(w.open)-1]
}

// shares reports whether a token inside e, of the old document when old, goes into the i-th open copy: the copy was
// made of e itself, or of the other document's element that reads the same, so what was removed and what was added
// inside one emphasis or one code span stay in one.
func (w *writer) shares(i int, e *html.Node, old bool) bool {
	if w.source[i] == e {
		return true
	}
	return w.removed[i] != old && serialize(clone(w.source[i], false)) == serialize(clone(e, false))
}

// retarget marks link, a copy of a link that stays, as changed when the link the same text had in the old document,
// the first among before, had another target, and titles it with that target, as it was where the old document is.
func (d *differ) retarget(link *html.Node, before []*html.Node) {
	for _, e := range before {
		if e.DataAtom != atom.A {
			continue
		}
		was, _ := attr(e, "href")
		is, _ := attr(link, "href")
		if was == is {
			return
		}
		// The title names the old target as it was at the old commit.
		was, _ = attr(d.copyOf(e, false), "href")
		addClass(link, classChanged)
		removeAttr(link, "title")
		link.Attr = append(link.Attr, html.Attribute{Key: "title", Val: "Was " + was})
		return
	}
}
