package deliverer

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// Release is a Helm release: its name and namespace, the root that delivers it, and, for one an environment holds,
// the revision a delivery last made or found deployed, Helm's status of it, the name and version of its chart and the
// notes Helm rendered from it, the digests of the chart and the merged values it was made with, and how long Helm
// waits for it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Helm releases").
// Source is the chart as the root names it, when it isn't the commit's.
type Release struct {
	Root                       string
	Name, Namespace            string
	Revision                   int
	Status                     string
	Chart, ChartVersion, Notes string
	ChartDigest, ValuesDigest  string
	Timeout                    time.Duration
	Source                     ChartSource
}

// ChartSource is a chart that isn't the commit's, as a Helm root names it: its name in the chart repository at
// Repository, or its oci:// address in a registry, and its version, exact or a range of versions; zero for a chart of
// the commit.
type ChartSource struct {
	Chart, Repository, Version string
}

// name is the chart's name: its own in a repository, and the last part of its address in a registry.
func (c ChartSource) name() string {
	return c.Chart[strings.LastIndex(c.Chart, "/")+1:]
}

// String names the release as Helm's commands do, its name in its namespace.
func (r Release) String() string { return r.Name + " in namespace " + r.Namespace }

// same reports whether r and other are one release: the same name in the same namespace.
func (r Release) same(other Release) bool {
	return r.Name == other.Name && r.Namespace == other.Namespace
}

// ReleaseReport is what a Helm root's pod reports of its release: the revision it is at, 0 when there is none, its
// status, the name and version of its chart and the notes Helm rendered from it, the digests of its chart and merged
// values, what a dry run would change, empty when nothing, and the objects its manifest holds, or for an uninstall
// those it let go, each it deleted pruned.
type ReleaseReport struct {
	Revision                   int
	Status                     string
	Chart, ChartVersion, Notes string
	ChartDigest, ValuesDigest  string
	Changes                    []string
	Objects                    []Object
}

// The variables of a Helm root's pod, which config.Release reads, beside the token and the checkout's.
const (
	envClusterURL       = "COBRANCH_CLUSTER_URL"
	envReleaseReportURL = "COBRANCH_RELEASE_REPORT_URL"
)

// noRoute is why a Helm root can't run: its pod reaches its cluster only through the cluster route.
const noRoute = "this installation serves no cluster route, through which a Helm root's pod reaches its cluster"

// helmArgs are `cobranch release`'s flags for one of d's Helm roots, and whether its pod checks the commit out:
// installing or upgrading the release the commit declares, or uninstalling one it dropped. The environment's
// namespace is prepared first, unless the delivery is dry, so that a release there finds it, as a Kubernetes root's
// apply would. It answers why it can't when the root should fail for it.
func (s *Service) helmArgs(ctx context.Context, d Delivery, root Root) ([]string, bool, string, error) {
	if s.settings.ClusterRouteURL == "" {
		return nil, false, noRoute, nil
	}
	env := d.environment()
	if root.Dropped {
		return uninstallArgs(root, d.DryRun), false, "", nil
	}
	if !d.DryRun {
		target, why, err := s.open(ctx, env)
		if err != nil || why != "" {
			return nil, false, why, err
		}
		if err := target.Prepare(ctx, env); err != nil {
			return nil, false, "preparing namespace " + env.Namespace + " failed: " + unrefused(err), nil
		}
	}
	args := slices.Concat([]string{"release", "--target", d.Target, "--namespace", d.Namespace}, d.refFlag(), []string{"--commit", d.SHA,
		"--repository", d.RepoSlug, "--organization", d.OrgSlug, "--root", root.Name})
	recorded, rendered, err := s.releaseHistory(ctx, env.ID, root)
	switch {
	case err != nil:
		return nil, false, "", err
	case recorded != nil:
		args = append(args, "--revision", strconv.Itoa(recorded.Revision))
	case rendered:
		// The root rendered its chart before it was a release: its first install takes what that render applied.
		args = append(args, "--adopt")
	}
	stoppedBy, err := s.earlierStoppedBy(ctx, env.ID, root)
	if err != nil {
		return nil, false, "", err
	}
	if !stoppedBy.IsZero() {
		args = append(args, "--earlier-stopped-by", stoppedBy.UTC().Format(time.RFC3339Nano))
	}
	if d.DryRun {
		args = append(args, "--dry-run")
	}
	return args, true, "", nil
}

// routeSlack is how long past the cluster route's cancelling a request it forwarded that request may still reach the
// API server.
const routeSlack = 5 * time.Second

// earlierStoppedBy is when every earlier Helm root of root's release in environment envID could last have reached
// the cluster: the route stops serving a root once it, or its delivery, ended, and cancels a request in flight then
// within ClusterRouteCutTimeout. A revision of the release left pending before then is one whose Helm Cobranch
// stopped, such as by superseding its delivery, and the root's pod takes the release on from it, as `helm` leaves it
// for a person to. Zero when an earlier root may still reach the cluster, or none ran.
func (s *Service) earlierStoppedBy(ctx context.Context, envID uuid.UUID, root Root) (time.Time, error) {
	closedAt, closed, err := s.store.ReleaseRoutesClosed(ctx, envID, root.Release, root.ID)
	switch {
	case err != nil:
		return time.Time{}, fmt.Errorf("finding when environment %s's release %s was last reached: %w", envID, root.Release, err)
	case !closed:
		return time.Time{}, nil
	}
	return closedAt.Add(s.settings.ClusterRouteCutTimeout + routeSlack), nil
}

// uninstallArgs are `cobranch release`'s flags that uninstall root's release, or only say what that would delete when
// dryRun.
func uninstallArgs(root Root, dryRun bool) []string {
	r := root.Release
	args := []string{"release", "--uninstall", "--root", root.Name, "--release", r.Name, "--release-namespace", r.Namespace,
		"--timeout", r.Timeout.String()}
	if dryRun {
		args = append(args, "--dry-run")
	}
	return args
}

// releaseHistory answers what environment envID holds of a Helm root's release: the release as a delivery recorded
// it, nil when none did, and whether the environment holds objects an earlier render of the root applied, which the
// release's first install takes over.
func (s *Service) releaseHistory(ctx context.Context, envID uuid.UUID, root Root) (*Release, bool, error) {
	releases, err := s.store.Releases(ctx, envID)
	if err != nil {
		return nil, false, fmt.Errorf("listing environment %s's releases: %w", envID, err)
	}
	if i := slices.IndexFunc(releases, root.Release.same); i >= 0 {
		return &releases[i], false, nil
	}
	objects, err := s.store.Objects(ctx, envID)
	if err != nil {
		return nil, false, fmt.Errorf("listing environment %s's objects: %w", envID, err)
	}
	// Before a root was a release, its objects were recorded under its name, under the one root of a target that
	// lists none, or, before roots applied apart, under none.
	rendered := slices.ContainsFunc(objects, func(o Object) bool { return o.Root == root.Name || o.Root == EveryRoot || o.Root == "" })
	return nil, rendered, nil
}

// helmEnv is what a Helm root's pod gets beside its token: where it reaches the cluster and where it reports.
func (s *Service) helmEnv(deliveryURL string) map[string]string {
	return map[string]string{envClusterURL: s.settings.ClusterRouteURL, envReleaseReportURL: deliveryURL + "/releases"}
}

// settleRelease moves on a Helm root whose pod succeeded, as its report says: a dry delivery's root succeeds with
// what it would change kept for the delivery's outcome; one that installed or upgraded hands the objects it took from
// earlier renders to its release, prunes what those renders applied that the release doesn't hold, and records the
// release and its objects; one that uninstalled a dropped release forgets it. A pod that ended without reporting
// fails its root.
func (s *Service) settleRelease(ctx context.Context, d Delivery, root *Root) error {
	switch {
	case root.Report == nil:
		return s.endRoot(ctx, d, root, RootFailed, because("its pod ended without reporting its release"), true)
	case d.DryRun:
		return s.endRoot(ctx, d, root, RootSucceeded, because(""), true)
	}
	// The logs are kept before the root ends. A delivery's page reads an ended root's logs from the archive.
	if _, err := s.keepLogs(ctx, Working{ID: root.ID, OrgID: d.OrgID, RepoID: d.RepoID}); err != nil {
		return err
	}
	if root.Dropped {
		if err := s.store.ForgetRelease(ctx, root.ID, d.environment(), root.Release, root.Report.Objects); err != nil {
			return fmt.Errorf("forgetting delivery %s's release %s: %w", d.ID, root.Release, err)
		}
		root.State, root.Reason = RootSucceeded, ""
	} else {
		why, err := s.recordRelease(ctx, d, root)
		switch {
		case err != nil:
			return err
		case why != "":
			// Its logs are kept already, and its pod is removed below.
			if err := s.endRoot(ctx, d, root, RootFailed, because(why), false); err != nil {
				return err
			}
		default:
			root.State, root.Reason = RootSucceeded, ""
		}
	}
	return wrapIf(s.pods.RemoveRender(ctx, d.OrgID, root.ID), "removing the pod of delivery "+d.ID.String()+"'s root "+root.Name)
}

// recordRelease records the release a Helm root's pod installed or upgraded, with the objects its manifest holds,
// once the objects an earlier render of the root applied are the release's alone: those it holds are no longer the
// environment's, and those it doesn't are pruned. A root whose release has a new name or namespace leaves what its
// earlier release holds to that release's dropped root, which uninstalls it after every other. It answers why it
// can't when the root should fail for it.
func (s *Service) recordRelease(ctx context.Context, d Delivery, root *Root) (string, error) {
	env := d.environment()
	held := make([]Object, 0, len(root.Report.Objects))
	for _, o := range root.Report.Objects {
		o.Root = root.Name
		held = append(held, o)
	}
	releases, err := s.store.Releases(ctx, env.ID)
	if err != nil {
		return "", fmt.Errorf("listing environment %s's releases: %w", env.ID, err)
	}
	recorded := slices.ContainsFunc(releases, root.Release.same)
	var left, pruned []Object
	if !slices.ContainsFunc(releases, func(r Release) bool { return r.Root == root.Name && !r.same(root.Release) }) {
		if left, err = s.leftBehind(ctx, env.ID, root.Name, held); err != nil {
			return "", err
		}
	}
	if !recorded || len(left) > 0 {
		target, why, err := s.open(ctx, env)
		if err != nil || why != "" {
			return why, err
		}
		if !recorded {
			if err := target.Disown(ctx, env, held); err != nil {
				return "", fmt.Errorf("handing environment %s's objects to release %s: %w", env.ID, root.Release, err)
			}
		}
		if pruned, err = target.Prune(ctx, env, left, held); err != nil {
			return "", fmt.Errorf("deleting what release %s no longer holds: %w", root.Release, err)
		}
	}
	r := root.Release
	r.Revision, r.Status, r.ChartDigest, r.ValuesDigest = root.Report.Revision, root.Report.Status, root.Report.ChartDigest, root.Report.ValuesDigest
	r.Chart, r.ChartVersion, r.Notes = root.Report.Chart, root.Report.ChartVersion, root.Report.Notes
	if err := s.store.RecordRelease(ctx, root.ID, env, r, held, left, prunedOf(left, pruned)); err != nil {
		return "", fmt.Errorf("recording delivery %s's release %s: %w", d.ID, root.Release, err)
	}
	return "", nil
}

// leftBehind are the objects environment envID holds under root name that held doesn't: what an earlier render of
// the root applied, or an earlier revision of its release held, that its release holds no longer.
func (s *Service) leftBehind(ctx context.Context, envID uuid.UUID, name string, held []Object) ([]Object, error) {
	objects, err := s.store.Objects(ctx, envID)
	if err != nil {
		return nil, fmt.Errorf("listing environment %s's objects: %w", envID, err)
	}
	kept := map[string]bool{}
	for _, o := range held {
		kept[o.key()] = true
	}
	var left []Object
	for _, o := range objects {
		if o.Root == name && !kept[o.key()] {
			left = append(left, o)
		}
	}
	return left, nil
}

// releaseObjects are the objects of inventory that releases hold: an apply keeps them, and never prunes them.
func releaseObjects(inventory []Object, releases []Release) ([]Object, []Object) {
	roots := map[string]bool{}
	for _, r := range releases {
		roots[r.Root] = true
	}
	var held, rest []Object
	for _, o := range inventory {
		if roots[o.Root] {
			held = append(held, o)
		} else {
			rest = append(rest, o)
		}
	}
	return held, rest
}

// releaseDrift lists how the cluster differs from the releases o's environment holds, each difference naming its
// release.
func releaseDrift(ctx context.Context, target Target, o Observation) ([]string, error) {
	var differences []string
	for _, r := range o.Releases {
		found, err := target.ReleaseDrift(ctx, r)
		if err != nil {
			return nil, fmt.Errorf("comparing release %s with the cluster: %w", r, err)
		}
		for _, f := range found {
			differences = append(differences, "release "+r.Name+": "+f)
		}
	}
	return differences, nil
}

// chartRead is what a look read of a chart: the newest version its range admits, or what failed.
type chartRead struct {
	newest string
	err    error
}

// readChart reads the newest version source's range admits, for a look. A read that fails is logged, for the look
// to read it again later.
func (s *Service) readChart(ctx context.Context, source ChartSource) chartRead {
	var read chartRead
	read.newest, read.err = s.charts.Newest(ctx, source)
	if read.err != nil {
		slog.WarnContext(ctx, "Reading the versions of a chart failed: a later look reads them again",
			"chart", source.Chart, "range", source.Version, "error", read.err)
	}
	return read
}

// newerCharts lists the releases o's environment holds whose root names its chart's version as a range that admits
// another version now than the one the release was made from, each difference naming its release. "Another", not
// "newer": the commit's range wins both ways, as it does for any release. Each chart and range is read once a look,
// its read kept in reads for the other environments that name it. A chart whose repository or registry fails to answer is no
// difference: it is logged and read again at a later look.
func (s *Service) newerCharts(ctx context.Context, o Observation, reads map[ChartSource]chartRead) []string {
	if s.charts == nil {
		return nil
	}
	var differences []string
	for _, r := range o.Releases {
		if r.Source.Chart == "" || !code.IsVersionRange(r.Source.Version) {
			continue
		}
		read, ok := reads[r.Source]
		if !ok {
			read = s.readChart(ctx, r.Source)
			reads[r.Source] = read
		}
		if read.err == nil && read.newest != r.ChartVersion {
			differences = append(differences, fmt.Sprintf("release %s: chart %s %s is the newest in its range, the release has %s",
				r.Name, r.Source.name(), read.newest, r.ChartVersion))
		}
	}
	return differences
}
