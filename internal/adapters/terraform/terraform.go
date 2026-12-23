// Package terraform drives the Terraform command for a delivery's pod: it plans each of the delivery's roots in its
// workspace and applies the plans that hold changes, or destroys the roots for a teardown, and reports where each
// root stands as it goes. It knows nothing of what the roots manage: it runs the command the repository's image
// holds, in the directories /cobranch.yaml names
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "Terraform
// roots").
package terraform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/terraform")

// planChanges is the exit code of `plan -detailed-exitcode` for a plan that succeeded and holds changes.
const planChanges = 2

// Driver runs a delivery's Terraform roots in a checkout.
type Driver struct {
	// Dir is the checkout the roots' paths are relative to, and Scratch a directory of the driver's own, outside the
	// checkout, where it keeps each root's plan between planning and applying it.
	Dir, Scratch string
	// Environ is the environment every command starts from, as os.Environ gives it; a root's own variables come on top.
	Environ []string
	// Report tells Cobranch where a root stands. A report that fails stops the driver: Cobranch must know that a root
	// began to apply before it does.
	Report func(ctx context.Context, report code.TerraformRootReport) error
	// Stdout and Stderr take the commands' output, which the pod's log keeps.
	Stdout, Stderr io.Writer
}

// Do runs what run asks of its roots: a delivery and a look plan each root, in order, and apply the plans that hold
// changes; a teardown destroys them, last first, each with its workspace. It stops at the first root that fails,
// reports it failed, with its plan and how far its apply got when it had one, and answers why, naming the root.
func (d Driver) Do(ctx context.Context, run delivery.TerraformRun) (err error) {
	ctx, span := tracer.Start(ctx, "terraform.Driver.Do")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.terraform.action", string(run.Action)), attribute.String("cobranch.terraform.workspace", run.Workspace),
		attribute.Int("cobranch.terraform.roots.count", len(run.Roots)))
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
	}()
	if run.Command == "" || run.Workspace == "" {
		return errors.New("a Terraform run names its command and its workspace")
	}
	roots, each := run.Roots, d.deliver
	switch run.Action {
	case delivery.TerraformDeliver:
	case delivery.TerraformLook:
		each = d.look
	case delivery.TerraformDestroy:
		roots, each = slices.Clone(run.Roots), d.destroy
		slices.Reverse(roots)
	default:
		return fmt.Errorf("%q is not something a Terraform run does", run.Action)
	}
	for _, root := range roots {
		c := command{driver: d, name: run.Command, workspace: run.Workspace, root: root}
		if report, err := each(ctx, c); err != nil {
			report.Name, report.State = root.Name, code.TerraformFailed
			// The root's failure is what matters: a report that fails too has nothing to add to it.
			_ = d.Report(ctx, report)
			return fmt.Errorf("root %s: %w", root.Name, err)
		}
	}
	return nil
}

// look plans one root in its workspace and reports whether its plan holds changes, which is drift; it applies
// nothing.
func (d Driver) look(ctx context.Context, c command) (code.TerraformRootReport, error) {
	_, _, err := d.plan(ctx, c)
	return code.TerraformRootReport{}, err
}

// plan plans one root in its workspace and reports the plan: unchanged, with the root's outputs, or planned with what
// it would change. It answers the report and the file that holds the plan when it holds changes, and no file otherwise.
func (d Driver) plan(ctx context.Context, c command) (code.TerraformRootReport, string, error) {
	if err := c.selectWorkspace(ctx); err != nil {
		return code.TerraformRootReport{}, "", err
	}
	planFile := filepath.Join(d.Scratch, c.root.Name+".tfplan")
	args := append([]string{"plan", "-input=false", "-detailed-exitcode", "-out=" + planFile}, c.vars()...)
	switch exit, said, err := c.run(ctx, d.Stdout, args...); {
	case err != nil:
		return code.TerraformRootReport{}, "", fmt.Errorf("planning: %w", err)
	case exit == 0:
		report := code.TerraformRootReport{Name: c.root.Name, State: code.TerraformUnchanged, Outputs: c.outputs(ctx)}
		return report, "", wrapIf(d.Report(ctx, report), "reporting its plan")
	case exit != planChanges:
		return code.TerraformRootReport{}, "", fmt.Errorf("planning failed: %w", c.exited("plan", exit, said))
	}
	report, err := c.summary(ctx, planFile)
	if err != nil {
		return code.TerraformRootReport{}, "", err
	}
	return report, planFile, wrapIf(d.Report(ctx, report), "reporting its plan")
}

// deliver plans one root in its workspace and applies the plan when it holds changes, reporting each step, the last
// with how the apply ended for each resource and the root's outputs. It answers the plan with those results when the
// apply fails.
func (d Driver) deliver(ctx context.Context, c command) (code.TerraformRootReport, error) {
	report, planFile, err := d.plan(ctx, c)
	if err != nil || planFile == "" {
		return code.TerraformRootReport{}, err
	}
	report.State = code.TerraformApplying
	if err := d.Report(ctx, report); err != nil {
		return report, fmt.Errorf("reporting that it applies: %w", err)
	}
	if report.Resources, err = c.apply(ctx, planFile, report.Resources); err != nil {
		return report, fmt.Errorf("applying: %w", err)
	}
	report.State, report.Outputs = code.TerraformApplied, c.outputs(ctx)
	return report, wrapIf(d.Report(ctx, report), "reporting that it applied")
}

// destroy destroys what one root manages in its workspace, and then the workspace, unless it is the default one,
// which Terraform never deletes.
func (d Driver) destroy(ctx context.Context, c command) (code.TerraformRootReport, error) {
	if err := c.selectWorkspace(ctx); err != nil {
		return code.TerraformRootReport{}, err
	}
	if err := d.Report(ctx, code.TerraformRootReport{Name: c.root.Name, State: code.TerraformDestroying}); err != nil {
		return code.TerraformRootReport{}, fmt.Errorf("reporting that it destroys: %w", err)
	}
	if err := c.succeed(ctx, append([]string{"destroy", "-input=false", "-auto-approve"}, c.vars()...)...); err != nil {
		return code.TerraformRootReport{}, fmt.Errorf("destroying: %w", err)
	}
	if c.workspace != delivery.DefaultWorkspace {
		if err := c.succeed(ctx, "workspace", "select", delivery.DefaultWorkspace); err != nil {
			return code.TerraformRootReport{}, fmt.Errorf("leaving workspace %s: %w", c.workspace, err)
		}
		if err := c.succeed(ctx, "workspace", "delete", c.workspace); err != nil {
			return code.TerraformRootReport{}, fmt.Errorf("deleting workspace %s: %w", c.workspace, err)
		}
	}
	return code.TerraformRootReport{}, wrapIf(d.Report(ctx, code.TerraformRootReport{Name: c.root.Name, State: code.TerraformDestroyed}), "reporting that it destroyed")
}

// command is the Terraform command as one root runs it: in the root's directory, with the root's environment.
type command struct {
	driver    Driver
	name      string
	workspace string
	root      delivery.TerraformRunRoot
}

// selectWorkspace initializes the root and selects its workspace, which it creates the first time.
func (c command) selectWorkspace(ctx context.Context) error {
	if err := c.succeed(ctx, "init", "-input=false"); err != nil {
		return fmt.Errorf("initializing: %w", err)
	}
	return wrapIf(c.succeed(ctx, "workspace", "select", "-or-create", c.workspace), "selecting workspace "+c.workspace)
}

// vars are the root's input variables as flags, in the order of their names.
func (c command) vars() []string {
	flags := make([]string, 0, 2*len(c.root.Vars))
	for _, name := range slices.Sorted(maps.Keys(c.root.Vars)) {
		flags = append(flags, "-var", name+"="+c.root.Vars[name])
	}
	return flags
}

// succeed runs the command with args, its output going to the driver's, and fails unless it exits 0.
func (c command) succeed(ctx context.Context, args ...string) error {
	exit, said, err := c.run(ctx, c.driver.Stdout, args...)
	switch {
	case err != nil:
		return err
	case exit != 0:
		return c.exited(args[0], exit, said)
	}
	return nil
}

// exited is the error of the command's subcommand that exited with code exit, with the error it said, if it said one:
// the pod's log ends with it, and so the root's reason names what the command reported rather than its exit code alone.
func (c command) exited(subcommand string, exit int, said string) error {
	if said == "" {
		return fmt.Errorf("%s %s exited %d", c.name, subcommand, exit)
	}
	return fmt.Errorf("%s %s exited %d: %s", c.name, subcommand, exit, said)
}

// errorKeptBytes is how much of the end of a command's standard error the driver keeps to find the error it said, and
// errorSaidRunes the most of that error it repeats.
const (
	errorKeptBytes = 64 << 10
	errorSaidRunes = 200
)

// lastBytes keeps the last limit bytes written to it.
type lastBytes struct {
	kept  []byte
	limit int
}

// Write keeps p, dropping what came more than limit bytes before its end.
func (l *lastBytes) Write(p []byte) (int, error) {
	l.kept = append(l.kept, p...)
	if len(l.kept) > l.limit {
		l.kept = l.kept[len(l.kept)-l.limit:]
	}
	return len(p), nil
}

// errorSaid is the summary of the first error the command wrote to its standard error, as Terraform and OpenTofu write
// one: a line that starts with "Error: ", inside the box they draw around a diagnostic. Empty when it wrote none.
func errorSaid(stderr []byte) string {
	for line := range strings.Lines(string(jobs.Plain(stderr))) {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "│"))
		if summary, ok := strings.CutPrefix(line, "Error: "); ok && summary != "" {
			return shortSaid(summary)
		}
	}
	return ""
}

// shortSaid is an error's summary as the driver repeats it: its first errorSaidRunes characters.
func shortSaid(summary string) string {
	if runes := []rune(summary); len(runes) > errorSaidRunes {
		return string(runes[:errorSaidRunes]) + "…"
	}
	return summary
}

// run runs the command with args in the root's directory, its standard output going to stdout, and answers its exit
// code and, when that isn't 0, the error it said; an error only when it couldn't run.
func (c command) run(ctx context.Context, stdout io.Writer, args ...string) (int, string, error) {
	dir := filepath.Join(c.driver.Dir, filepath.FromSlash(c.root.Path))
	cmd := exec.CommandContext(ctx, c.name, args...) //nolint:gosec // the command and its roots are the repository's own, run in its own pod
	stderrEnd := &lastBytes{limit: errorKeptBytes}
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stdout, io.MultiWriter(c.driver.Stderr, stderrEnd)
	cmd.Env = append(slices.Clone(c.driver.Environ), "TF_IN_AUTOMATION=1", "TF_INPUT=0")
	for _, name := range slices.Sorted(maps.Keys(c.root.Env)) {
		cmd.Env = append(cmd.Env, name+"="+c.root.Env[name])
	}
	_, _ = fmt.Fprintf(c.driver.Stdout, "\n==> %s: %s %s\n", c.root.Name, c.name, strings.Join(shown(args), " ")) // the log is gone; nothing to tell
	err := cmd.Run()
	var exited *exec.ExitError
	switch {
	case errors.As(err, &exited):
		return exited.ExitCode(), errorSaid(stderrEnd.kept), nil
	case err != nil:
		return 0, "", fmt.Errorf("running %s %s in %s: %w", c.name, args[0], c.root.Path, err)
	}
	return 0, "", nil
}

// shown is args as the log shows them: an input variable by its name alone, since its value may be a secret's.
func shown(args []string) []string {
	out := slices.Clone(args)
	for i := 1; i < len(out); i++ {
		if name, _, ok := strings.Cut(out[i], "="); ok && out[i-1] == "-var" {
			out[i] = name + "=…"
		}
	}
	return out
}

// summary reads the plan the root just made, as `show -json` prints it, and answers what it reports of it.
func (c command) summary(ctx context.Context, planFile string) (code.TerraformRootReport, error) {
	var shown bytes.Buffer
	exit, said, err := c.run(ctx, &shown, "show", "-json", planFile)
	switch {
	case err != nil:
		return code.TerraformRootReport{}, fmt.Errorf("reading its plan: %w", err)
	case exit != 0:
		return code.TerraformRootReport{}, fmt.Errorf("reading its plan: %w", c.exited("show", exit, said))
	}
	report, err := Summarize(shown.Bytes())
	if err != nil {
		return code.TerraformRootReport{}, fmt.Errorf("reading its plan: %w", err)
	}
	report.Name, report.State = c.root.Name, code.TerraformPlanned
	return report, nil
}

// Environ is environ without the variables named: what the pod's container got that the Terraform command, and the
// providers it runs, must not, such as the delivery's token.
func Environ(environ []string, without ...string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return slices.Contains(without, name)
	})
}

// Scratch makes a directory for a driver's plans, outside any checkout, and answers it with what removes it.
func Scratch() (string, func(), error) {
	dir, err := os.MkdirTemp("", "cobranch-terraform-")
	if err != nil {
		return "", nil, fmt.Errorf("making a directory for the plans: %w", err)
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil // a pod's scratch directory goes with the pod anyway
}

// wrapIf wraps err with what was being done, or answers nil without one.
func wrapIf(err error, what string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
