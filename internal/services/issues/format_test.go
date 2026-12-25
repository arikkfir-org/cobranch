package issues_test

import (
	"testing"

	"cobranch.dev/internal/services/issues"
)

func TestFormatOf(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		description string
		want        issues.Format
	}{
		{name: "empty", description: "", want: issues.FormatMarkdown},
		{name: "plain Markdown", description: "# Done when\n\n- It **works**.", want: issues.FormatMarkdown},
		{name: "an HTML tag", description: "<details><summary>Logs</summary>\n\nline\n</details>", want: issues.FormatMarkdown},
		{name: "a block component", description: "Read this.\n\n<Aside type=\"caution\">\nIt breaks.\n</Aside>", want: issues.FormatMDX},
		{name: "an inline component", description: "Status: <Badge text=\"New\" variant=\"tip\" /> today.", want: issues.FormatMDX},
		{name: "a component with no space after its name", description: "<Steps>\n1. One\n</Steps>", want: issues.FormatMDX},
		{name: "a component at the end", description: "Ends with <Flow", want: issues.FormatMDX},
		{name: "a component's props on the next line", description: "<Sequence\n  id=\"x\"\n/>", want: issues.FormatMDX},
		{name: "each of the components", description: "<CardGrid>\n<Card title=\"A\">a</Card>\n</CardGrid>\n\n<Tabs><TabItem label=\"B\">b</TabItem></Tabs>", want: issues.FormatMDX},
		{name: "a name that only starts like one", description: "<Cards> and <Badges> and <Aside2>", want: issues.FormatMarkdown},
		{name: "a name in another case", description: "<aside> is HTML", want: issues.FormatMarkdown},
		{name: "a closing tag alone", description: "</Aside>", want: issues.FormatMarkdown},
		{name: "an escaped tag", description: `Write \<Aside> to make one.`, want: issues.FormatMarkdown},
		{name: "a backslash escaped before a tag", description: `A path ends in \\<Aside>here</Aside>`, want: issues.FormatMDX},
		{name: "an escaped backslash, then an escaped tag", description: `Write \\\<Aside> to make one.`, want: issues.FormatMarkdown},
		{name: "a code span", description: "Write `<Aside>` to make one.", want: issues.FormatMarkdown},
		{name: "a double code span", description: "Write ``a ` <Badge /> `` here.", want: issues.FormatMarkdown},
		{name: "a code span across lines", description: "Write `<Aside\ntype=\"note\">` here.", want: issues.FormatMarkdown},
		{name: "a backtick that closes nothing", description: "A ` then <Badge text=\"x\" />", want: issues.FormatMDX},
		{name: "a code span doesn't cross a blank line", description: "A `\n\n<Badge text=\"x\" /> `", want: issues.FormatMDX},
		{name: "a fenced block", description: "```mdx\n<Aside>Hi</Aside>\n```", want: issues.FormatMarkdown},
		{name: "a tilde fence", description: "~~~\n<Flow />\n~~~", want: issues.FormatMarkdown},
		{name: "a longer fence holds a shorter one", description: "````\n```\n<Flow />\n```\n````", want: issues.FormatMarkdown},
		{name: "after a fence closes", description: "```\ncode\n```\n<Aside>Hi</Aside>", want: issues.FormatMDX},
		{name: "a fence with backticks in its info isn't one", description: "``` `x` ```\n<Aside>Hi</Aside>", want: issues.FormatMDX},
		{name: "a fence in a quote", description: "> ```\n> <Aside>Hi</Aside>\n> ```", want: issues.FormatMarkdown},
		{name: "a fence that never closes", description: "```\n<Aside>Hi</Aside>", want: issues.FormatMarkdown},
		{name: "a fence in a list", description: "- Step\n\n  ```\n  <Card />\n  ```", want: issues.FormatMarkdown},
		{name: "a fence's info string", description: "```<Aside>\ncode\n```", want: issues.FormatMarkdown},
		{name: "an indented block", description: "Example:\n\n    <Aside>Hi</Aside>", want: issues.FormatMarkdown},
		{name: "a block indented by a tab", description: "Example:\n\n\t<Aside>Hi</Aside>", want: issues.FormatMarkdown},
		{name: "an indented line goes on with its paragraph", description: "Example:\n    <Aside>Hi</Aside>", want: issues.FormatMDX},
		{name: "a list item's indented paragraph", description: "- Step\n\n    <Aside>Hi</Aside>", want: issues.FormatMDX},
		{name: "an indented block in a list item", description: "- Step\n\n      <Card />", want: issues.FormatMarkdown},
		{name: "an indented component's children", description: "<Tabs>\n    <TabItem label=\"A\">a</TabItem>\n</Tabs>", want: issues.FormatMDX},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := issues.FormatOf(tt.description); got != tt.want {
				t.Errorf("FormatOf(%q) = %q, want %q", tt.description, got, tt.want)
			}
			if got := (issues.Issue{Description: tt.description}).DescriptionFormat(); got != tt.want {
				t.Errorf("DescriptionFormat() = %q, want %q", got, tt.want)
			}
		})
	}
}
