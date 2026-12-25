package issues

import (
	"regexp"
	"strings"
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
// otherwise. Code is a fenced block or an inline code span. A tag after a backslash is escaped, so it uses nothing.
func FormatOf(description string) Format {
	for _, text := range outsideCode(description) {
		for _, at := range componentTag.FindAllStringIndex(text, -1) {
			if at[0] == 0 || text[at[0]-1] != '\\' {
				return FormatMDX
			}
		}
	}
	return FormatMarkdown
}

// DescriptionFormat is what the issue's description is written in.
func (i Issue) DescriptionFormat() Format {
	return FormatOf(i.Description)
}

// outsideCode is the text of description outside its fenced code blocks and its inline code spans, one string for
// each paragraph: a run of lines between blank lines and fences. A code span closes in the paragraph it opens in.
func outsideCode(description string) []string {
	var paragraphs []string
	var paragraph []string
	end := func() {
		if len(paragraph) > 0 {
			paragraphs = append(paragraphs, withoutCodeSpans(strings.Join(paragraph, "\n")))
			paragraph = nil
		}
	}
	fence := ""
	for _, line := range strings.Split(description, "\n") {
		switch {
		case fence != "":
			if closesFence(line, fence) {
				fence = ""
			}
		case opensFence(line) != "":
			end()
			fence = opensFence(line)
		case strings.TrimSpace(line) == "":
			end()
		default:
			paragraph = append(paragraph, line)
		}
	}
	end()
	return paragraphs
}

// fenceText is line without the indent and the quote marks before a fence: spaces, tabs and >.
func fenceText(line string) string {
	return strings.TrimLeft(line, " \t>")
}

// opensFence is the fence line opens: its run of three or more backticks or tildes, or "" when it opens none. A
// backtick fence's info string holds no backtick.
func opensFence(line string) string {
	text := fenceText(line)
	for _, mark := range []byte{'`', '~'} {
		run := len(text) - len(strings.TrimLeft(text, string(mark)))
		if run >= 3 && (mark == '~' || !strings.Contains(text[run:], "`")) {
			return text[:run]
		}
	}
	return ""
}

// closesFence is whether line closes fence: a run of fence's mark at least as long, and nothing after it but spaces.
func closesFence(line, fence string) bool {
	text := strings.TrimRight(fenceText(line), " \t")
	return len(text) >= len(fence) && strings.Trim(text, fence[:1]) == ""
}

// withoutCodeSpans is text without its inline code spans: a run of backticks, up to the next run as long. A run that
// no run as long closes is only backticks.
func withoutCodeSpans(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] != '`' {
			out.WriteByte(text[i])
			i++
			continue
		}
		run := backticks(text, i)
		end := closingRun(text, i+run, run)
		if end < 0 {
			out.WriteString(text[i : i+run])
			i += run
			continue
		}
		out.WriteByte(' ')
		i = end
	}
	return out.String()
}

// backticks is the length of the run of backticks at i of text.
func backticks(text string, i int) int {
	n := 0
	for i+n < len(text) && text[i+n] == '`' {
		n++
	}
	return n
}

// closingRun is where the first run of exactly n backticks from i of text ends, or -1 for none.
func closingRun(text string, i, n int) int {
	for i < len(text) {
		if text[i] != '`' {
			i++
			continue
		}
		run := backticks(text, i)
		if run == n {
			return i + run
		}
		i += run
	}
	return -1
}
