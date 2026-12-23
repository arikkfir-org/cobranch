package terraform_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/terraform"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// fakeCommand stands in for the Terraform command: it appends the root's directory, its arguments and the variables
// SECRET and COBRANCH_TOKEN as it got them to $FAKE/log, prints $FAKE/<subcommand>.json when there is one, and exits with the code in
// $FAKE/<subcommand>.<root directory>.exit, or in $FAKE/<subcommand>.exit, or 0; before it exits with such a code, it
// writes $FAKE/stderr, when there is one, to its standard error.
const fakeCommand = `#!/bin/sh
set -eu
root="$(basename "$PWD")"
echo "$root: $* [SECRET=${SECRET:-} TOKEN=${COBRANCH_TOKEN:-} AUTOMATION=${TF_IN_AUTOMATION:-}]" >> "$FAKE/log"
if [ -f "$FAKE/$1.json" ]; then cat "$FAKE/$1.json"; fi
for f in "$FAKE/$1.$root.exit" "$FAKE/$1.exit"; do
  if [ -f "$f" ]; then
    if [ -f "$FAKE/stderr" ]; then cat "$FAKE/stderr" >&2; fi
    exit "$(cat "$f")"
  fi
done
`

// fakeCommandPath is the fake command's file, which TestMain writes once, before any test starts a process: a fixture
// that wrote it while a parallel test forked one couldn't run it ("text file busy"), as the forked process holds the
// file open for writing until it runs its command (golang/go#22315).
var fakeCommandPath string

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

// runTests writes the fake command to a directory of its own, runs the tests and removes the directory.
func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "terraform-fake")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "creating the fake command's directory:", err) // stderr is gone; nothing to tell
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }() // a temporary directory the system cleans up anyway
	fakeCommandPath = filepath.Join(dir, "terraform")
	if err := os.WriteFile(fakeCommandPath, []byte(fakeCommand), 0o700); err != nil { //nolint:gosec // the fake command must run
		_, _ = fmt.Fprintln(os.Stderr, "writing the fake command:", err) // stderr is gone; nothing to tell
		return 1
	}
	return m.Run()
}

// showJSON is a plan that creates one resource, updates one, replaces one and leaves one alone.
const showJSON = `{"resource_changes":[
 {"address":"example_network.this","change":{"actions":["create"],"before":null,"after":{"name":"a"},"after_unknown":{"id":true,"tags":{}}}},
 {"address":"example_record.www","change":{"actions":["update"],"before":{"ttl":60,"name":"www","token":"old"},"after":{"ttl":300,"name":"www","token":"new"},"after_unknown":{}}},
 {"address":"example_disk.data","change":{"actions":["delete","create"],"before":{"size":1},"after":{"size":2},"after_unknown":{}}},
 {"address":"example_zone.this","change":{"actions":["no-op"],"before":{"name":"z"},"after":{"name":"z"},"after_unknown":{}}}]}`

// fixture is a checkout with roots network and dns, the fake command, and what the driver reported.
type fixture struct {
	fake    string
	driver  terraform.Driver
	reports []code.TerraformRootReport
	command string
}

func newFixture(t *testing.T, exits map[string]string) *fixture {
	t.Helper()
	f := &fixture{fake: t.TempDir()}
	checkout := t.TempDir()
	for _, root := range []string{"network", "dns"} {
		if err := os.MkdirAll(filepath.Join(checkout, "infra", root), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	f.command = fakeCommandPath
	files := map[string]string{"show.json": showJSON, "output.json": "{}"}
	for name, exit := range exits {
		files[name+".exit"] = exit
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(f.fake, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	environ := terraform.Environ([]string{"PATH=" + os.Getenv("PATH"), "FAKE=" + f.fake, "COBRANCH_TOKEN=cbd_secret", "COBRANCH_TERRAFORM={}"},
		"COBRANCH_TOKEN", "COBRANCH_TERRAFORM")
	f.driver = terraform.Driver{Dir: checkout, Scratch: t.TempDir(), Environ: environ, Stdout: io.Discard, Stderr: io.Discard,
		Report: func(_ context.Context, r code.TerraformRootReport) error {
			f.reports = append(f.reports, r)
			return nil
		}}
	return f
}

// run is a run of the fixture's two roots, network first, in workspace.
func (f *fixture) run(action delivery.TerraformAction, workspace string) delivery.TerraformRun {
	return delivery.TerraformRun{Action: action, Command: f.command, Workspace: workspace, Roots: []delivery.TerraformRunRoot{
		{Name: "network", Path: "infra/network", Vars: map[string]string{"region": "eu", "cidr": "10.0.0.0/8"}, Env: map[string]string{"SECRET": "s3cret"}},
		{Name: "dns", Path: "infra/dns"}}}
}

// log is what the fake command ran, a line each, without the plan files' directory.
func (f *fixture) log(t *testing.T) []string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(f.fake, "log"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(string(content), f.driver.Scratch+"/", "")), "\n")
}

// states is what the driver reported, as root:state, in order.
func (f *fixture) states() []string {
	out := make([]string, 0, len(f.reports))
	for _, r := range f.reports {
		out = append(out, r.Name+":"+string(r.State))
	}
	return out
}

// driverCase is a run of the fixture's roots, how the fake command's subcommands exit, and what the driver must
// answer, report and, when wantLog is set, run.
type driverCase struct {
	name       string
	action     delivery.TerraformAction
	workspace  string
	exits      map[string]string
	wantErr    string
	wantStates []string
	wantLog    []string
}

// driverCases are TestDriver's.
func driverCases() []driverCase {
	const networkEnv, dnsEnv = " [SECRET=s3cret TOKEN= AUTOMATION=1]", " [SECRET= TOKEN= AUTOMATION=1]"
	return []driverCase{
		{name: "a delivery applies the root whose plan holds changes", action: delivery.TerraformDeliver, workspace: "default",
			exits:      map[string]string{"plan.network": "2"},
			wantStates: []string{"network:planned", "network:applying", "network:applied", "dns:unchanged"},
			wantLog: []string{"network: init -input=false" + networkEnv, "network: workspace select -or-create default" + networkEnv,
				"network: plan -input=false -detailed-exitcode -out=network.tfplan -var cidr=10.0.0.0/8 -var region=eu" + networkEnv,
				"network: show -json network.tfplan" + networkEnv, "network: apply -json -input=false network.tfplan" + networkEnv,
				"network: output -json" + networkEnv, "dns: init -input=false" + dnsEnv, "dns: workspace select -or-create default" + dnsEnv,
				"dns: plan -input=false -detailed-exitcode -out=dns.tfplan" + dnsEnv, "dns: output -json" + dnsEnv}},
		{name: "a look plans every root and applies none, in the branch's workspace", action: delivery.TerraformLook, workspace: "feature-login",
			exits:      map[string]string{"plan": "2"},
			wantStates: []string{"network:planned", "dns:planned"}},
		{name: "a plan that fails stops before the next root", action: delivery.TerraformDeliver, workspace: "default",
			exits: map[string]string{"plan.network": "1"}, wantErr: "root network: planning failed", wantStates: []string{"network:failed"}},
		{name: "an apply that fails leaves the root failed after applying", action: delivery.TerraformDeliver, workspace: "default",
			exits: map[string]string{"plan": "2", "apply.network": "1"}, wantErr: "root network: applying:",
			wantStates: []string{"network:planned", "network:applying", "network:failed"}},
		{name: "an init that fails", action: delivery.TerraformDeliver, workspace: "default", exits: map[string]string{"init": "1"},
			wantErr: "root network: initializing:", wantStates: []string{"network:failed"}},
		{name: "a teardown destroys the last root first, with its workspace", action: delivery.TerraformDestroy, workspace: "feature-login",
			wantStates: []string{"dns:destroying", "dns:destroyed", "network:destroying", "network:destroyed"},
			wantLog: []string{"dns: init -input=false" + dnsEnv, "dns: workspace select -or-create feature-login" + dnsEnv,
				"dns: destroy -input=false -auto-approve" + dnsEnv, "dns: workspace select default" + dnsEnv,
				"dns: workspace delete feature-login" + dnsEnv, "network: init -input=false" + networkEnv,
				"network: workspace select -or-create feature-login" + networkEnv,
				"network: destroy -input=false -auto-approve -var cidr=10.0.0.0/8 -var region=eu" + networkEnv,
				"network: workspace select default" + networkEnv, "network: workspace delete feature-login" + networkEnv}},
		{name: "a teardown keeps the default workspace", action: delivery.TerraformDestroy, workspace: "default",
			exits: map[string]string{"destroy.network": "1"}, wantErr: "root network: destroying:",
			wantStates: []string{"dns:destroying", "dns:destroyed", "network:destroying", "network:failed"}},
		{name: "an unknown action", action: "import", workspace: "default", wantErr: "is not something a Terraform run does"},
		{name: "no workspace", action: delivery.TerraformDeliver, wantErr: "names its command and its workspace"},
	}
}

func TestDriver(t *testing.T) {
	t.Parallel()
	for _, tt := range driverCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tt.exits)
			err := f.driver.Do(context.Background(), f.run(tt.action, tt.workspace))
			if (tt.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Do() = %v, want %q", err, tt.wantErr)
			}
			if got := f.states(); !slices.Equal(got, tt.wantStates) {
				t.Errorf("reported %q, want %q", got, tt.wantStates)
			}
			if tt.wantLog != nil {
				if got := f.log(t); !slices.Equal(got, tt.wantLog) {
					t.Errorf("ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tt.wantLog, "\n"))
				}
			}
		})
	}
}

// TestDriverSaysTheError has a command that failed named with the error it wrote, in plain text and no longer than a
// reason reads, and without one when it wrote none.
func TestDriverSaysTheError(t *testing.T) {
	t.Parallel()
	const box = "\x1b[31m│\x1b[0m "
	tests := []struct {
		name, stderr, want string
	}{
		{name: "the summary of the error Terraform drew", want: "/terraform plan exited 1: Invalid provider configuration",
			stderr: "\x1b[31m╷\x1b[0m\n" + box + "\x1b[1m\x1b[31mError: \x1b[0m\x1b[1mInvalid provider configuration\x1b[0m\n" + box + "\n" + box +
				"Provider \"example\" requires explicit configuration.\n\x1b[31m╵\x1b[0m\n\x1b[0m"},
		{name: "the first of several", want: "/terraform plan exited 1: Unsupported argument",
			stderr: "Warning: Deprecated\n\nError: Unsupported argument\n\nError: Missing required argument\n"},
		{name: "a long one, cut", want: "/terraform plan exited 1: " + strings.Repeat("é", 200) + "…", stderr: "Error: " + strings.Repeat("é", 300) + "\n"},
		{name: "nothing that says what failed", want: "/terraform plan exited 1", stderr: "\x1b[0m\nsomething went wrong\n"},
		{name: "no output at all", want: "/terraform plan exited 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, map[string]string{"plan.network": "1"})
			if tt.stderr != "" {
				if err := os.WriteFile(filepath.Join(f.fake, "stderr"), []byte(tt.stderr), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := f.driver.Do(context.Background(), f.run(delivery.TerraformLook, "default"))
			if err == nil || !strings.HasSuffix(err.Error(), tt.want) || strings.ContainsRune(err.Error(), '\x1b') {
				t.Errorf("Do() = %q, want it to end with %q", err, tt.want)
			}
		})
	}
}

// TestDriverStopsBeforeApplying has a driver that can't say a root applies leave it unapplied: Cobranch must know
// before anything changes.
func TestDriverStopsBeforeApplying(t *testing.T) {
	t.Parallel()
	f := newFixture(t, map[string]string{"plan": "2"})
	f.driver.Report = func(_ context.Context, r code.TerraformRootReport) error {
		if r.State == code.TerraformApplying {
			return errors.New("the server is away")
		}
		return nil
	}
	if err := f.driver.Do(context.Background(), f.run(delivery.TerraformDeliver, "default")); err == nil || !strings.Contains(err.Error(), "reporting that it applies") {
		t.Fatalf("Do() = %v, want the report's failure", err)
	}
	if slices.ContainsFunc(f.log(t), func(line string) bool { return strings.Contains(line, ": apply ") }) {
		t.Errorf("ran %q, want no apply", f.log(t))
	}
}

// applyCase is what the fake command prints for apply and for output, how apply exits, and what the driver must
// report of root network at the end: its state, each resource as address result error, its outputs as name=value, a
// sensitive one as name (sensitive), and the end of the error it answers.
type applyCase struct {
	name, apply, output, exit  string
	wantState                  code.TerraformRootState
	wantResources, wantOutputs []string
	wantErr                    string
}

// applyCases are TestDriverSaysHowAnApplyEnded's.
func applyCases() []applyCase {
	// complete is the event of one action's completion: Terraform applies a replacement as a delete and a create, each
	// with its own events (ResourceInstanceChange.Simplify).
	complete := func(address, action string) string {
		return `{"@message":"` + address + `: ` + action + ` complete","type":"apply_complete","hook":{"resource":{"addr":"` + address + `"},"action":"` +
			action + `"}}` + "\n"
	}
	const quota = `{"@message":"Error: Quota exceeded","type":"diagnostic","diagnostic":{"severity":"error","summary":"Quota exceeded",` +
		`"detail":"The zone holds\n100 records.","address":"example_record.www"}}` + "\n"
	return []applyCase{
		{name: "an apply that succeeds applied every resource, and reads the outputs",
			apply: complete("example_network.this", "create") + "not an event\n" + complete("example_record.www", "create"),
			output: `{"url":{"sensitive":false,"value":"https://example.com"},"token":{"sensitive":true,"value":"s3cret"},"ports":{"value":[80, 443]},"none":{"value":null},` +
				`"long":{"value":"` + strings.Repeat("é", code.MaxTerraformTextBytes) + `"}}`,
			wantState:     code.TerraformApplied,
			wantResources: []string{"example_network.this applied ", "example_record.www applied ", "example_disk.data applied "},
			wantOutputs: []string{"long=" + strings.Repeat("é", code.MaxTerraformTextBytes/2-2) + "…", "none=null", "ports=[80,443]", "token (sensitive)",
				"url=https://example.com"}},
		{name: "an apply that fails says which resource failed, with Terraform's error, and which it never reached", exit: "1",
			apply: complete("example_network.this", "create") + `{"@message":"failed","type":"apply_errored","hook":{"resource":{"addr":"example_record.www"}}}` +
				"\n" + quota + `{"type":"diagnostic","diagnostic":{"severity":"error","summary":"Later"}}`,
			wantState: code.TerraformFailed, wantErr: "/terraform apply exited 1: Quota exceeded",
			wantResources: []string{"example_network.this applied ", "example_record.www failed Quota exceeded: The zone holds 100 records.",
				"example_disk.data unreached "}},
		{name: "a replacement whose delete and create completed applied, though a later resource failed", exit: "1",
			apply: complete("example_disk.data", "delete") + complete("example_disk.data", "create") +
				`{"@message":"failed","type":"apply_errored","hook":{"resource":{"addr":"example_network.this"}}}` + "\n",
			wantState: code.TerraformFailed, wantErr: "/terraform apply exited 1",
			wantResources: []string{"example_network.this failed ", "example_record.www unreached ", "example_disk.data applied "}},
		{name: "a replacement the apply left between its actions failed", exit: "1", apply: complete("example_disk.data", "delete"),
			wantState: code.TerraformFailed, wantErr: "/terraform apply exited 1",
			wantResources: []string{"example_network.this unreached ", "example_record.www unreached ",
				"example_disk.data failed The apply stopped between its actions."}},
	}
}

// TestDriverSaysHowAnApplyEnded has a root's last report say how its plan's apply ended for each resource, a failed
// one with its plan's counts, and list the outputs of a root that applied, a sensitive one's value never.
func TestDriverSaysHowAnApplyEnded(t *testing.T) {
	t.Parallel()
	for _, tt := range applyCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := applyFixture(t, tt)
			run := f.run(delivery.TerraformDeliver, "default")
			run.Roots = run.Roots[:1]
			err := f.driver.Do(context.Background(), run)
			if (tt.wantErr == "") != (err == nil) || err != nil && !strings.HasSuffix(err.Error(), tt.wantErr) {
				t.Fatalf("Do() = %v, want it to end with %q", err, tt.wantErr)
			}
			last := f.reports[len(f.reports)-1]
			resources, outputs := reportLines(last)
			if last.State != tt.wantState || last.AddCount != 2 || !slices.Equal(resources, tt.wantResources) || !slices.Equal(outputs, tt.wantOutputs) {
				t.Errorf("reported %s, %d to add, %q and outputs %q, want %s, 2 to add, %q and %q", last.State, last.AddCount, resources, outputs,
					tt.wantState, tt.wantResources, tt.wantOutputs)
			}
		})
	}
}

// applyFixture is a fixture whose root network plans changes, and whose fake command prints what tt says for apply and
// output and exits from apply as it says.
func applyFixture(t *testing.T, tt applyCase) *fixture {
	t.Helper()
	exits := map[string]string{"plan.network": "2"}
	if tt.exit != "" {
		exits["apply.network"] = tt.exit
	}
	f := newFixture(t, exits)
	for name, content := range map[string]string{"apply.json": tt.apply, "output.json": cmp.Or(tt.output, "{}")} {
		if err := os.WriteFile(filepath.Join(f.fake, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// reportLines are a report's resources as address result error, and its outputs as name=value, a sensitive one as
// name (sensitive) followed by any value it wrongly holds.
func reportLines(report code.TerraformRootReport) (resources, outputs []string) {
	for _, r := range report.Resources {
		resources = append(resources, r.Address+" "+string(r.Result)+" "+r.Error)
	}
	for _, o := range report.Outputs {
		if o.Sensitive {
			outputs = append(outputs, o.Name+" (sensitive)"+o.Value)
		} else {
			outputs = append(outputs, o.Name+"="+o.Value)
		}
	}
	return resources, outputs
}

func TestSummarize(t *testing.T) {
	t.Parallel()
	got, err := terraform.Summarize([]byte(showJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := []code.TerraformResource{
		{Address: "example_network.this", Actions: []string{"create"}, Attributes: []string{"id", "name"}},
		{Address: "example_record.www", Actions: []string{"update"}, Attributes: []string{"token", "ttl"}},
		{Address: "example_disk.data", Actions: []string{"delete", "create"}, Attributes: []string{"size"}}}
	if got.AddCount != 2 || got.ChangeCount != 1 || got.DestroyCount != 1 || len(got.Resources) != len(want) {
		t.Fatalf("Summarize() = %+v, want 2 to add, 1 to change, 1 to destroy, of 3 resources", got)
	}
	for i, r := range got.Resources {
		if r.Address != want[i].Address || !slices.Equal(r.Actions, want[i].Actions) || !slices.Equal(r.Attributes, want[i].Attributes) {
			t.Errorf("resource %d = %+v, want %+v", i, r, want[i])
		}
	}
	if _, err := terraform.Summarize([]byte("not a plan")); err == nil {
		t.Error("Summarize() of what isn't JSON succeeded")
	}
}

func TestReporter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		statuses  []int
		wantErr   string
		wantPosts int32
	}{
		{name: "kept", statuses: []int{201}, wantPosts: 1},
		{name: "again once the server answers", statuses: []int{503, 201}, wantPosts: 2},
		{name: "refused", statuses: []int{409}, wantErr: "409 Conflict: Conflict: The delivery runs no such root.", wantPosts: 1},
		{name: "gives up", statuses: []int{500, 500, 500}, wantErr: "500", wantPosts: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := posts.Add(1)
				body, _ := io.ReadAll(r.Body)
				if r.Header.Get("Authorization") != "Bearer cbd_secret" || !strings.Contains(string(body), `"name":"network","state":"planned","addCount":1`) ||
					!strings.Contains(string(body), `"resources":[]`) {
					t.Errorf("posted %s as %q", body, r.Header.Get("Authorization"))
				}
				status := tt.statuses[min(int(n), len(tt.statuses))-1]
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(status)
				if status == http.StatusConflict {
					_, _ = io.WriteString(w, `{"title":"Conflict","detail":"The delivery runs no such root."}`)
				}
			}))
			defer server.Close()
			r := terraform.Reporter{URL: server.URL, Token: "cbd_secret", Client: server.Client(), Tries: 3, Wait: time.Millisecond}
			err := r.Report(context.Background(), code.TerraformRootReport{Name: "network", State: code.TerraformPlanned, AddCount: 1})
			if (tt.wantErr == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Report() = %v, want %q", err, tt.wantErr)
			}
			if got := posts.Load(); got != tt.wantPosts {
				t.Errorf("posted %d times, want %d", got, tt.wantPosts)
			}
		})
	}
}
