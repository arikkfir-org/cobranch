package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// The kinds of a delivery's root, by what runs it.
const (
	rootKindTerraform  = "terraform"
	rootKindKubernetes = "kubernetes"
	rootKindHelm       = "helm"
	rootKindImage      = "image"
	rootKindBucket     = "bucket"
)

// plannedRoot is a root a claim plans for its delivery: its name, whether Terraform runs it, whether it copies an
// image, the names of the roots it depends on, and for a Helm root its release and whether the commit dropped it, so
// that the delivery uninstalls it.
type plannedRoot struct {
	name      string
	terraform bool
	image     bool
	bucket    bool
	dependsOn []string
	release   *deliverer.Release
	dropped   bool
}

// Claim claims the queued delivery that waited longest, that no controller holds and whose environment isn't applying
// or deleting another, until leaseUntil, and plans its roots: those of a delivery of a commit, from the commit's
// /cobranch.yaml and what the default branch's has its target deliver, and those of a look at Terraform roots or
// published images (deliverer.Store).
func (s *DeliveryStore) Claim(ctx context.Context, leaseUntil time.Time) (deliverer.Delivery, bool, error) {
	var d deliverer.Delivery
	claimed := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "claiming a queued delivery", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.ClaimDelivery(ctx, leaseUntil)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claiming a queued delivery: %w", err)
		}
		d = claimedDelivery(row)
		claimed = true
		if err := settle(ctx, q, &d); err != nil {
			return err
		}
		var roots []plannedRoot
		switch {
		case d.Kind == code.DeliverCommit:
			if err = awaitJobs(ctx, q, &d); err != nil || d.Problem != "" || d.Awaits != "" {
				return err
			}
			if roots, err = planCommit(ctx, q, &d); err != nil || d.Problem != "" {
				return err
			}
		case d.Kind == code.Resync && looks(row):
			if roots, err = planLook(row, &d); err != nil {
				return err
			}
		default:
			d.Terraform, err = terraformOf(row.Terraform)
			return wrapIf(err, "reading delivery "+row.ID.String()+"'s Terraform roots")
		}
		return keepRoots(ctx, q, d, roots)
	})
	return d, claimed, err
}

// jobsWaitSeconds is how long a delivery whose commit's jobs haven't ended stays out of the queue before its next
// claim looks at them again.
const jobsWaitSeconds = 10

// awaitJobs holds claimed delivery d of a commit to its commit's jobs (deliverer.CommitJobs): it sets d's Problem
// when one failed or was cancelled, which fails it, and while one has yet to end it sets d's Awaits and puts the
// delivery back in the queue, saying what it waits for. A commit the environment already holds isn't held: a
// redelivery or found drift delivers what its jobs once let through. A commit whose push the push worker has yet to
// process waits for it: a branch's head moves when its push is recorded, its runs are queued when it is processed,
// and a redelivery in between would find no job to wait for.
func awaitJobs(ctx context.Context, q *queries.Queries, d *deliverer.Delivery) error {
	pushWaiting, err := q.CommitPushWaiting(ctx, d.RepoID, d.SHA)
	if err != nil {
		return fmt.Errorf("finding the unprocessed pushes of delivery %s's commit: %w", d.ID, err)
	}
	rows, err := q.CommitJobRuns(ctx, d.RepoID, d.SHA, d.EnvironmentID)
	if err != nil {
		return fmt.Errorf("listing the job runs of delivery %s's commit: %w", d.ID, err)
	}
	runs := make([]deliverer.JobRun, 0, len(rows))
	for _, r := range rows {
		runs = append(runs, deliverer.JobRun{Job: r.Name, State: jobs.State(r.State)})
	}
	if d.Awaits, d.Problem = deliverer.CommitJobs(runs); pushWaiting {
		d.Awaits, d.Problem = "waits for its commit's push to be processed", ""
	}
	if d.Awaits == "" {
		return nil
	}
	err = q.AwaitDeliveryJobs(ctx, jobsWaitSeconds, d.Awaits, d.ID)
	return wrapIf(err, "putting delivery "+d.ID.String()+" back to wait for its commit's jobs")
}

// claimedDelivery is the domain's view of a delivery ClaimDelivery, or HoldDeliveryRoots, answered, but what it runs
// of Terraform.
func claimedDelivery(row queries.ClaimDeliveryRow) deliverer.Delivery {
	return deliverer.Delivery{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, EnvironmentID: row.EnvironmentID, TargetID: row.TargetID,
		Number: row.Number, Kind: code.DeliveryKind(row.Kind), Target: row.TargetName, Branch: derefString(row.Branch), Tag: derefString(row.Tag), SHA: row.Sha, OrgSlug: row.OrgSlug,
		RepoSlug: row.RepoSlug, Cluster: row.ClusterSecretID, Namespace: row.Namespace, ServiceAccount: row.ServiceAccount, DryRun: row.DryRun,
		StartFailedAt: row.StartFailedAt, StartAttemptCount: int(row.StartAttemptCount)}
}

// settleDryRun marks claimed delivery d of a commit, or its resync, dry when the default branch's /cobranch.yaml has
// its environment in dry mode by now: it then observes the environment's roots and applies nothing, until it ends.
// The environment keeps whether its newest delivery of a commit is dry, from before that delivery changes anything.
func settleDryRun(ctx context.Context, q *queries.Queries, d *deliverer.Delivery) error {
	if d.Kind == code.Teardown || d.DryRun {
		return nil
	}
	main, err := mainSettings(ctx, q, d.RepoID)
	if err != nil {
		return err
	}
	target, _ := delivery.Target(main.Delivery, d.Target) // a target that is gone is no environment in dry mode
	if d.Kind == code.DeliverCommit {
		if err := q.SetEnvironmentDryRun(ctx, target.DryRun, d.EnvironmentID); err != nil {
			return fmt.Errorf("recording whether environment %s is in dry mode: %w", d.EnvironmentID, err)
		}
	}
	if !target.DryRun {
		return nil
	}
	d.DryRun = true
	return wrapIf(q.SetDeliveryDryRun(ctx, d.ID), "marking delivery "+d.ID.String()+" dry")
}

// settle marks claimed delivery d with what the default branch's /cobranch.yaml says of its target by now: whether it
// is dry, and whether it left its cluster.
func settle(ctx context.Context, q *queries.Queries, d *deliverer.Delivery) error {
	if err := settleDryRun(ctx, q, d); err != nil {
		return err
	}
	return settleCluster(ctx, q, d)
}

// settleCluster marks claimed delivery d of a commit when the default branch's /cobranch.yaml names no cluster secret
// for its target by now while its environment still delivers through one: the controller then moves the environment
// to its own cluster, for a repository its operator listed.
func settleCluster(ctx context.Context, q *queries.Queries, d *deliverer.Delivery) error {
	if d.Kind != code.DeliverCommit || d.Cluster == nil {
		return nil
	}
	main, err := mainSettings(ctx, q, d.RepoID)
	if err != nil {
		return err
	}
	target, err := delivery.Target(main.Delivery, d.Target)
	// A target that is gone names nothing, and its environment stays where it is.
	d.TargetNamesNoCluster = err == nil && target.ClusterSecretID == nil
	return nil
}

// planCommit plans the roots of a claimed delivery of a commit, d, and keeps what it runs of Terraform on d and on
// its row; the environment takes that once a root begins to apply, or the delivery succeeds. A target that isn't an
// environment, or that the default branch no longer declares, has one root: every root the commit declares for it,
// rendered together as the commit's file orders them. An environment has every root the commit declares, each
// depending on the roots the file says it does. It sets d's Problem when the commit can't be planned for the target,
// as its file doesn't parse or its roots don't plan, or when the branch no longer holds the commit: a push fails such
// a commit as it queues it, and a member's redelivery reaches here with it.
func planCommit(ctx context.Context, q *queries.Queries, d *deliverer.Delivery) ([]plannedRoot, error) {
	main, err := mainSettings(ctx, q, d.RepoID)
	if err != nil {
		return nil, err
	}
	target, err := delivery.Target(main.Delivery, d.Target)
	if (err != nil || !target.EveryRoot) && d.Namespace == "" {
		return nil, nil
	}
	if err != nil {
		// A target that is gone delivers what the commit declares for it, rendered together, until its teardown.
		return []plannedRoot{{name: deliverer.EveryRoot}}, nil
	}
	plan, ok, err := planTip(ctx, q, d, target)
	if err != nil || !ok {
		return nil, err
	}
	var roots []plannedRoot
	if target.EveryRoot {
		roots = environmentRoots(plan)
	} else {
		roots = targetRoots(plan)
	}
	dropped, err := droppedReleases(ctx, q, d.EnvironmentID, roots)
	if err != nil {
		return nil, err
	}
	roots = inDependencyOrder(append(roots, dropped...))
	if len(plan.Terraform) > 0 {
		// The Terraform roots are kept in the order they run, which is the order their reports are listed in.
		place := func(name string) int {
			return slices.IndexFunc(roots, func(r plannedRoot) bool { return r.name == name })
		}
		slices.SortStableFunc(plan.Terraform, func(a, b delivery.TerraformRoot) int { return place(a.Name) - place(b.Name) })
		if err := keepTerraform(ctx, q, d, target, plan); err != nil {
			return nil, err
		}
	}
	if len(plan.Images) > 0 {
		if err := keepImages(ctx, q, d, plan); err != nil {
			return nil, err
		}
	}
	if len(plan.Buckets) > 0 {
		d.Buckets = &deliverer.Buckets{Commit: d.SHA, Roots: plan.Buckets}
		if err := keepBuckets(ctx, q, d.ID, *d.Buckets); err != nil {
			return nil, err
		}
	}
	return roots, nil
}

// planTip plans claimed delivery d of a commit for target from its branch's tip, or from the commit of the tag its
// environment was last given, which must be d's commit, and answers false, with d's Problem set, when the branch or
// the environment no longer holds the commit or its file or roots don't plan.
func planTip(ctx context.Context, q *queries.Queries, d *deliverer.Delivery, target code.Target) (delivery.Plan, bool, error) {
	tip, err := headOf(ctx, q, d.RepoID, d.EnvironmentID, d.Branch)
	switch {
	case err != nil:
		return delivery.Plan{}, false, err
	case tip.head != d.SHA && d.Branch == "":
		d.Problem = "the environment was given another tag's commit since"
		return delivery.Plan{}, false, nil
	case tip.head != d.SHA:
		d.Problem = "branch " + d.Branch + " no longer holds this commit"
		return delivery.Plan{}, false, nil
	case tip.settingsProblem != "":
		d.Problem = "/cobranch.yaml: " + tip.settingsProblem
		return delivery.Plan{}, false, nil
	}
	plan, err := delivery.PlanFor(tip.roots, target, delivery.Context{Branch: d.Branch, Tag: d.Tag, Commit: d.SHA, Repository: d.RepoSlug, Organization: d.OrgSlug})
	if err != nil {
		d.Problem = err.Error()
		return delivery.Plan{}, false, nil
	}
	return plan, true, nil
}

// environmentRoots are the roots of an environment's plan: every root the commit declares, each depending on the
// roots the file says it does.
func environmentRoots(plan delivery.Plan) []plannedRoot {
	roots := make([]plannedRoot, 0, len(plan.Terraform)+len(plan.Images)+len(plan.Buckets)+len(plan.Roots))
	for _, r := range plan.Terraform {
		roots = append(roots, plannedRoot{name: r.Name, terraform: true, dependsOn: r.DependsOn})
	}
	for _, r := range plan.Images {
		roots = append(roots, plannedRoot{name: r.Name, image: true, dependsOn: r.DependsOn})
	}
	for _, r := range plan.Buckets {
		roots = append(roots, plannedRoot{name: r.Name, bucket: true, dependsOn: r.DependsOn})
	}
	for _, r := range plan.Roots {
		roots = append(roots, plannedRoot{name: r.Name, dependsOn: r.DependsOn, release: releaseOf(r)})
	}
	return roots
}

// targetRoots are the roots of the plan of a target that isn't an environment: each Helm root, named by its place in
// the file, a root of its own after the Helm roots before it, and the rest rendered together as one root after them
// all, as they were before charts were releases.
func targetRoots(plan delivery.Plan) []plannedRoot {
	var roots []plannedRoot
	var helm []string
	for _, r := range plan.Roots {
		if r.Kind == delivery.Helm {
			roots = append(roots, plannedRoot{name: r.Name, dependsOn: slices.Clone(helm), release: releaseOf(r)})
			helm = append(helm, r.Name)
		}
	}
	if len(roots) == len(plan.Roots) && len(roots) > 0 {
		return roots
	}
	return append(roots, plannedRoot{name: deliverer.EveryRoot, dependsOn: helm})
}

// releaseOf is the release a planned Helm root delivers, with its chart as the root names it, nil for a root of another
// kind.
func releaseOf(r delivery.PlannedRoot) *deliverer.Release {
	if r.Kind != delivery.Helm {
		return nil
	}
	return &deliverer.Release{Root: r.Name, Name: r.Release, Namespace: r.ReleaseNamespace, Timeout: r.Timeout,
		Source: deliverer.ChartSource{Chart: r.Chart, Repository: r.Repository, Version: r.Version}}
}

// droppedReleases plans the uninstall of each Helm release environment environmentID holds that no root of roots
// delivers any more: a root named as the root that delivered it, or with " (dropped)" after the name when one of
// roots has it, depending on every root of roots, so that it runs after them.
func droppedReleases(ctx context.Context, q *queries.Queries, environmentID uuid.UUID, roots []plannedRoot) ([]plannedRoot, error) {
	releases, err := releasesOf(ctx, q, environmentID)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(roots))
	for _, r := range roots {
		names = append(names, r.name)
	}
	var dropped []plannedRoot
	for _, r := range releases {
		if slices.ContainsFunc(roots, func(p plannedRoot) bool {
			return p.release != nil && p.release.Name == r.Name && p.release.Namespace == r.Namespace
		}) {
			continue
		}
		name := r.Root
		for slices.Contains(names, name) || slices.ContainsFunc(dropped, func(p plannedRoot) bool { return p.name == name }) {
			name += " (dropped)"
		}
		r.Root = name
		dropped = append(dropped, plannedRoot{name: name, dependsOn: names, release: &r, dropped: true})
	}
	return dropped, nil
}

// inDependencyOrder is roots with each after the roots it depends on, and otherwise in the order they came, so
// that a delivery's render, its roots' renders joined, reads in the order they applied. Roots that depend on each
// other in a circle, which no file that parses declares, keep their order, last.
func inDependencyOrder(roots []plannedRoot) []plannedRoot {
	return deliverer.InDependencyOrder(roots, func(r plannedRoot) string { return r.name }, func(r plannedRoot) []string { return r.dependsOn })
}

// planTeardown plans the roots of teardown t, which holds its environment's inventory and Terraform roots, in the
// order it takes them apart, and records them as a claim does a delivery's: a Kubernetes root depends on what the
// newest delivery of a commit to the environment planned it to.
func planTeardown(ctx context.Context, q *queries.Queries, t deliverer.Teardown) error {
	rows, err := q.KubernetesRootDependencies(ctx, t.Environment.ID)
	if err != nil {
		return fmt.Errorf("reading what environment %s's Kubernetes roots depend on: %w", t.Environment.ID, err)
	}
	dependsOn := map[string][]string{}
	for _, r := range rows {
		dependsOn[r.Name] = r.DependsOn
	}
	var roots []plannedRoot
	for _, r := range deliverer.TeardownRoots(t.Inventory, t.Terraform, t.Releases, t.Environment.Namespace, dependsOn) {
		p := plannedRoot{name: r.Name, terraform: r.Terraform}
		if r.Helm {
			p.release = &r.Release
		}
		roots = append(roots, p)
	}
	return keepRoots(ctx, q, deliverer.Delivery{ID: t.ID, OrgID: t.OrgID}, roots)
}

// rootsOf lists a delivery's roots, in the order it planned them.
func rootsOf(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID) ([]deliverer.Root, error) {
	rows, err := q.DeliveryRoots(ctx, deliveryID)
	if err != nil {
		return nil, fmt.Errorf("listing delivery %s's roots: %w", deliveryID, err)
	}
	roots := make([]deliverer.Root, 0, len(rows))
	for _, r := range rows {
		root := deliverer.Root{ID: r.ID, Name: r.Name, Terraform: r.Kind == rootKindTerraform, Image: r.Kind == rootKindImage, Bucket: r.Kind == rootKindBucket,
			DependsOn: r.DependsOn,
			State:     deliverer.RootState(r.State), Reason: r.Reason, Rendered: r.Rendered, StartedAt: r.StartedAt,
			StartFailedAt: r.StartFailedAt, StartAttemptCount: int(r.StartAttemptCount), StartRetryAt: r.StartRetryAt}
		if root.State == deliverer.RootRunning {
			root.PodWait = startProblem(r.Reason, r.StartFailedAt, 0, r.StartRetryAt, r.StartStalledAt)
		}
		if r.Kind == rootKindHelm {
			root.Helm, root.Dropped = true, r.Dropped
			root.Release = deliverer.Release{Root: r.Name, Name: derefString(r.ReleaseName), Namespace: derefString(r.ReleaseNamespace),
				Source: deliverer.ChartSource{Chart: r.SourceChart, Repository: r.SourceRepository, Version: r.SourceVersion}}
			if r.TimeoutSeconds != nil {
				root.Release.Timeout = time.Duration(*r.TimeoutSeconds) * time.Second
			}
			if root.Report, err = reportOf(r.Report); err != nil {
				return nil, fmt.Errorf("reading delivery %s's root %s: %w", deliveryID, r.Name, err)
			}
		}
		roots = append(roots, root)
	}
	return roots, nil
}

// keepTerraform keeps what delivery d runs of Terraform for target, as plan has it, on d and on its row.
func keepTerraform(ctx context.Context, q *queries.Queries, d *deliverer.Delivery, target code.Target, plan delivery.Plan) error {
	command := target.Terraform.Command
	if command == "" {
		command = code.DefaultTerraformCommand
	}
	d.Terraform = &deliverer.Terraform{Image: target.Terraform.Image, Command: command, Workspace: plan.Workspace, Commit: d.SHA, Roots: plan.Terraform}
	encoded, err := json.Marshal(d.Terraform)
	if err != nil {
		return fmt.Errorf("writing delivery %s's Terraform roots: %w", d.ID, err)
	}
	return wrapIf(q.SetDeliveryTerraform(ctx, encoded, d.ID), "keeping delivery "+d.ID.String()+"'s Terraform roots")
}

// keepImages keeps the image roots delivery d copies, as plan has them, on d and on its row.
func keepImages(ctx context.Context, q *queries.Queries, d *deliverer.Delivery, plan delivery.Plan) error {
	d.Images = &deliverer.Images{Commit: d.SHA, Roots: plan.Images}
	encoded, err := json.Marshal(d.Images)
	if err != nil {
		return fmt.Errorf("writing delivery %s's image roots: %w", d.ID, err)
	}
	return wrapIf(q.SetDeliveryImages(ctx, encoded, d.ID), "keeping delivery "+d.ID.String()+"'s image roots")
}

// imagesOf reads the image roots a delivery keeps: nil without any.
func imagesOf(encoded []byte) (*deliverer.Images, error) {
	if encoded == nil {
		return nil, nil
	}
	var images deliverer.Images
	if err := json.Unmarshal(encoded, &images); err != nil {
		return nil, fmt.Errorf("decoding image roots: %w", err)
	}
	return &images, nil
}

// looks reports whether the resync claimed as row is a look, at Terraform roots or at published images or files,
// where any other applies a render again.
func looks(row queries.ClaimDeliveryRow) bool {
	return row.Terraform != nil || row.Images != nil || row.Buckets != nil
}

// planLook reads what the look d, claimed as row, looks at, its Terraform roots, its image roots and its bucket
// roots, into d, and plans its roots.
func planLook(row queries.ClaimDeliveryRow, d *deliverer.Delivery) ([]plannedRoot, error) {
	var err error
	if d.Terraform, err = terraformOf(row.Terraform); err != nil {
		return nil, fmt.Errorf("reading delivery %s's Terraform roots: %w", row.ID, err)
	}
	if d.Images, err = imagesOf(row.Images); err != nil {
		return nil, fmt.Errorf("reading delivery %s's image roots: %w", row.ID, err)
	}
	if d.Buckets, err = bucketsOf(row.Buckets); err != nil {
		return nil, fmt.Errorf("reading delivery %s's bucket roots: %w", row.ID, err)
	}
	return lookRoots(d.Terraform, d.Images, d.Buckets), nil
}

// lookRoots plans the roots of a look at t's Terraform roots, at images' image roots and at buckets' bucket roots,
// any nil for a look without them: each depends on those of the look's roots it names, and on no other root, which a look doesn't run.
func lookRoots(t *deliverer.Terraform, images *deliverer.Images, buckets *deliverer.Buckets) []plannedRoot {
	var roots []plannedRoot
	if t != nil {
		for _, r := range t.Roots {
			roots = append(roots, plannedRoot{name: r.Name, terraform: true, dependsOn: slices.Clone(r.DependsOn)})
		}
	}
	if images != nil {
		for _, r := range images.Roots {
			roots = append(roots, plannedRoot{name: r.Name, image: true, dependsOn: slices.Clone(r.DependsOn)})
		}
	}
	if buckets != nil {
		for _, r := range buckets.Roots {
			roots = append(roots, plannedRoot{name: r.Name, bucket: true, dependsOn: slices.Clone(r.DependsOn)})
		}
	}
	names := make([]string, 0, len(roots))
	for _, r := range roots {
		names = append(names, r.name)
	}
	for i := range roots {
		roots[i].dependsOn = slices.DeleteFunc(roots[i].dependsOn, func(name string) bool { return !slices.Contains(names, name) })
	}
	return inDependencyOrder(roots)
}

// lookBuckets is what a look at environment env's published files publishes again, encoded as a delivery keeps it:
// the bucket roots the delivery of a commit that last published them planned, each with the run that delivery took
// its artifact from. Nil when the environment holds none, or that delivery took no artifact.
func lookBuckets(ctx context.Context, q *queries.Queries, env queries.Environment) ([]byte, error) {
	if env.BucketsDeliveryID == nil {
		return nil, nil
	}
	encoded, err := q.EnvironmentBuckets(ctx, *env.BucketsDeliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's bucket roots: %w", env.ID, err)
	}
	buckets, err := bucketsOf(encoded)
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's bucket roots: %w", env.ID, err)
	}
	buckets.Roots = slices.DeleteFunc(buckets.Roots, func(r delivery.BucketRoot) bool { return r.Artifact == nil || r.Artifact.RunNumber == 0 })
	if len(buckets.Roots) == 0 {
		return nil, nil
	}
	out, err := json.Marshal(buckets)
	return out, wrapIf(err, "encoding environment "+env.ID.String()+"'s bucket roots")
}

// lookImages is what a look at environment env's published images copies, encoded as a delivery keeps it: the image
// roots the delivery of a commit that last published them planned, each held to the digest that delivery's pods
// recorded for it. Nil when the environment holds none, or that delivery recorded no digest.
func lookImages(ctx context.Context, q *queries.Queries, env queries.Environment) ([]byte, error) {
	if env.ImagesDeliveryID == nil {
		return nil, nil
	}
	encoded, err := q.EnvironmentImages(ctx, *env.ImagesDeliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's image roots: %w", env.ID, err)
	}
	images, err := imagesOf(encoded)
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's image roots: %w", env.ID, err)
	}
	rows, err := q.RecordedImageDigests(ctx, *env.ImagesDeliveryID)
	if err != nil {
		return nil, fmt.Errorf("reading the digests environment %s's images were published at: %w", env.ID, err)
	}
	digests := make(map[string]string, len(rows))
	for _, r := range rows {
		digests[r.Name] = r.SourceDigest
	}
	recorded := deliverer.Images{Commit: images.Commit}
	for _, root := range images.Roots {
		if digest, ok := digests[root.Name]; ok {
			recorded.Roots = append(recorded.Roots, delivery.Recorded(root, digest))
		}
	}
	if len(recorded.Roots) == 0 {
		return nil, nil
	}
	encoded, err = json.Marshal(recorded)
	return encoded, wrapIf(err, "writing environment "+env.ID.String()+"'s image roots")
}

// keepRoots records the roots a claim planned for d, in order, in place of those an earlier claim of it planned.
func keepRoots(ctx context.Context, q *queries.Queries, d deliverer.Delivery, roots []plannedRoot) error {
	if err := q.DeleteDeliveryRoots(ctx, d.ID); err != nil {
		return fmt.Errorf("forgetting delivery %s's roots: %w", d.ID, err)
	}
	for position, r := range roots {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("making an ID: %w", err)
		}
		dependsOn := r.dependsOn
		if dependsOn == nil {
			dependsOn = []string{}
		}
		p := queries.InsertDeliveryRootParams{ID: id, DeliveryID: d.ID, OrgID: d.OrgID, Name: r.name, Kind: rootKindKubernetes,
			Position: int32(position), DependsOn: dependsOn, Dropped: r.dropped} //nolint:gosec // a file declares far fewer roots than an int32 counts
		switch {
		case r.terraform:
			p.Kind = rootKindTerraform
		case r.image:
			p.Kind = rootKindImage
		case r.bucket:
			p.Kind = rootKindBucket
		case r.release != nil:
			timeout := seconds(r.release.Timeout)
			p.Kind, p.ReleaseName, p.ReleaseNamespace, p.TimeoutSeconds = rootKindHelm, &r.release.Name, &r.release.Namespace, &timeout
			p.SourceChart, p.SourceRepository, p.SourceVersion = r.release.Source.Chart, r.release.Source.Repository, r.release.Source.Version
		}
		if err := q.InsertDeliveryRoot(ctx, p); err != nil {
			return fmt.Errorf("keeping delivery %s's root %s: %w", d.ID, r.name, err)
		}
	}
	return wrapIf(q.PlanDeliveryRoots(ctx, d.ID), "recording that delivery "+d.ID.String()+"'s roots are planned")
}

// HoldRoots holds a rendering delivery whose roots are planned until leaseUntil, once no controller holds it, and
// answers it with its roots (deliverer.Store).
func (s *DeliveryStore) HoldRoots(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Held, bool, error) {
	var held deliverer.Held
	ok := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "holding the delivery's roots", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.HoldDeliveryRoots(ctx, leaseUntil, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("holding delivery %s's roots: %w", deliveryID, err)
		}
		held.Delivery = claimedDelivery(queries.ClaimDeliveryRow(row))
		if held.Delivery.Terraform, err = terraformOf(row.Terraform); err != nil {
			return fmt.Errorf("reading delivery %s's Terraform roots: %w", deliveryID, err)
		}
		if held.Delivery.Images, err = imagesOf(row.Images); err != nil {
			return fmt.Errorf("reading delivery %s's image roots: %w", deliveryID, err)
		}
		if held.Delivery.Buckets, err = bucketsOf(row.Buckets); err != nil {
			return fmt.Errorf("reading delivery %s's bucket roots: %w", deliveryID, err)
		}
		if held.Roots, err = rootsOf(ctx, q, deliveryID); err != nil {
			return err
		}
		ok = true
		return nil
	})
	return held, ok, err
}

// ReleaseRoots lets go of a delivery HoldRoots held until heldUntil, if it still renders and no other controller holds
// it since (deliverer.Store).
func (s *DeliveryStore) ReleaseRoots(ctx context.Context, deliveryID uuid.UUID, heldUntil time.Time) error {
	return wrapIf(s.db.Everywhere(controllerQueues).ReleaseDeliveryRoots(ctx, deliveryID, heldUntil), "letting go of delivery "+deliveryID.String()+"'s roots")
}

// KeepLease holds a delivery a controller holds until heldUntil, to run its roots or apply it, until leaseUntil instead
// (deliverer.Store).
func (s *DeliveryStore) KeepLease(ctx context.Context, deliveryID uuid.UUID, heldUntil, leaseUntil time.Time) (bool, error) {
	kept, err := s.db.Everywhere(controllerQueues).KeepDeliveryLease(ctx, leaseUntil, deliveryID, heldUntil)
	if err != nil {
		return false, fmt.Errorf("keeping delivery %s's lease: %w", deliveryID, err)
	}
	return kept == 1, nil
}

// StartRoot marks a waiting root of a delivery that renders, or a teardown that deletes, running (deliverer.Store).
func (s *DeliveryStore) StartRoot(ctx context.Context, rootID uuid.UUID) (bool, error) {
	started, err := s.db.Everywhere(controllerQueues).StartDeliveryRoot(ctx, rootID)
	if err != nil {
		return false, fmt.Errorf("marking root %s running: %w", rootID, err)
	}
	return started == 1, nil
}

// UnstartRoot puts a root StartRoot marked running back to waiting (deliverer.Store).
func (s *DeliveryStore) UnstartRoot(ctx context.Context, rootID uuid.UUID) error {
	return wrapIf(s.db.Everywhere(controllerQueues).UnstartDeliveryRoot(ctx, rootID), "putting root "+rootID.String()+" back to waiting")
}

// FailStart keeps a queued delivery's failed start and puts the delivery off until it is tried again
// (deliverer.Store).
func (s *DeliveryStore) FailStart(ctx context.Context, deliveryID uuid.UUID, failed jobs.FailedStart) error {
	err := s.db.Everywhere(controllerQueues).FailDeliveryStart(ctx, queries.FailDeliveryStartParams{ID: deliveryID, RetryAt: failed.RetryAt,
		Reason: failed.Reason, Since: failed.Since, AttemptCount: int32(failed.AttemptCount), Error: failed.Error, Stalled: failed.Stalled})
	return wrapIf(err, "keeping delivery "+deliveryID.String()+"'s failed start")
}

// FailRootStart keeps a waiting root's failed start, with when it is tried again (deliverer.Store).
func (s *DeliveryStore) FailRootStart(ctx context.Context, rootID uuid.UUID, failed jobs.FailedStart) error {
	err := s.db.Everywhere(controllerQueues).FailDeliveryRootStart(ctx, queries.FailDeliveryRootStartParams{ID: rootID, RetryAt: failed.RetryAt,
		Reason: failed.Reason, Since: failed.Since, AttemptCount: int32(failed.AttemptCount), Error: failed.Error, Stalled: failed.Stalled})
	return wrapIf(err, "keeping root "+rootID.String()+"'s failed start")
}

// ForgetRootStart forgets a root's failed start (deliverer.Store).
func (s *DeliveryStore) ForgetRootStart(ctx context.Context, rootID uuid.UUID) error {
	return wrapIf(s.db.Everywhere(controllerQueues).ForgetDeliveryRootStart(ctx, rootID), "forgetting root "+rootID.String()+"'s failed start")
}

// KeepRootPodWait keeps what a running root's pod waits for, nil to forget it (deliverer.Store).
func (s *DeliveryStore) KeepRootPodWait(ctx context.Context, rootID uuid.UUID, failed *jobs.FailedStart) error {
	params := queries.KeepDeliveryRootPodWaitParams{ID: rootID}
	if failed != nil {
		params = queries.KeepDeliveryRootPodWaitParams{ID: rootID, RetryAt: &failed.RetryAt, Reason: failed.Reason, Since: &failed.Since,
			Error: failed.Error, Stalled: failed.Stalled}
	}
	return wrapIf(s.db.Everywhere(controllerQueues).KeepDeliveryRootPodWait(ctx, params), "keeping what root "+rootID.String()+"'s pod waits for")
}

// WaitRoot says why a waiting root waits (deliverer.Store).
func (s *DeliveryStore) WaitRoot(ctx context.Context, rootID uuid.UUID, reason string) error {
	return wrapIf(s.db.Everywhere(controllerQueues).WaitDeliveryRoot(ctx, reason, rootID), "saying why root "+rootID.String()+" waits")
}

// KeepImages keeps a delivery's image roots over those its claim planned (deliverer.Store).
func (s *DeliveryStore) KeepImages(ctx context.Context, deliveryID uuid.UUID, images deliverer.Images) error {
	encoded, err := json.Marshal(images)
	if err != nil {
		return fmt.Errorf("writing delivery %s's image roots: %w", deliveryID, err)
	}
	return wrapIf(s.db.Everywhere(controllerQueues).SetDeliveryImages(ctx, encoded, deliveryID), "keeping delivery "+deliveryID.String()+"'s image roots")
}

// ReleaseRoutesClosed answers when the cluster route last served an environment's Helm root of release, other than
// root rootID, once none of them runs (deliverer.Store).
func (s *DeliveryStore) ReleaseRoutesClosed(ctx context.Context, environmentID uuid.UUID, release deliverer.Release, rootID uuid.UUID) (time.Time, bool, error) {
	row, err := s.db.Everywhere(controllerQueues).ReleaseRoutesClosedAt(ctx, queries.ReleaseRoutesClosedAtParams{EnvironmentID: environmentID,
		ReleaseName: &release.Name, ReleaseNamespace: &release.Namespace, RootID: rootID})
	if err != nil {
		return time.Time{}, false, fmt.Errorf("finding when environment %s's release %s was last reached: %w", environmentID, release, err)
	}
	return row.ClosedAt, row.Closed, nil
}

// EndRoot ends a root that hasn't ended, in state with reason (deliverer.Store).
func (s *DeliveryStore) EndRoot(ctx context.Context, rootID uuid.UUID, state deliverer.RootState, reason string) error {
	return wrapIf(s.db.Everywhere(controllerQueues).EndDeliveryRoot(ctx, string(state), reason, rootID), "ending root "+rootID.String())
}

// KeepRootObjects keeps, with a root, the objects it acted on, in place of those it kept before (deliverer.Store).
func (s *DeliveryStore) KeepRootObjects(ctx context.Context, rootID uuid.UUID, objects []deliverer.Object) error {
	return wrapIf(s.db.Everywhere(controllerQueues).SetDeliveryRootObjects(ctx, touched(objects), rootID), "keeping what root "+rootID.String()+" acted on")
}

// TakeRootApply marks a running root whose render is in, or one whose apply a controller left, applying until
// leaseUntil, and answers its render and its environment (deliverer.Store).
func (s *DeliveryStore) TakeRootApply(ctx context.Context, rootID uuid.UUID, leaseUntil time.Time) (deliverer.RootApply, bool, error) {
	row, err := s.db.Everywhere(controllerQueues).TakeDeliveryRootApply(ctx, leaseUntil, rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return deliverer.RootApply{}, false, nil
	}
	if err != nil {
		return deliverer.RootApply{}, false, fmt.Errorf("taking root %s's apply: %w", rootID, err)
	}
	var labels map[string]string
	if err := json.Unmarshal(row.NamespaceLabels, &labels); err != nil {
		return deliverer.RootApply{}, false, fmt.Errorf("reading environment %s's namespace labels: %w", row.EnvironmentID, err)
	}
	return deliverer.RootApply{DeliveryID: row.DeliveryID, Manifests: row.Manifests, Environment: deliverer.Environment{ID: row.EnvironmentID,
		OrgID: row.OrgID, RepoID: row.RepoID, TargetID: row.TargetID, Target: row.TargetName, Cluster: row.ClusterSecretID, Namespace: row.Namespace,
		NamespaceLabels: labels, ServiceAccount: row.ServiceAccount}}, true, nil
}

// RecordRoot ends a root's apply in state with reason and adds what it applied to its environment's inventory, in
// one transaction that holds the environment, so that two roots applying at once each keep what the other added
// (deliverer.Store).
func (s *DeliveryStore) RecordRoot(ctx context.Context, rootID uuid.UUID, a deliverer.RootApply, applied []deliverer.Object,
	state deliverer.RootState, reason string) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "recording the root's apply", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockEnvironment(ctx, a.Environment.ID); err != nil {
			return fmt.Errorf("holding environment %s: %w", a.Environment.ID, err)
		}
		if len(applied) > 0 {
			inventory, err := objectsOf(ctx, q, a.Environment.ID)
			if err != nil {
				return err
			}
			if err := setInventory(ctx, q, a.Environment.ID, a.DeliveryID, deliverer.Merge(inventory, applied)); err != nil {
				return err
			}
			if err := q.SetDeliveryRootObjects(ctx, touched(applied), rootID); err != nil {
				return fmt.Errorf("keeping what root %s's apply touched: %w", rootID, err)
			}
		}
		return wrapIf(q.EndDeliveryRoot(ctx, string(state), reason, rootID), "ending root "+rootID.String())
	})
}

// JoinRenders keeps a rendering delivery's render, once: its roots' renders, in the order it planned them. It
// answers why it can't when they are larger together than a render may be (deliverer.Store).
func (s *DeliveryStore) JoinRenders(ctx context.Context, deliveryID uuid.UUID) (string, error) {
	why := ""
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "joining the roots' renders", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		length, err := q.RootRendersLength(ctx, deliveryID)
		if err != nil {
			return fmt.Errorf("measuring delivery %s's roots' renders: %w", deliveryID, err)
		}
		if length > code.MaxRender {
			why = fmt.Sprintf("the render is larger than %d MiB", code.MaxRender>>20)
			return nil
		}
		return wrapIf(q.JoinRootRenders(ctx, deliveryID), "keeping delivery "+deliveryID.String()+"'s render")
	})
	return why, err
}

// touched are the objects of objects an apply acted on, each with what it did to it, as delivery_roots.objects holds
// them.
func touched(objects []deliverer.Object) []byte {
	acted := make([]code.DeliveryObject, 0, len(objects))
	for _, o := range objects {
		if o.Action != "" {
			acted = append(acted, code.DeliveryObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
				Action: o.Action})
		}
	}
	encoded, _ := json.Marshal(acted) // strings alone: it can't fail
	return encoded
}

// addPruned adds the objects a delivery pruned to its roots' objects, each under the root that held it: * for one
// applied before roots applied apart. A root the delivery doesn't run gets a row, the roots by name.
func addPruned(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID, pruned []deliverer.Object) error {
	byRoot := map[string][]deliverer.Object{}
	for _, o := range pruned {
		name := cmp.Or(o.Root, deliverer.EveryRoot)
		byRoot[name] = append(byRoot[name], o)
	}
	for _, name := range slices.Sorted(maps.Keys(byRoot)) {
		objects := byRoot[name]
		if err := q.AddDeliveryRootObjects(ctx, name, touched(objects), deliveryID); err != nil {
			return fmt.Errorf("keeping what delivery %s pruned of root %s: %w", deliveryID, name, err)
		}
	}
	return nil
}
