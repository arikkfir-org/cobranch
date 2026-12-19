package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
)

// modPattern finds the files of the Claude Code plugin's mod (claude/plugin/hooks), which call Cobranch through the
// session's connection to this server.
var modPattern = filepath.Join("..", "..", "..", "claude", "plugin", "hooks", "*.js")

// modAllowed are the calls on the mods API the mod may make, as the design lists them: a namespace's name allows all
// of its methods. claude plugin validate prints the calls a mod makes; this holds them to the list.
var modAllowed = []string{"mcp.connect", "mcp.call", "process.run", "session.cwd", "session.id", "session.info", "session.surfaces",
	"clock.every", "clock.after", "clock.now", "command.register", "prompt.submit", "ui", "store"}

var (
	// apiCallPattern finds a call on the mods API, written out as $.namespace.method.
	apiCallPattern = regexp.MustCompile(`\$\.([A-Za-z_]\w*)(?:\.([A-Za-z_]\w*))?`)
	// toolCallPattern finds a call of an MCP tool and the tool's name, which the mod writes as a string literal.
	toolCallPattern = regexp.MustCompile(`\$\.mcp\.call\(\s*[^,()]+,\s*'([a-z_]+)'`)
	// processPattern finds a process the mod starts and the program it starts, which the mod writes as a string literal.
	processPattern = regexp.MustCompile(`\$\.process\.run\(\s*\[\s*'([^']*)'`)
)

// modCalls are what a hooks file's code calls: the mods API's methods as namespace.method, the MCP tools by name, and
// the programs it starts; a call whose tool or program isn't a literal reads as "".
type modCalls struct {
	api, tools, programs []string
}

// callsOf reads the calls a hooks file's code makes.
func callsOf(code string) modCalls {
	var calls modCalls
	for _, match := range apiCallPattern.FindAllStringSubmatch(code, -1) {
		calls.api = append(calls.api, strings.TrimSuffix(match[1]+"."+match[2], "."))
	}
	tools := toolCallPattern.FindAllStringSubmatch(code, -1)
	for _, match := range tools {
		calls.tools = append(calls.tools, match[1])
	}
	for range strings.Count(code, "$.mcp.call(") - len(tools) {
		calls.tools = append(calls.tools, "")
	}
	programs := processPattern.FindAllStringSubmatch(code, -1)
	for _, match := range programs {
		calls.programs = append(calls.programs, match[1])
	}
	for range strings.Count(code, "$.process.run(") - len(programs) {
		calls.programs = append(calls.programs, "")
	}
	return calls
}

func TestCallsOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		code string
		want modCalls
	}{
		{name: "a tool by its name", code: "await $.mcp.call(state.server, 'get_branch', { org })",
			want: modCalls{api: []string{"mcp.call"}, tools: []string{"get_branch"}}},
		{name: "a tool by a variable", code: "await $.mcp.call(server, tool, {})", want: modCalls{api: []string{"mcp.call"}, tools: []string{""}}},
		{name: "git", code: "$.process.run(['git', ...args], { cwd })", want: modCalls{api: []string{"process.run"}, programs: []string{"git"}}},
		{name: "a program by a variable", code: "$.process.run(argv)", want: modCalls{api: []string{"process.run"}, programs: []string{""}}},
		{name: "a namespace alone", code: "const ui = $.ui", want: modCalls{api: []string{"ui"}}},
		{name: "the network", code: "await $.http.fetch(url)", want: modCalls{api: []string{"http.fetch"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := callsOf(tt.code); !slices.Equal(got.api, tt.want.api) || !slices.Equal(got.tools, tt.want.tools) ||
				!slices.Equal(got.programs, tt.want.programs) {
				t.Errorf("callsOf(%q) = %+v, want %+v", tt.code, got, tt.want)
			}
		})
	}
}

// TestModCallsReadToolsOnly holds the plugin's mod to what its design lets it do: it calls only the mods API's methods
// in modAllowed, starts no program but git, and calls only this server's read tools, each named as it is offered, so
// that a tool that changes something, or one renamed or removed, fails here.
func TestModCallsReadToolsOnly(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	listed, err := connect(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools() = %v", err)
	}
	readOnly := map[string]bool{}
	for _, tool := range listed.Tools {
		readOnly[tool.Name] = tool.Annotations != nil && tool.Annotations.ReadOnlyHint
	}
	paths, err := filepath.Glob(modPattern)
	if err != nil {
		t.Fatalf("filepath.Glob(%q) = %v", modPattern, err)
	}
	if len(paths) == 0 {
		t.Fatalf("no hooks file matches %s", modPattern)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			t.Parallel()
			code, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("os.ReadFile(%q) = %v", path, err)
			}
			checkModCalls(t, path, callsOf(string(code)), readOnly)
		})
	}
}

// checkModCalls fails for each call of a hooks file at path that its design doesn't allow.
func checkModCalls(t *testing.T, path string, calls modCalls, readOnly map[string]bool) {
	t.Helper()
	for _, call := range calls.api {
		namespace, _, _ := strings.Cut(call, ".")
		if !slices.Contains(modAllowed, call) && !slices.Contains(modAllowed, namespace) {
			t.Errorf("%s calls $.%s, which isn't among the mod's calls %q", path, call, modAllowed)
		}
	}
	for _, tool := range calls.tools {
		switch {
		case tool == "":
			t.Errorf("%s calls a tool it doesn't name: write the tool's name as a string in $.mcp.call", path)
		case !readOnly[tool]:
			t.Errorf("%s calls tool %s, which isn't one of the MCP server's read tools", path, tool)
		}
	}
	for _, program := range calls.programs {
		if program != "git" {
			t.Errorf("%s starts %q: the mod starts git alone, named as a string in $.process.run", path, program)
		}
	}
}
