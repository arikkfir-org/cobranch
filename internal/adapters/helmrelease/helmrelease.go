// Package helmrelease is a Helm root's Helm: it installs, upgrades and uninstalls the root's release with Helm's own
// library, as `helm upgrade --install` and `helm uninstall` do, in the environment's cluster, which a Helm root's pod
// reaches only through Cobranch's cluster route, as the environment's delivery identity
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md, "Helm releases"). It upgrades
// only when something differs: the chart, the values, the release's revision or status, or the cluster from the
// release's manifest. `cobranch release` uses it.
package helmrelease

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	releaseutil "helm.sh/helm/v4/pkg/release/v1/util"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/client-go/rest"

	"cobranch.dev/internal/adapters/cluster"
	"cobranch.dev/internal/services/code"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/helmrelease")

// MaxHistory is how many revisions of a release Helm keeps: older ones are deleted as it upgrades.
const MaxHistory = 10

// maxChangeLength is how long one change a dry run reports may be, and a chart's name or version: the REST API
// refuses longer ones.
const maxChangeLength = 1024

// fieldManager sets the field manager Helm applies as, Helm's own, which Helm reads from a variable of its package.
var fieldManager sync.Once

// Client is a Helm root's Helm, reaching the environment's cluster as Config says: in a Helm root's pod, the cluster
// route with the delivery's token, which the route takes in place of the environment's identity.
type Client struct {
	Config *rest.Config
}

// Request is the release a Helm root's pod delivers: its name and namespace, whether Helm creates the namespace as it
// installs it, how long Helm waits for it, whether its first install takes objects that exist without it, the revision
// a delivery last recorded of it, 0 when none did, by when every earlier Helm root of it could last have reached the
// cluster, zero when Cobranch can't tell, and whether it only says what it would do.
type Request struct {
	Name, Namespace  string
	CreateNamespace  bool
	Timeout          time.Duration
	Adopt            bool
	Revision         int
	EarlierStoppedBy time.Time
	DryRun           bool
}

// session is one Helm configuration for a request's release, and the cluster as Cobranch reads it, both through the
// route.
type session struct {
	helm    *action.Configuration
	cluster *cluster.Cluster
}

// open configures Helm and Cobranch's cluster for req's release: as Config says, with Helm's field manager, and the
// release's revisions kept as Secrets of its namespace, as Helm keeps them by default.
func (c Client) open(req Request) (session, error) {
	fieldManager.Do(func() { kube.ManagedFieldsManager = cluster.HelmFieldManager })
	helm := action.NewConfiguration()
	if err := helm.Init(&getter{cfg: c.Config, namespace: req.Namespace}, req.Namespace, "secret"); err != nil {
		return session{}, fmt.Errorf("configuring Helm for the cluster at %s: %w", c.Config.Host, err)
	}
	k, err := cluster.New(c.Config)
	if err != nil {
		return session{}, fmt.Errorf("reaching the cluster at %s: %w", c.Config.Host, err)
	}
	return session{helm: helm, cluster: k}, nil
}

// Deliver makes req's release hold chrt with values, as `helm upgrade --install` does, and reports where it stands:
// an install when the cluster holds no revision of it, an upgrade when something differs, and nothing when nothing
// does. A dry request runs Helm's server-side dry run of what it would do instead, and reports what that would change.
func (c Client) Deliver(ctx context.Context, req Request, chrt *chart.Chart, values map[string]any) (_ code.ReleaseReport, err error) {
	ctx, span := tracer.Start(ctx, "helmrelease.Client.Deliver", attributes(req)...)
	defer span.End()
	defer func() { record(span, err) }()
	s, err := c.open(req)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	report := code.ReleaseReport{ChartDigest: ChartDigest(chrt), ValuesDigest: ValuesDigest(values)}
	last, err := s.last(ctx, req)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	reasons, err := s.reasons(ctx, req, last, chrt, report)
	switch {
	case err != nil:
		return code.ReleaseReport{}, err
	case len(reasons) == 0:
		return s.current(ctx, req, last, last, report)
	case req.DryRun:
		return s.dryRun(ctx, req, last, reasons, chrt, values, report)
	}
	rel, err := s.upgrade(ctx, req, last, chrt, values, report)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	return s.current(ctx, req, last, rel, report)
}

// last is the newest revision of req's release the cluster holds, nil when it holds none. A revision left pending
// since before req's EarlierStoppedBy, or longer than req's timeout, is one whose Helm was stopped before it finished:
// by Cobranch, which ended its root, or by its pod's deadline. Unless req is dry, it is marked failed, once
// EarlierStoppedBy passed, as `helm` leaves it for a person to recover, so that the delivery goes on. Any other
// revision pending is another Helm at work, and fails the delivery.
func (s session) last(ctx context.Context, req Request) (*release.Release, error) {
	history, err := s.helm.Releases.History(req.Name)
	if errors.Is(err, driver.ErrReleaseNotFound) || (err == nil && len(history) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading release %s's revisions: %w", req.Name, err)
	}
	var last *release.Release
	for _, h := range history {
		if r, ok := h.(*release.Release); ok && (last == nil || r.Version > last.Version) {
			last = r
		}
	}
	if last == nil || !last.Info.Status.IsPending() {
		return last, nil
	}
	since := time.Since(last.Info.LastDeployed)
	stopped := !req.EarlierStoppedBy.IsZero() && !last.Info.LastDeployed.After(req.EarlierStoppedBy)
	switch {
	case !stopped && since < req.Timeout:
		return nil, fmt.Errorf("release %s's revision %d is %s since %s ago: another Helm is at work on it", req.Name, last.Version,
			last.Info.Status, since.Round(time.Second))
	case req.DryRun:
		return last, nil
	case stopped:
		if err := waitUntil(ctx, req.EarlierStoppedBy); err != nil {
			return nil, fmt.Errorf("waiting for release %s's earlier Helm to stop: %w", req.Name, err)
		}
	}
	last.SetStatus(rcommon.StatusFailed, "Cobranch: its Helm stopped before it finished")
	if err := s.helm.Releases.Update(last); err != nil {
		return nil, fmt.Errorf("marking release %s's stopped revision %d failed: %w", req.Name, last.Version, err)
	}
	return last, nil
}

// waitUntil returns once at is past, or ctx ended first.
func waitUntil(ctx context.Context, at time.Time) error {
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("waiting until %s: %w", at.Format(time.RFC3339), context.Cause(ctx))
	case <-timer.C:
		return nil
	}
}

// reasons lists why req's release needs an upgrade to chrt, nothing when it holds what report's digests say, at the
// revision a delivery last recorded, deployed, and the cluster holds its manifest as Helm applied it.
func (s session) reasons(ctx context.Context, req Request, last *release.Release, chrt *chart.Chart, report code.ReleaseReport) ([]string, error) {
	switch {
	case last == nil:
		return []string{"it isn't installed"}, nil
	case last.Info.Status == rcommon.StatusUninstalled:
		return []string{"it was uninstalled"}, nil
	}
	var reasons []string
	if last.Info.Status != rcommon.StatusDeployed {
		reasons = append(reasons, fmt.Sprintf("its revision %d is %s", last.Version, last.Info.Status))
	}
	if req.Revision != 0 && last.Version != req.Revision {
		reasons = append(reasons, fmt.Sprintf("its revision is %d, not %d, which the last delivery made", last.Version, req.Revision))
	}
	if last.Labels[cluster.ChartDigestLabel] != report.ChartDigest {
		reasons = append(reasons, chartChange(last, chrt))
	}
	if last.Labels[cluster.ValuesDigestLabel] != report.ValuesDigest {
		reasons = append(reasons, "its values changed")
	}
	if len(reasons) > 0 {
		return reasons, nil
	}
	differences, err := s.cluster.ReleaseDrift(ctx, req.Namespace, req.Name, last.Manifest)
	if err != nil {
		return nil, fmt.Errorf("comparing release %s with the cluster: %w", req.Name, err)
	}
	return differences, nil
}

// chartChange says how chrt differs from the chart last was made with: another chart, another version, or other files
// at the same version, as a chart of the commit edited in place has, or one its repository or registry served anew.
func chartChange(last *release.Release, chrt *chart.Chart) string {
	if last.Chart == nil || last.Chart.Metadata == nil || chrt.Metadata == nil {
		return "its chart changed"
	}
	was, now := last.Chart.Metadata, chrt.Metadata
	switch {
	case was.Name != now.Name:
		return fmt.Sprintf("its chart changed from %s %s to %s %s", was.Name, was.Version, now.Name, now.Version)
	case was.Version != now.Version:
		return fmt.Sprintf("its chart %s changed from version %s to %s", now.Name, was.Version, now.Version)
	}
	return fmt.Sprintf("its chart %s %s changed without a new version", now.Name, now.Version)
}

// upgrade installs req's release, or upgrades it from last, with chrt and values, as `helm upgrade --install` does:
// server-side applied as Helm's field manager, forcing conflicts, values the commit's alone, waiting up to req's
// timeout for what it applies to be ready, keeping MaxHistory revisions, and labelling the revision with report's
// digests. Until a delivery recorded the release, an adopting request takes objects that exist without it.
func (s session) upgrade(ctx context.Context, req Request, last *release.Release, chrt *chart.Chart, values map[string]any,
	report code.ReleaseReport) (*release.Release, error) {
	labels := map[string]string{cluster.ChartDigestLabel: report.ChartDigest, cluster.ValuesDigestLabel: report.ValuesDigest}
	adopt := req.Adopt && req.Revision == 0
	var (
		rel any
		err error
	)
	if last == nil || last.Info.Status == rcommon.StatusUninstalled {
		install := s.install(req, labels)
		install.Replace, install.TakeOwnership = last != nil, adopt
		rel, err = install.RunWithContext(ctx, chrt, values)
	} else {
		upgrade := s.newUpgrade(req, labels)
		upgrade.TakeOwnership = adopt
		rel, err = upgrade.RunWithContext(ctx, req.Name, chrt, values)
	}
	if err != nil {
		return nil, fmt.Errorf("installing release %s: %w", req.Name, err)
	}
	made, ok := rel.(*release.Release)
	if !ok {
		return nil, fmt.Errorf("installing release %s: Helm answered a %T", req.Name, rel)
	}
	return made, nil
}

// install is Helm's install of req's release.
func (s session) install(req Request, labels map[string]string) *action.Install {
	install := action.NewInstall(s.helm)
	install.ReleaseName, install.Namespace, install.CreateNamespace = req.Name, req.Namespace, req.CreateNamespace
	install.ServerSideApply, install.ForceConflicts = true, true
	install.WaitStrategy, install.Timeout, install.Labels = kube.StatusWatcherStrategy, req.Timeout, labels
	return install
}

// newUpgrade is Helm's upgrade of req's release.
func (s session) newUpgrade(req Request, labels map[string]string) *action.Upgrade {
	upgrade := action.NewUpgrade(s.helm)
	upgrade.Namespace, upgrade.ResetValues, upgrade.MaxHistory = req.Namespace, true, MaxHistory
	upgrade.ServerSideApply, upgrade.ForceConflicts = "true", true
	upgrade.WaitStrategy, upgrade.Timeout, upgrade.Labels = kube.StatusWatcherStrategy, req.Timeout, labels
	return upgrade
}

// dryRun runs Helm's server-side dry run of the install or upgrade reasons call for, and reports what it would
// change, with the revision the release is at. Helm's dry run renders the chart against the cluster and checks that
// the objects are the release's to take, but applies nothing, not even as a dry run.
func (s session) dryRun(ctx context.Context, req Request, last *release.Release, reasons []string, chrt *chart.Chart,
	values map[string]any, report code.ReleaseReport) (code.ReleaseReport, error) {
	labels := map[string]string{cluster.ChartDigestLabel: report.ChartDigest, cluster.ValuesDigestLabel: report.ValuesDigest}
	var err error
	if last == nil || last.Info.Status == rcommon.StatusUninstalled {
		install := s.install(req, labels)
		install.DryRunStrategy, install.TakeOwnership = action.DryRunServer, req.Adopt && req.Revision == 0
		var tried any
		tried, err = install.RunWithContext(ctx, chrt, values)
		if made, ok := tried.(*release.Release); ok {
			report = drafted(report, made)
		}
		report.Changes = []string{"would be installed, as " + reasons[0]}
	} else {
		upgrade := s.newUpgrade(req, labels)
		upgrade.DryRunStrategy = action.DryRunServer
		_, err = upgrade.RunWithContext(ctx, req.Name, chrt, values)
		report = described(report, last)
		report.Changes = changes("would be upgraded from revision "+strconv.Itoa(last.Version)+", as ", reasons)
	}
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("trying release %s: %w", req.Name, err)
	}
	return report, nil
}

// changes are reasons as a dry run reports them, the first after lead, each cut to what the REST API takes and at
// most code.MaxReleaseChanges of them.
func changes(lead string, reasons []string) []string {
	out := make([]string, 0, min(len(reasons), code.MaxReleaseChanges))
	for i, r := range reasons[:min(len(reasons), code.MaxReleaseChanges)] {
		if i == 0 {
			r = lead + r
		}
		out = append(out, cut(r, maxChangeLength))
	}
	return out
}

// described is report with rel's revision and status, the name and version of the chart it was made from, and the
// notes Helm rendered from that chart's NOTES.txt, each cut to what the REST API takes.
func described(report code.ReleaseReport, rel *release.Release) code.ReleaseReport {
	report.Revision = rel.Version
	if rel.Info != nil {
		report.Status = string(rel.Info.Status)
	}
	return drafted(report, rel)
}

// drafted is report with the name and version of the chart rel was made from and the notes Helm rendered from its
// NOTES.txt, each cut to what the REST API takes, and no revision: what a dry run of an install knows, as it makes
// none.
func drafted(report code.ReleaseReport, rel *release.Release) code.ReleaseReport {
	if rel.Info != nil {
		report.Notes = cut(rel.Info.Notes, code.MaxReleaseNotes)
	}
	if rel.Chart != nil && rel.Chart.Metadata != nil {
		report.Chart, report.ChartVersion = cut(rel.Chart.Metadata.Name, maxChangeLength), cut(rel.Chart.Metadata.Version, maxChangeLength)
	}
	return report
}

// cut is text at most limit bytes long: whole, or its start and "..." in place of the rest.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit-3], "") + "..."
}

// current reports rel, the revision req's release is at: its number, its status, its chart and notes, and the objects
// it holds, its manifest's and its chart's CRDs, which Helm installs once and leaves, each with what the revision did
// to it after before, the revision it was at, which is rel when Helm made none.
func (s session) current(ctx context.Context, req Request, before, rel *release.Release, report code.ReleaseReport) (code.ReleaseReport, error) {
	report = described(report, rel)
	if req.DryRun {
		return report, nil
	}
	var previous []string
	if before != nil && before.Info.Status != rcommon.StatusUninstalled {
		previous = manifests(before)
	}
	refs, err := s.cluster.ReleaseChanges(ctx, req.Namespace, previous, manifests(rel))
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("listing release %s's objects: %w", req.Name, err)
	}
	if len(refs) > code.MaxReleaseObjects {
		return code.ReleaseReport{}, fmt.Errorf("release %s holds %d objects, more than the %d Cobranch records", req.Name, len(refs), code.MaxReleaseObjects)
	}
	report.Objects = reported(refs)
	return report, nil
}

// manifests are the manifests of the objects rel holds: its own, and its chart's CRDs.
func manifests(rel *release.Release) []string {
	held := []string{rel.Manifest}
	if rel.Chart != nil {
		for _, crd := range rel.Chart.CRDObjects() {
			held = append(held, string(crd.File.Data))
		}
	}
	return held
}

// refs are the objects rel holds, as the cluster names them.
func (s session) refs(ctx context.Context, req Request, rel *release.Release) ([]cluster.Ref, error) {
	refs, err := s.cluster.ReleaseObjects(ctx, req.Namespace, manifests(rel)...)
	if err != nil {
		return nil, fmt.Errorf("listing release %s's objects: %w", req.Name, err)
	}
	if len(refs) > code.MaxReleaseObjects {
		return nil, fmt.Errorf("release %s holds %d objects, more than the %d Cobranch records", req.Name, len(refs), code.MaxReleaseObjects)
	}
	return refs, nil
}

// reported are refs as a report names them.
func reported(refs []cluster.Ref) []code.ReleaseObject {
	objects := make([]code.ReleaseObject, 0, len(refs))
	for _, r := range refs {
		objects = append(objects, code.ReleaseObject{Group: r.Group, Version: r.Version, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name, Action: r.Action})
	}
	return slices.Clip(objects)
}

// Uninstall uninstalls req's release, as `helm uninstall` does, keeping no history and waiting up to req's timeout
// for what it deletes to be gone, and reports the objects the release held, which the environment no longer holds,
// those Helm deleted pruned and those it left, as it leaves CRDs and what a resource policy keeps, with no action,
// but for those another release took, which Helm leaves to it. A release the cluster holds no revision of reports
// nothing. A dry request only says what it would delete.
func (c Client) Uninstall(ctx context.Context, req Request) (_ code.ReleaseReport, err error) {
	ctx, span := tracer.Start(ctx, "helmrelease.Client.Uninstall", attributes(req)...)
	defer span.End()
	defer func() { record(span, err) }()
	s, err := c.open(req)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	last, err := s.last(ctx, Request{Name: req.Name, Namespace: req.Namespace, DryRun: true})
	if err != nil || last == nil {
		return code.ReleaseReport{}, err
	}
	report := described(code.ReleaseReport{}, last)
	report.Notes = "" // they tell how to use what is installed, which this removes
	refs, err := s.refs(ctx, req, last)
	if err != nil {
		return code.ReleaseReport{}, err
	}
	if req.DryRun {
		report.Changes = []string{fmt.Sprintf("would be uninstalled, with what Helm owns of the %d objects it holds", len(refs))}
		return report, nil
	}
	taken, err := s.cluster.OtherReleasesObjects(ctx, req.Namespace, req.Name, refs)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("reading which of release %s's objects another release took: %w", req.Name, err)
	}
	deleted, err := deletedManifests(last.Manifest)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("reading which of release %s's objects Helm deletes: %w", req.Name, err)
	}
	gone, err := s.cluster.ReleaseObjects(ctx, req.Namespace, deleted...)
	if err != nil {
		return code.ReleaseReport{}, fmt.Errorf("listing the objects of release %s Helm deletes: %w", req.Name, err)
	}
	refs = slices.DeleteFunc(refs, func(r cluster.Ref) bool { return slices.Contains(taken, r) })
	for i := range refs {
		if slices.Contains(gone, refs[i]) {
			refs[i].Action = code.ActionPruned
		}
	}
	objects := reported(refs)
	uninstall := action.NewUninstall(s.helm)
	uninstall.IgnoreNotFound, uninstall.DeletionPropagation = true, "background"
	uninstall.WaitStrategy, uninstall.Timeout = kube.StatusWatcherStrategy, req.Timeout
	if _, err := uninstall.Run(req.Name); err != nil {
		return code.ReleaseReport{}, fmt.Errorf("uninstalling release %s: %w", req.Name, err)
	}
	report.Status, report.Objects = string(rcommon.StatusUninstalled), objects
	return report, nil
}

// deletedManifests are the manifests of the objects of a release's manifest that Helm's uninstall deletes: all but
// those a resource policy keeps, as Helm reads it.
func deletedManifests(manifest string) ([]string, error) {
	_, files, err := releaseutil.SortManifests(releaseutil.SplitManifests(manifest), nil, releaseutil.UninstallOrder)
	if err != nil {
		return nil, fmt.Errorf("reading the release's manifest: %w", err)
	}
	deleted := make([]string, 0, len(files))
	for _, f := range files {
		if f.Head.Metadata == nil || !strings.EqualFold(strings.TrimSpace(f.Head.Metadata.Annotations[kube.ResourcePolicyAnno]), kube.KeepPolicy) {
			deleted = append(deleted, f.Content)
		}
	}
	return deleted, nil
}

// attributes are a request's span attributes: the release it acts on.
func attributes(req Request) []trace.SpanStartOption {
	return []trace.SpanStartOption{trace.WithAttributes(attribute.String("cobranch.release.namespace", req.Namespace),
		attribute.String("cobranch.release.name", req.Name), attribute.Bool("cobranch.delivery.dry_run", req.DryRun))}
}

// record ends a span with err, when there is one.
func record(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.RecordError(err)
	}
}
