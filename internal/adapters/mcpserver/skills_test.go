package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// skillsPattern finds the files of the skills of the Claude Code plugin this repository publishes (claude/plugin): each
// skill's SKILL.md and the pages beside it that it sends Claude to. Their instructions name the tools Claude calls.
var skillsPattern = filepath.Join("..", "..", "..", "claude", "plugin", "skills", "*", "*.md")

// oneWordTools are the MCP server's tools whose names are a single word, which a skill's text can't tell from an
// ordinary word between backticks, such as `main` or `etag`; TestOneWordTools keeps the list whole.
var oneWordTools = []string{"whoami"}

// toolNamePattern finds a tool's name as a skill writes it: alone between backticks, in snake_case or one of
// oneWordTools. Anything else between backticks, such as `state: neutral`, a path or an argument in camelCase, names
// no tool.
var toolNamePattern = regexp.MustCompile("`([a-z][a-z0-9]*(?:_[a-z0-9]+)+|" + strings.Join(oneWordTools, "|") + ")`")

// toolNames are the tools a skill's text names, in the order it first names them.
func toolNames(skill string) []string {
	var names []string
	for _, match := range toolNamePattern.FindAllStringSubmatch(skill, -1) {
		if !slices.Contains(names, match[1]) {
			names = append(names, match[1])
		}
	}
	return names
}

func TestToolNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		skill string
		want  []string
	}{
		{name: "a tool alone between backticks", skill: "Call `get_version` first.", want: []string{"get_version"}},
		{name: "each tool once, in order", skill: "`merge_branch`, then `get_branch`, then `merge_branch` again",
			want: []string{"merge_branch", "get_branch"}},
		{name: "a word without an underscore", skill: "Pass `ifMatch` `*` and `waitSeconds` 50 on `main`.", want: nil},
		{name: "a one-word tool", skill: "Call `whoami`, not `whoamI` or `whoami_x`.", want: []string{"whoami", "whoami_x"}},
		{name: "more than a name between backticks", skill: "Set `state: changes_requested` in `/cobranch.yaml`.", want: nil},
		{name: "a skill's name, an event's kind, a prefix", skill: "`ship-a-branch` on `auto_merge.changed`, `mcp__plugin_x__`",
			want: nil},
		{name: "a fenced block holds no tool", skill: "```sh\ngit -c credential.helper= push\n```", want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := toolNames(test.skill); !slices.Equal(got, test.want) {
				t.Errorf("toolNames(%q) = %q; want %q", test.skill, got, test.want)
			}
		})
	}
}

// TestSkillsNameTheServersTools holds the plugin's skills to the tools: every tool a skill's file names is one the MCP
// server offers, so renaming or removing a tool fails here until the skills follow, and every skill's SKILL.md checks
// the installation's version with get_version.
func TestSkillsNameTheServersTools(t *testing.T) {
	t.Parallel()
	offered := map[string]bool{}
	for _, tool := range Tools() {
		offered[tool.Name] = true
	}
	paths, err := filepath.Glob(skillsPattern)
	if err != nil {
		t.Fatalf("filepath.Glob(%q) = %v", skillsPattern, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no skill matches %s", skillsPattern)
	}
	for _, path := range paths {
		t.Run(filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path)), func(t *testing.T) {
			t.Parallel()
			skill, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("os.ReadFile(%q) = %v", path, err)
			}
			named := toolNames(string(skill))
			if filepath.Base(path) == "SKILL.md" && !slices.Contains(named, "get_version") {
				t.Errorf("%s doesn't name get_version: every skill checks the installation's version first", path)
			}
			for _, name := range named {
				if !offered[name] {
					t.Errorf("%s names tool %s, which the MCP server doesn't offer", path, name)
				}
			}
		})
	}
}

// TestOneWordTools holds oneWordTools to the tools whose names are one word, so that a skill naming any of them is
// checked as it names them, and naming one the server dropped fails.
func TestOneWordTools(t *testing.T) {
	t.Parallel()
	var offered []string
	for _, tool := range Tools() {
		if !strings.Contains(tool.Name, "_") {
			offered = append(offered, tool.Name)
		}
	}
	slices.Sort(offered)
	if listed := slices.Sorted(slices.Values(oneWordTools)); !slices.Equal(listed, offered) {
		t.Errorf("oneWordTools = %q; the MCP server's one-word tools are %q", listed, offered)
	}
}
