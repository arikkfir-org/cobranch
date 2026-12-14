package markdown

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// classFold marks the details element that folds a stretch of a rendered change's blocks that didn't change; no
// document's own HTML keeps the class.
const classFold = "md-fold"

// foldContext is how many unchanged blocks show beside a change, and foldLeast the fewest a fold holds: folding one
// block would take the room it saves.
const (
	foldContext = 1
	foldLeast   = 2
)

// fold folds the stretches of body's blocks that hold no mark, each into a details element whose summary counts them,
// leaving foldContext of them in view beside each block that does: a reader sees what changed and where, and opens the
// rest in place, which takes no script. A document without a marked block is left as it is.
func fold(body *html.Node) {
	var blocks []*html.Node
	for n := body.FirstChild; n != nil; n = n.NextSibling {
		if n.Type == html.ElementNode {
			blocks = append(blocks, n)
		}
	}
	shown := make([]bool, len(blocks))
	marked := false
	for i, b := range blocks {
		if !marks(b) {
			continue
		}
		marked = true
		for j := max(0, i-foldContext); j <= min(len(blocks)-1, i+foldContext); j++ {
			shown[j] = true
		}
	}
	if !marked {
		return
	}
	for i := 0; i < len(blocks); {
		if shown[i] {
			i++
			continue
		}
		j := i
		for j < len(blocks) && !shown[j] {
			j++
		}
		if j-i >= foldLeast {
			foldBlocks(body, blocks[i:j])
		}
		i = j
	}
}

// marks reports whether n or anything in it carries a mark of the change.
func marks(n *html.Node) bool {
	if n.Type == html.ElementNode {
		class, _ := attr(n, "class")
		for _, c := range strings.Fields(class) {
			if c == classAdded || c == classRemoved || c == classChanged {
				return true
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if marks(c) {
			return true
		}
	}
	return false
}

// foldBlocks moves blocks, neighbours among body's children, and the text between them into a details element in
// their place, under a summary that counts them.
func foldBlocks(body *html.Node, blocks []*html.Node) {
	details := element(atom.Details, classFold)
	summary := &html.Node{Type: html.ElementNode, DataAtom: atom.Summary, Data: atom.Summary.String()}
	summary.AppendChild(&html.Node{Type: html.TextNode, Data: strconv.Itoa(len(blocks)) + " unchanged blocks"})
	details.AppendChild(summary)
	newline(details)
	body.InsertBefore(details, blocks[0])
	last := blocks[len(blocks)-1]
	for n := details.NextSibling; n != nil; {
		next := n.NextSibling
		body.RemoveChild(n)
		details.AppendChild(n)
		if n == last {
			break
		}
		n = next
	}
	newline(details)
}
