// Command cobranch is Cobranch's one binary. Each workload is a subcommand of it, so every workload runs the same build
// at one version. It only coordinates startup and shutdown: the logic lives in internal/.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
)

const usage = "usage: cobranch version | migrate | auth-server | rest-server | graphql-server | admin-server | git-server | push-worker | mirror-worker | git-hook | controller | checkout | artifacts | artifacts-check | artifacts-restore | cloud | cloud-sign-in | maintenance | backup | agent | model-proxy | mcp-server | render | release | terraform | image | bucket | install"

// telemetryFlushTimeout bounds how long a workload waits, as it exits, for its last spans to be exported.
const telemetryFlushTimeout = 5 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.LookupEnv, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run runs the subcommand args name, configured by the variables lookup knows, until it ends or ctx does, and returns
// the process's exit code: 0 on success, 1 when the subcommand fails, 2 on a command line it does not know. Only render and
// release, one-off commands, and tunnel, which the mirror worker's SSH client runs, take arguments.
func run(ctx context.Context, lookup config.Lookup, args []string, stdout, stderr io.Writer) int {
	if code, ran := runWithArguments(ctx, lookup, args, stdout, stderr); ran {
		return code
	}
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, usage) // stderr is gone; nothing to tell
		return 2
	}
	var err error
	switch args[0] {
	case "version":
		// The version the binary was built as, so CI and operators can tell which build runs.
		_, _ = fmt.Fprintln(stdout, buildinfo.Version()) // stdout is gone; nothing to tell
		return 0
	case "migrate":
		err = runMigrate(ctx, lookup, stdout)
	case "auth-server":
		err = runAuthServer(ctx, lookup, stdout)
	case "maintenance":
		err = runMaintenance(ctx, lookup, stdout)
	case "backup":
		err = runBackup(ctx, lookup, stdout)
	case "git-server":
		err = runGitServer(ctx, lookup, stdout)
	case "push-worker":
		err = runPushWorker(ctx, lookup, stdout)
	case "mirror-worker":
		err = runMirrorWorker(ctx, lookup, stdout)
	case "controller":
		err = runController(ctx, lookup, stdout)
	case "checkout":
		err = runCheckout(ctx, lookup, stderr)
	case "artifacts", "artifacts-check", "artifacts-restore", "cloud", "cloud-sign-in":
		err = runPodCommands[args[0]](ctx, lookup, stdout)
	case "terraform":
		err = runTerraform(ctx, lookup, stdout, stderr)
	case "image":
		err = runImage(ctx, lookup, stdout)
	case "bucket":
		err = runBucket(ctx, lookup, stdout)
	case "install":
		err = runInstall(lookup, stdout)
	case "agent":
		err = runAgent(ctx, lookup, stdout)
	case "model-proxy":
		err = runModelProxy(ctx, lookup, stdout)
	case "mcp-server":
		err = runMCPServer(ctx, lookup, stdout)
	case "git-hook":
		// Git runs the hook with the client's push on stdin, and shows its stderr to the client.
		return runGitHook(ctx, lookup, os.Stdin, stderr)
	case restServer.workload:
		err = runServer(ctx, lookup, stdout, restServer)
	case graphqlServer.workload:
		err = runServer(ctx, lookup, stdout, graphqlServer)
	case adminServer.workload:
		err = runServer(ctx, lookup, stdout, adminServer)
	default:
		_, _ = fmt.Fprintln(stderr, usage) // stderr is gone; nothing to tell
		return 2
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cobranch %s: %v\n", args[0], err) // stderr is gone; nothing to tell
		return 1
	}
	return 0
}

// runWithArguments runs the subcommand args name when it is one of those that take arguments, render, release or
// tunnel, and answers its exit code; false for any other.
func runWithArguments(ctx context.Context, lookup config.Lookup, args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "render":
		return runRender(ctx, lookup, args[1:], stdout, stderr), true
	case "release":
		return runRelease(ctx, lookup, args[1:], stdout, stderr), true
	case "tunnel":
		return runTunnel(ctx, args[1:], os.Stdin, stdout, stderr), true
	}
	return 0, false
}

// flushTelemetry exports the spans still buffered, giving up after telemetryFlushTimeout even when ctx, which a
// shutdown ends, has ended. A failure is only logged: the workload's own outcome stands.
func flushTelemetry(ctx context.Context, flush func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telemetryFlushTimeout)
	defer cancel()
	if err := flush(ctx); err != nil {
		slog.WarnContext(ctx, "Exporting the last spans failed", "error", err)
	}
}
