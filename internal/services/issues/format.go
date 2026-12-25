package issues

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gmtext "github.com/yuin/goldmark/text"
)

// Format is what an issue's description is written in. Nobody picks it: a description is MDX when it uses one of
// Cobranch's components, and Markdown otherwise
// (docs/cobranch/designs/issue-management.mdx, "The description").
type Format string

// The formats. The API renders a Markdown description. The Console renders an MDX one in the browser.
const (
	FormatMarkdown Format = "markdown"
	FormatMDX      Format = "mdx"
)

// Components are the components an MDX description may use: Starlight's, as the design pages have them, and
// Cobranch's own diagrams.
var Components = []string{"Aside", "Badge", "Card", "CardGrid", "Steps", "Tabs", "TabItem", "Flow", "Sequence"}

// componentTag matches the start of a tag that names one of Components: < and the name, then a space, / or >.
var componentTag = regexp.MustCompile(`<(?:` + strings.Join(Components, "|") + `)(?:[\s/>]|$)`)

// FormatOf is what description is written in: MDX when a tag outside code names one of Components, Markdown
// otherwise. A tag after an odd run of backslashes is escaped, so it uses nothing. Only a description that names a
// component anywhere is parsed for its code, since lists ask this of every issue they hold.
func FormatOf(description string) Format {
	if !componentTag.MatchString(description) {
		return FormatMarkdown
	}
	text := outsideCode([]byte(description))
	for _, at := range componentTag.FindAllIndex(text, -1) {
		if !escaped(text, at[0]) {
			return FormatMDX
		}
	}
	return FormatMarkdown
}

// escaped is whether the byte at i of text is escaped: after an odd run of backslashes, since each pair of them is
// one backslash of its own.
func escaped(text []byte, i int) bool {
	run := 0
	for i-run > 0 && text[i-run-1] == '\\' {
		run++
	}
	return run%2 == 1
}

// DescriptionFormat is what the issue's description is written in.
func (i Issue) DescriptionFormat() Format {
	return FormatOf(i.Description)
}

// commonMark reads a description as CommonMark does, so that its code is what a Markdown reading shows as code.
var commonMark = goldmark.DefaultParser()

// outsideCode is source with its code in spaces: its code blocks, fenced or indented, a fence's info string, and its
// inline code spans. Its line breaks stay, and so does every other byte, where it was.
func outsideCode(source []byte) []byte {
	out := bytes.Clone(source)
	// The walk can fail only when its function does, and this one never does.
	_ = ast.Walk(commonMark.Parse(gmtext.NewReader(source)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		code := codeOf(n)
		if !entering || code == nil {
			return ast.WalkContinue, nil
		}
		for _, segment := range code {
			for i := segment.Start; i < segment.Stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
		}
		return ast.WalkSkipChildren, nil
	})
	return out
}

// codeOf is where n's code is in its source when n is code: a code block's lines with a fence's info string, or a
// code span's text. It is nil for any other node.
func codeOf(n ast.Node) []gmtext.Segment {
	switch n := n.(type) {
	case *ast.FencedCodeBlock:
		// A copy, since the info string goes on the end, and the block's own lines stay as they are.
		code := append([]gmtext.Segment{}, n.Lines().Sliced(0, n.Lines().Len())...)
		if n.Info != nil {
			code = append(code, n.Info.Segment)
		}
		return code
	case *ast.CodeBlock:
		return n.Lines().Sliced(0, n.Lines().Len())
	case *ast.CodeSpan:
		code := []gmtext.Segment{}
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			if t, ok := child.(*ast.Text); ok {
				code = append(code, t.Segment)
			}
		}
		return code
	}
	return nil
}
