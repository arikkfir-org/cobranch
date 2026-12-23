package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"k8s.io/client-go/rest"

	"cobranch.dev/internal/adapters/charts"
	"cobranch.dev/internal/adapters/helmrelease"
	"cobranch.dev/internal/adapters/render"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/system/config"
)

// releaseUsage is what `cobranch release` takes: its input, as flags, since its pod runs it once.
const releaseUsage = "usage: cobranch release --target <target> --namespace <namespace> (--branch <branch> | --tag <tag>) --commit <sha> --root <name> [--revision <n> | --adopt] [--earlier-stopped-by <time>] [--repository <slug>] [--organization <slug>] [--dir <checkout>] [--dry-run]\n" +
	"       cobranch release --uninstall --root <name> --release <name> --release-namespace <namespace> --timeout <duration> [--dry-run]"

// errReleaseUsage is a command line `cobranch release` doesn't take.
var errReleaseUsage = errors.New(releaseUsage)

// How a report of a release that the REST server didn't take is sent again.
const (
	releaseReportTries = 5
	releaseReportWait  = 2 * time.Second
	releaseReportLimit = time.Minute
)

// runRelease installs or upgrades the release of one of a delivery's Helm roots, as the checkout's /cobranch.yaml
// declares it for the environment, or uninstalls one the environment no longer delivers, through the cluster route,
// and reports where the release stands to the REST API, with the delivery's token. A Helm root's pod runs it. It
// returns run's exit code: 2 on a command line it doesn't take.
func runRelease(ctx context.Context, lookup config.Lookup, args []string, stdout, stderr io.Writer) int {
	err := release(ctx, lookup, args, stdout)
	switch {
	case errors.Is(err, errReleaseUsage):
		_, _ = fmt.Fprintln(stderr, err) // stderr is gone; nothing to tell
		return 2
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "cobranch release: %v\n", err) // stderr is gone; nothing to tell
		return 1
	}
	return 0
}

// releaseFlags are `cobranch release`'s flags.
type releaseFlags struct {
	dir, target, namespace, root, branch, tag, commit, repository, organization string
	revision                                                                    int
	adopt, dryRun, uninstall                                                    bool
	release, releaseNamespace                                                   string
	timeout                                                                     time.Duration
	earlierStoppedBy                                                            time.Time
}

// parseReleaseFlags reads args, or errReleaseUsage.
func parseReleaseFlags(args []string) (releaseFlags, error) {
	var f releaseFlags
	set := flag.NewFlagSet("release", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&f.dir, "dir", ".", "the repository's checkout")
	set.StringVar(&f.target, "target", "", "the environment's target")
	set.StringVar(&f.namespace, "namespace", "", "the environment's namespace")
	set.StringVar(&f.root, "root", "", "the Helm root's name")
	set.StringVar(&f.branch, "branch", "", "the branch delivered")
	set.StringVar(&f.tag, "tag", "", "the tag delivered, by an environment that delivers tags and no branch")
	set.StringVar(&f.commit, "commit", "", "the commit delivered")
	set.StringVar(&f.repository, "repository", "", "the repository's slug")
	set.StringVar(&f.organization, "organization", "", "the organization's slug")
	set.IntVar(&f.revision, "revision", 0, "the release's revision the last delivery made")
	set.BoolVar(&f.adopt, "adopt", false, "whether the release's first install takes the objects that exist without it")
	set.BoolVar(&f.dryRun, "dry-run", false, "whether to only say what it would change")
	set.BoolVar(&f.uninstall, "uninstall", false, "whether to uninstall the release rather than install it")
	set.StringVar(&f.release, "release", "", "the release to uninstall")
	set.StringVar(&f.releaseNamespace, "release-namespace", "", "the namespace of the release to uninstall")
	set.DurationVar(&f.timeout, "timeout", 0, "how long Helm waits for what it uninstalls to be gone")
	set.Func("earlier-stopped-by", "when the release's earlier Helm roots could last have reached the cluster, in RFC 3339", func(value string) error {
		at, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return fmt.Errorf("reading %q as a time: %w", value, err)
		}
		f.earlierStoppedBy = at
		return nil
	})
	if err := set.Parse(args); err != nil || set.NArg() > 0 || f.root == "" || f.revision < 0 || (f.adopt && f.revision > 0) {
		return f, errReleaseUsage
	}
	if f.uninstall && (f.release == "" || f.releaseNamespace == "" || f.timeout <= 0) {
		return f, errReleaseUsage
	}
	if !f.uninstall && (f.target == "" || f.namespace == "" || (f.branch == "") == (f.tag == "") || f.commit == "") {
		return f, errReleaseUsage
	}
	return f, nil
}

// release does what args say to their release and reports it.
func release(ctx context.Context, lookup config.Lookup, args []string, stdout io.Writer) error {
	f, err := parseReleaseFlags(args)
	if err != nil {
		return err
	}
	cfg, err := config.LoadRelease(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	client := helmrelease.Client{Config: &rest.Config{Host: cfg.ClusterURL, BearerToken: cfg.Token}}
	var report code.ReleaseReport
	if f.uninstall {
		if report, err = client.Uninstall(ctx, helmrelease.Request{Name: f.release, Namespace: f.releaseNamespace, Timeout: f.timeout,
			DryRun: f.dryRun}); err != nil {
			err = fmt.Errorf("running Helm: %w", err)
		}
	} else {
		report, err = deliverRelease(ctx, f, client, charts.Source{Out: stdout})
	}
	if err != nil {
		return err
	}
	report.Root = f.root
	reporter := helmrelease.Reporter{URL: cfg.ReportURL, Token: cfg.Token, Client: &http.Client{Timeout: releaseReportLimit},
		Tries: releaseReportTries, Wait: releaseReportWait}
	if err := reporter.Report(ctx, report); err != nil {
		return fmt.Errorf("keeping what Helm did: %w", err)
	}
	if _, err := fmt.Fprintln(stdout, summary(f, report)); err != nil {
		return fmt.Errorf("writing what it did: %w", err)
	}
	return nil
}

// deliverRelease installs or upgrades the release of the Helm root f names, as the checkout declares it, with its
// chart fetched from source when it isn't the commit's.
func deliverRelease(ctx context.Context, f releaseFlags, client helmrelease.Client, source render.Fetcher) (code.ReleaseReport, error) {
	d, err := checkoutDelivery(f.dir)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	plan, err := planRelease(d.Roots, f)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("planning: %w", err)
	}
	root := plan.Roots[0]
	if root.Kind != delivery.Helm {
		return code.ReleaseReport{}, fmt.Errorf("planning: root %s is not a Helm root", f.root)
	}
	chrt, values, err := render.LoadChart(ctx, f.dir, root, plan.Variables, source)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("loading: %w", err)
	}
	req := helmrelease.Request{Name: root.Release, Namespace: root.ReleaseNamespace, CreateNamespace: root.CreateNamespace,
		Timeout: root.Timeout, Adopt: root.Adopt || f.adopt, Revision: f.revision, EarlierStoppedBy: f.earlierStoppedBy, DryRun: f.dryRun}
	report, err := client.Deliver(ctx, req, chrt, values)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("running Helm: %w", err)
	}
	return report, nil
}

// planRelease plans the one root f names of those its environment delivers. An environment names a root by its name,
// and one without a name, which a file that declares targets has, by its place in the file, as a target that isn't an
// environment names all its roots: a root named by its place is the one there either way, among the roots that don't
// name other targets first, and then among all.
func planRelease(roots []code.Root, f releaseFlags) (delivery.Plan, error) {
	target := code.Target{Name: f.target, Namespace: f.namespace, EveryRoot: true}
	c := delivery.Context{Branch: f.branch, Tag: f.tag, Commit: f.commit, Repository: f.repository, Organization: f.organization}
	if _, err := strconv.Atoi(f.root); err == nil {
		target.EveryRoot = false
		if plan, err := delivery.PlanRoot(roots, target, c, f.root); err == nil {
			return plan, nil
		}
		target.EveryRoot = true
	}
	plan, err := delivery.PlanRoot(roots, target, c, f.root)
	if err != nil {
		return delivery.Plan{}, fmt.Errorf("planning root %s: %w", f.root, err)
	}
	return plan, nil
}

// summary says what `cobranch release` did, for its pod's log.
func summary(f releaseFlags, report code.ReleaseReport) string {
	switch {
	case len(report.Changes) > 0:
		return fmt.Sprintf("Root %s's release %s.", f.root, report.Changes[0])
	case f.dryRun:
		return fmt.Sprintf("Root %s's release would not change.", f.root)
	case f.uninstall && report.Revision == 0:
		return fmt.Sprintf("Root %s's release %s was not installed.", f.root, f.release)
	case f.uninstall:
		return fmt.Sprintf("Uninstalled root %s's release %s, which was at revision %d.", f.root, f.release, report.Revision)
	}
	return fmt.Sprintf("Root %s's release is at revision %d, %s.", f.root, report.Revision, report.Status)
}
