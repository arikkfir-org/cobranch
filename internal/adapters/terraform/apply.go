package terraform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"cobranch.dev/internal/services/code"
)

// applyEvent is what the driver reads of a line of `apply -json`: the line as a person reads it, a resource whose
// apply completed or failed, and an error with the resource it is about, when it is about one.
type applyEvent struct {
	Message string `json:"@message"`
	Type    string `json:"type"`
	Hook    struct {
		Resource struct {
			Addr string `json:"addr"`
		} `json:"resource"`
	} `json:"hook"`
	Diagnostic struct {
		Severity string `json:"severity"`
		Summary  string `json:"summary"`
		Detail   string `json:"detail"`
		Address  string `json:"address"`
	} `json:"diagnostic"`
}

// applyLog takes the output of `apply -json`, which says how the apply ended for each resource, and writes it to out
// as a person reads it, so that the pod's log stays one. It keeps how many of each resource's actions completed, the
// error Terraform reported for a resource, and the first error it reported at all.
type applyLog struct {
	out       io.Writer
	rest      []byte
	completed map[string]int
	errors    map[string]string
	said      string
}

// Write reads the complete lines of p and keeps the rest for the next write.
func (l *applyLog) Write(p []byte) (int, error) {
	l.rest = append(l.rest, p...)
	for {
		line, rest, found := bytes.Cut(l.rest, []byte("\n"))
		if !found {
			return len(p), nil
		}
		l.rest = rest
		l.read(line)
	}
}

// read takes one line: an event, or whatever else the command printed, which the log gets as it is.
func (l *applyLog) read(line []byte) {
	var e applyEvent
	if err := json.Unmarshal(line, &e); err != nil || e.Type == "" {
		_, _ = fmt.Fprintf(l.out, "%s\n", line) // the log is gone; nothing to tell
		return
	}
	_, _ = fmt.Fprintln(l.out, strings.TrimSpace(e.Message+"\n"+e.Diagnostic.Detail)) // the log is gone; nothing to tell
	switch {
	case e.Type == "apply_complete":
		if l.completed == nil {
			l.completed = map[string]int{}
		}
		l.completed[e.Hook.Resource.Addr]++
	case e.Type == "apply_errored":
		l.fail(e.Hook.Resource.Addr, "")
	case e.Type == "diagnostic" && e.Diagnostic.Severity == "error":
		said := cut(strings.Join(strings.Fields(e.Diagnostic.Summary+": "+e.Diagnostic.Detail), " "), code.MaxTerraformTextBytes)
		if l.said == "" {
			l.said = shortSaid(e.Diagnostic.Summary)
		}
		if e.Diagnostic.Address != "" {
			l.fail(e.Diagnostic.Address, strings.TrimSuffix(said, ":"))
		}
	}
}

// fail keeps that the apply failed for the resource at address, with the first error Terraform reported for it.
func (l *applyLog) fail(address, said string) {
	if l.errors == nil {
		l.errors = map[string]string{}
	}
	if l.errors[address] == "" {
		l.errors[address] = said
	}
}

// results is resources, each with how the apply ended for it: failed with Terraform's error, applied once every
// action the plan does to it completed, which they all did when the apply succeeded, and unreached otherwise. A
// resource the apply left between its actions, deleted and not yet created again, failed too.
func (l *applyLog) results(resources []code.TerraformResource, succeeded bool) []code.TerraformResource {
	out := slices.Clone(resources)
	for i, r := range out {
		said, failed := l.errors[r.Address]
		switch completed := l.completed[r.Address]; {
		case failed:
			out[i].Result, out[i].Error = code.TerraformResourceFailed, said
		case succeeded || completed >= len(r.Actions):
			out[i].Result = code.TerraformResourceApplied
		case completed > 0:
			out[i].Result, out[i].Error = code.TerraformResourceFailed, "The apply stopped between its actions."
		default:
			out[i].Result = code.TerraformResourceUnreached
		}
	}
	return out
}

// cut is text, at most limit bytes of it and whole characters only.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit-len("…")], "") + "…"
}

// apply applies the plan in planFile and answers resources with how the apply ended for each; it fails, with the
// first error Terraform reported, when the apply did.
func (c command) apply(ctx context.Context, planFile string, resources []code.TerraformResource) ([]code.TerraformResource, error) {
	log := &applyLog{out: c.driver.Stdout}
	exit, said, err := c.run(ctx, log, "apply", "-json", "-input=false", planFile)
	if len(log.rest) > 0 {
		log.read(log.rest)
	}
	switch {
	case err != nil:
		return log.results(resources, false), err
	case exit != 0:
		if said == "" {
			said = log.said
		}
		return log.results(resources, false), c.exited("apply", exit, said)
	}
	return log.results(resources, true), nil
}

// outputs reads the root's outputs as `output -json` prints them, which the log never gets: their names, at most
// code.MaxTerraformOutputs, and the values of those Terraform doesn't mark sensitive, as text. Terraform refuses an
// output that holds a sensitive value and isn't marked so, so a value that leaves the pod is one the root's author
// published. A root whose outputs can't be read reports none, and its log says why: the apply stands.
func (c command) outputs(ctx context.Context) []code.TerraformOutput {
	var printed bytes.Buffer
	exit, said, err := c.run(ctx, &printed, "output", "-json")
	var read map[string]struct {
		Sensitive bool            `json:"sensitive"`
		Value     json.RawMessage `json:"value"`
	}
	if err == nil && exit != 0 {
		err = c.exited("output", exit, said)
	}
	if err == nil {
		err = json.Unmarshal(printed.Bytes(), &read)
	}
	if err != nil {
		_, _ = fmt.Fprintf(c.driver.Stderr, "root %s reports no outputs: reading them: %v\n", c.root.Name, err) // the log is gone; nothing to tell
		return nil
	}
	names := slices.Sorted(maps.Keys(read))
	outputs := make([]code.TerraformOutput, 0, len(names))
	for _, name := range names[:min(len(names), code.MaxTerraformOutputs)] {
		output := code.TerraformOutput{Name: name, Sensitive: read[name].Sensitive}
		if !output.Sensitive {
			output.Value = cut(outputText(read[name].Value), code.MaxTerraformTextBytes)
		}
		outputs = append(outputs, output)
	}
	return outputs
}

// outputText is an output's value as text: a string as it is, anything else as compact JSON, null among it.
func outputText(value json.RawMessage) string {
	var text *string
	if err := json.Unmarshal(value, &text); err == nil && text != nil {
		return *text
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, value); err != nil {
		return string(value)
	}
	return compact.String()
}
