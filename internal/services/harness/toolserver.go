package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"cobranch.dev/internal/services/agents"
)

// The tools that reach the tool server's, which are too many to describe to the model on every turn.
const (
	describeToolsName = "cobranch_tools"
	callToolName      = "cobranch"
)

// adminPrefix starts the names of the Admin API's tools, which take a role on the installation, and no agent holds one.
const adminPrefix = "admin_"

// listTimeout is the longest a task waits, as its pod starts, for the tool server to list its tools.
const listTimeout = 30 * time.Second

// ErrNoAnswer is a call of the tool server's tool that got no answer, so that it may have happened or not.
var ErrNoAnswer = errors.New("cobranch gave no answer")

// ToolServer is Cobranch's MCP server, which offers every operation of its API as a tool, as the task's own token.
type ToolServer interface {
	// ServerTools lists the tools the server offers.
	ServerTools(ctx context.Context) ([]ServerTool, error)
	// CallTool calls t with input, a JSON object, and answers its output. An error is the call's failure, or wraps
	// ErrNoAnswer.
	CallTool(ctx context.Context, t ServerTool, input json.RawMessage) (string, error)
}

// ServerTool is a tool of the tool server.
type ServerTool struct {
	Spec
	// ReadOnly is whether it changes nothing, and Repeatable whether calling it again changes nothing more.
	ReadOnly, Repeatable bool
}

// serverTools are the tools that reach the tool server's, those its task's kind lets it call: none without a server.
// A server that doesn't list its tools leaves the task without them, since what else it has may be all it needs.
func (r *run) serverTools(ctx context.Context) []Tool {
	if r.toolServer == nil || r.kit.End != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	listed, err := r.toolServer.ServerTools(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "Listing the MCP server's tools failed: the task works without them", "error", err)
		return nil
	}
	listed = slices.DeleteFunc(listed, func(t ServerTool) bool {
		return strings.HasPrefix(t.Name, adminPrefix) || r.kit.MayCall != nil && !r.kit.MayCall(t)
	})
	if len(listed) == 0 {
		return nil
	}
	return []Tool{chatTool{describeToolsSpec(listed), describeTools(listed)}, chatTool{callToolSpec, r.callServerTool(listed)}}
}

// callToolSpec describes cobranch to the model. Its input is text, since not every provider takes an object whose
// properties its schema doesn't name.
var callToolSpec = Spec{
	Name: callToolName,
	Description: "Calls one of Cobranch's tools, which do what people do in Cobranch, within what you and whoever assigned your task " +
		"may do. " + describeToolsName + " lists them: ask it what a tool takes before you first call it.",
	Parameters: json.RawMessage(`{"type":"object","properties":{` +
		`"tool":{"type":"string","description":"The tool's name, such as get_issue"},` +
		`"input":{"type":"string","description":"What the tool takes, a JSON object, such as {\"org\":\"acme\",\"number\":42}"}},` +
		`"required":["tool","input"]}`),
}

// describeToolsSpec describes cobranch_tools to the model, with the names of the listed tools.
func describeToolsSpec(listed []ServerTool) Spec {
	names := make([]string, 0, len(listed))
	for _, t := range listed {
		names = append(names, t.Name)
	}
	return Spec{
		Name: describeToolsName,
		Description: "Describes Cobranch's tools, which " + callToolName + " calls: what each does and takes. Name those you may need. " +
			"The tools: " + strings.Join(names, ", ") + ".",
		Parameters: json.RawMessage(`{"type":"object","properties":{` +
			`"tools":{"type":"array","items":{"type":"string"},"description":"The tools' names, such as create_issue"}},` +
			`"required":["tools"]}`),
	}
}

// describeTools runs cobranch_tools: what each of the listed tools a call names does, and the JSON Schema of its input.
func describeTools(listed []ServerTool) func(context.Context, Call) (string, error) {
	return func(_ context.Context, c Call) (string, error) {
		var args struct {
			Tools []string `json:"tools"`
		}
		if err := json.Unmarshal(c.Arguments, &args); err != nil || len(args.Tools) == 0 {
			return "", errors.New("it takes tools, a list of the tools' names")
		}
		out := make([]string, 0, len(args.Tools))
		for _, name := range args.Tools {
			t, err := toolNamed(listed, name)
			if err != nil {
				out = append(out, err.Error())
				continue
			}
			out = append(out, "## "+t.Name+"\n\n"+t.Description+"\n\nInput: "+string(t.Parameters))
		}
		return strings.Join(out, "\n\n"), nil
	}
}

// callServerTool runs cobranch: a call of one of the listed tools. A call that an earlier pod left without a result
// runs again only when that changes nothing more; otherwise, as when the server gives no answer, the model hears that
// it may have happened.
func (r *run) callServerTool(listed []ServerTool) func(context.Context, Call) (string, error) {
	return func(ctx context.Context, c Call) (string, error) {
		var args struct {
			Tool  string          `json:"tool"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(c.Arguments, &args); err != nil {
			return "", fmt.Errorf("it takes an object of tool and input: %w", err)
		}
		t, err := toolNamed(listed, args.Tool)
		if err != nil {
			return "", err
		}
		input, err := toolInput(args.Input)
		if err != nil {
			return "", err
		}
		repeatable := t.ReadOnly || t.Repeatable
		if !repeatable && c.Key == r.interruptedKey {
			return "", fmt.Errorf("the task's pod stopped during this call, and it wasn't made again. %s", mayHaveHappened)
		}
		out, err := r.toolServer.CallTool(ctx, t, input)
		switch {
		case errors.Is(err, ErrNoAnswer) && !repeatable:
			return out, fmt.Errorf("%s: %w. %s", t.Name, err, mayHaveHappened)
		case err != nil:
			return out, fmt.Errorf("%s: %w", t.Name, err)
		}
		return out, nil
	}
}

// mayHaveHappened tells the model what to do about a call whose outcome nobody knows.
const mayHaveHappened = "It may have happened: read what it would have changed before you call it again."

// toolNamed is the listed tool of name.
func toolNamed(listed []ServerTool, name string) (ServerTool, error) {
	i := slices.IndexFunc(listed, func(t ServerTool) bool { return t.Name == name })
	if i < 0 {
		return ServerTool{}, fmt.Errorf("there is no Cobranch tool %q for this task: %s lists those there are", name, describeToolsName)
	}
	return listed[i], nil
}

// toolInput is the JSON object given holds as text, or is itself, as some models write it; an empty one for none.
func toolInput(given json.RawMessage) (json.RawMessage, error) {
	var text string
	if json.Unmarshal(given, &text) == nil {
		given = json.RawMessage(text)
	}
	if len(given) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(given, &object); err != nil {
		return nil, fmt.Errorf("input isn't a JSON object: %w", err)
	}
	return given, nil
}

// interrupted is the key of the call that an earlier pod may have been running when it stopped: the first of the last
// turn's without a result, since calls run in order, finish last; empty for none.
func interrupted(entries []agents.Entry) (string, error) {
	s, err := read(entries)
	if err != nil {
		return "", err
	}
	for _, c := range s.pending {
		if c.Name != finishName {
			return c.Key, nil
		}
	}
	return "", nil
}
