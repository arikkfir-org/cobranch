package postgres

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// queueDeliveries queues, in the transaction of the push that moved e's branch, a delivery of e's commit to each of
// the branch's environments: one per target of the default branch's /cobranch.yaml whose patterns match the branch,
// made on its first delivery (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx,
// "Targets and environments"). Its roots come from the file at e's commit, which must still be the branch's head. Each
// delivery sets its target's annotation, delivery/<target>, on the commit, whose branches then get their status worked
// out again. A push into the default branch also follows its targets to the other branches (retarget). Its caller
// holds the repository's delivery queue, as lockDeliveries takes it.
func queueDeliveries(ctx context.Context, q *queries.Queries, e jobs.Event) error {
	branch, ok := git.Branch(e.Ref)
	if !ok || e.Kind != jobs.EventPush {
		return nil
	}
	tip, err := tipOf(ctx, q, e.RepoID, branch)
	if err != nil || tip.head != e.SHA {
		return err
	}
	main, err := mainSettings(ctx, q, e.RepoID)
	if err != nil {
		return err
	}
	if branch == git.DefaultBranch {
		if err := retarget(ctx, q, e, main); err != nil {
			return err
		}
		if err := keepTargetSettings(ctx, q, e.RepoID, main); err != nil {
			return err
		}
	}
	matched, err := matchedBranch(ctx, q, e.RepoID, branch)
	if err != nil || matched == "" {
		return err
	}
	targets := delivery.TargetsOf(main.Delivery, matched)
	if len(targets) == 0 {
		return nil
	}
	wait, err := waitsForMember(ctx, q, e.RepoID, e.ActorID)
	if err != nil {
		return err
	}
	if err := queueBranch(ctx, q, e, branch, tip, targets, wait); err != nil {
		return err
	}
	return restatusAt(ctx, q, e.RepoID, e.SHA)
}

// queueBranch queues a delivery of branch's tip, e's commit, to each of targets, waiting for a member when wait is
// true.
func queueBranch(ctx context.Context, q *queries.Queries, e jobs.Event, branch string, tip branchTip, targets []code.Target, wait bool) error {
	return queueRef(ctx, q, pushDelivery{event: e, branch: branch, wait: wait}, tip, targets)
}

// queueRef queues a delivery of tip, the commit of d's event, to each of targets: d names the branch or the tag
// delivered, and a target whose reachableFrom branch doesn't reach the commit gets a delivery that failed, saying so,
// or, before a tag has made its environment, its annotation on the commit failed, saying so.
func queueRef(ctx context.Context, q *queries.Queries, d pushDelivery, tip branchTip, targets []code.Target) error {
	e := d.event
	orgID, err := q.CommitOrg(ctx, e.RepoID, e.SHA)
	if err != nil {
		return fmt.Errorf("finding commit %s: %w", e.SHA, err)
	}
	slugs, err := q.Slugs(ctx, e.RepoID)
	if err != nil {
		return fmt.Errorf("reading the repository's slugs: %w", err)
	}
	for _, t := range targets {
		plan, planErr := delivery.PlanFor(tip.roots, t, delivery.Context{Branch: d.branch, Tag: d.tag, Commit: e.SHA,
			Repository: slugs.RepoSlug, Organization: slugs.OrgSlug})
		if tip.settingsProblem != "" {
			planErr = errors.New(tip.settingsProblem)
		}
		d.orgID, d.target, d.namespace, d.account = orgID, t, plan.Namespace, delivery.ServiceAccountOf(t, slugs.RepoSlug)
		if d.unreachable, err = unreachable(ctx, q, e, d.tag, t); err != nil {
			return err
		}
		if d.planErr = planErr; d.unreachable != "" {
			d.planErr = errors.New(d.unreachable)
		}
		if err := queuePushDelivery(ctx, q, d); err != nil {
			return err
		}
	}
	return nil
}

// retarget follows a push into the default branch, e, to the repository's other environments: it tears down those its
// targets no longer give a live branch, and makes those they now give, delivering each branch's head, which waits for a
// member when whoever pushed it there is outside the organization, as that push's deliveries would have.
func retarget(ctx context.Context, q *queries.Queries, e jobs.Event, main code.Settings) error {
	branches, err := q.LiveBranchHeads(ctx, e.RepoID)
	if err != nil {
		return fmt.Errorf("listing the live branches: %w", err)
	}
	live := make(map[string]bool, len(branches))
	for _, b := range branches {
		live[b.Name] = true
	}
	held, err := tearDownUnwanted(ctx, q, e, main, live)
	if err != nil {
		return err
	}
	for _, b := range branches {
		if git.Hidden(b.Name) {
			continue
		}
		var targets []code.Target
		for _, t := range delivery.TargetsOf(main.Delivery, b.Name) {
			if !held[t.Name+"\x00"+b.Name] && b.Name != git.DefaultBranch {
				targets = append(targets, t)
			}
		}
		if len(targets) == 0 {
			continue
		}
		if err := queueHead(ctx, q, e, b.Name, b.Head, targets); err != nil {
			return err
		}
	}
	return nil
}

// tearDownUnwanted tears down the repository's environments that main's targets no longer give a branch of live, the
// live branches, for the push into the default branch e. It answers the environments the repository held, by target
// and branch. A candidate's environments go with its hidden branch, not with main's targets.
func tearDownUnwanted(ctx context.Context, q *queries.Queries, e jobs.Event, main code.Settings, live map[string]bool) (map[string]bool, error) {
	envs, err := q.EnvironmentsOf(ctx, e.RepoID, "")
	if err != nil {
		return nil, fmt.Errorf("listing the environments: %w", err)
	}
	held := make(map[string]bool, len(envs))
	for _, env := range envs {
		branch := derefString(env.Environment.Branch)
		held[env.TargetName+"\x00"+branch] = true
		if git.Hidden(branch) || wanted(main, env.TargetName, env.Environment.Branch, live[branch]) {
			continue
		}
		if err := queueTeardown(ctx, q, env.Environment, env.TargetName, code.TriggeredByPush, &e.PushID); err != nil {
			return nil, err
		}
	}
	return held, nil
}

// queueHead queues a delivery of branch's head to each of targets, for the push into the default branch e that gave
// them the branch.
func queueHead(ctx context.Context, q *queries.Queries, e jobs.Event, branch, head string, targets []code.Target) error {
	tip, err := tipOf(ctx, q, e.RepoID, branch)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	wait, err := headWaits(ctx, q, e.RepoID, ref, head)
	if err != nil {
		return err
	}
	at := jobs.Event{Kind: jobs.EventPush, RepoID: e.RepoID, PushID: e.PushID, ActorID: e.ActorID, Ref: ref, SHA: head}
	if err := queueBranch(ctx, q, at, branch, tip, targets, wait); err != nil {
		return err
	}
	return restatusAt(ctx, q, e.RepoID, head)
}

// wanted reports whether main's targets still give target's environment of branch, live when it still is. One of no
// branch is the environment of a target that delivers tags, wanted while the target still does.
func wanted(main code.Settings, target string, branch *string, live bool) bool {
	if branch == nil {
		t, err := delivery.Target(main.Delivery, target)
		return err == nil && len(t.Tags) > 0
	}
	if !live {
		return false
	}
	for _, t := range delivery.TargetsOf(main.Delivery, *branch) {
		if t.Name == target {
			return true
		}
	}
	return false
}

// tearDownBranch queues, in the transaction of a push that deleted branch, the teardown of each of its environments,
// unless the branch is live again: a later push that another push worker processed first recreated it.
func tearDownBranch(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string, pushID uuid.UUID) error {
	tip, err := tipOf(ctx, q, repoID, branch)
	if err != nil || tip.head != "" {
		return err
	}
	envs, err := q.EnvironmentsOf(ctx, repoID, branch)
	if err != nil {
		return fmt.Errorf("listing branch %s's environments: %w", branch, err)
	}
	for _, env := range envs {
		if err := queueTeardown(ctx, q, env.Environment, env.TargetName, code.TriggeredByPush, &pushID); err != nil {
			return err
		}
	}
	return nil
}

// queueTeardown queues env's teardown, superseding what it has queued, unless a teardown of it is already queued or
// deleting.
func queueTeardown(ctx context.Context, q *queries.Queries, env queries.Environment, target string, trigger code.DeliveryTrigger,
	pushID *uuid.UUID) error {
	active, err := q.HasActiveTeardown(ctx, env.ID)
	if err != nil || active {
		return wrapIf(err, "finding environment "+env.ID.String()+"'s teardown")
	}
	_, err = enqueue(ctx, q, queuedDelivery{env: env, target: target, kind: code.Teardown, trigger: trigger, pushID: pushID,
		state: code.DeliveryQueued})
	return err
}

// scheduleBatch is the most environments one Schedule looks at; the rest wait for its next call.
const scheduleBatch = 100

// Schedule looks at each live environment the controller's schedule finds due, each in a transaction of its own that
// holds the repository's delivery queue (deliverer.Store): it queues its teardown when its organization is being
// deleted, its branch is gone or the default branch's targets no longer give it one, a delivery of its branch's head
// when its failed delivery is due its next try, and otherwise answers it to be compared with its cluster, if it holds
// a revision and is neither paused nor in error. It goes on past an environment it fails to look at, and answers how
// many deliveries it queued.
func (s *DeliveryStore) Schedule(ctx context.Context, every time.Duration) (int, []deliverer.Observation, error) {
	due, err := s.db.Everywhere(controllerQueues).DueEnvironments(ctx, every.Seconds(), scheduleBatch)
	if err != nil {
		return 0, nil, fmt.Errorf("listing the environments due: %w", err)
	}
	queuedCount := 0
	var observations []deliverer.Observation
	var errs []error
	for _, d := range due {
		var look scheduled
		err := s.db.Everywhere(controllerQueues).Transact(ctx, "scheduling environment "+d.ID.String(), uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
			var err error
			look, err = scheduleEnvironment(ctx, q, d.RepoID, d.ID, every)
			return err
		})
		switch {
		case err != nil:
			errs = append(errs, err)
		case look.queued:
			queuedCount++
		case look.observation != nil:
			observations = append(observations, *look.observation)
		}
	}
	return queuedCount, observations, errors.Join(errs...)
}

// scheduled is what the schedule did with one environment: it queued a delivery of it, or found it due to be compared
// with its cluster, or neither.
type scheduled struct {
	queued      bool
	observation *deliverer.Observation
}

// scheduleEnvironment looks at one environment, as Schedule says, unless it ended or a delivery of it started
// meanwhile: it queues its teardown, whatever its branch says when its repository or organization is being deleted,
// or the next try of its failed delivery, or a look at its Terraform roots or the images it published once they are due one (queueLook), or answers it to be
// compared, if it has a namespace, which one that waits for its next try never is: the resync a comparison queues
// would take the try's place. It holds the repository and organization first, so a deletion either came
// before and gets the teardown, or waits and cancels what was queued.
func scheduleEnvironment(ctx context.Context, q *queries.Queries, repoID, envID uuid.UUID, every time.Duration) (scheduled, error) {
	live, err := liveRepository(ctx, q, repoID)
	if err != nil {
		return scheduled{}, err
	}
	if err := q.LockDeliveryQueue(ctx, repoID); err != nil {
		return scheduled{}, fmt.Errorf("locking the repository's deliveries: %w", err)
	}
	row, err := q.EnvironmentForUpdate(ctx, repoID, envID)
	if errors.Is(err, pgx.ErrNoRows) {
		return scheduled{}, nil
	}
	if err != nil {
		return scheduled{}, fmt.Errorf("reading environment %s: %w", envID, err)
	}
	active, err := q.HasActiveDelivery(ctx, envID)
	if err != nil || active {
		return scheduled{}, wrapIf(err, "finding environment "+envID.String()+"'s deliveries")
	}
	env := row.Environment
	wanted, err := stillWanted(ctx, q, row, live)
	if err != nil {
		return scheduled{}, err
	}
	if !wanted && live && code.Sync(env.SyncStatus) == code.SyncError {
		// Its teardown's destroy failed midway: a member reads why and redelivers it.
		return scheduled{}, wrapIf(q.MarkObserved(ctx, env.ID), "recording that environment "+env.ID.String()+" was looked at")
	}
	if !wanted {
		_, err := enqueue(ctx, q, queuedDelivery{env: env, target: row.TargetName, kind: code.Teardown, trigger: code.TriggeredBySchedule,
			state: code.DeliveryQueued})
		return scheduled{queued: err == nil}, err
	}
	switch {
	case env.Paused:
		return scheduled{}, wrapIf(q.MarkObserved(ctx, env.ID), "recording that environment "+env.ID.String()+" was looked at")
	case code.Sync(env.SyncStatus) == code.OutOfSync && env.RetryAt != nil && !env.RetryAt.After(time.Now()):
		// Due with no failure behind it, a look at its Terraform roots found drift.
		trigger := code.TriggeredByRetry
		if env.FailureCount == 0 {
			trigger = code.TriggeredByDrift
		}
		_, err := deliverHead(ctx, q, row, nil, trigger)
		return scheduled{queued: err == nil}, err
	case terraformDue(env, every) || imagesDue(env, every) || bucketsDue(env, every):
		queued, err := queueLook(ctx, q, row, every)
		if err != nil || queued {
			return scheduled{queued: queued}, err
		}
	}
	return compared(ctx, q, row)
}

// compared records that the environment of row was looked at, and answers it to be compared with its cluster when
// it holds a render in a namespace and neither waits for its next try nor is in error.
func compared(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow) (scheduled, error) {
	env := row.Environment
	if err := q.MarkObserved(ctx, env.ID); err != nil {
		return scheduled{}, fmt.Errorf("recording that environment %s was looked at: %w", env.ID, err)
	}
	if env.Revision == nil || env.Namespace == "" || env.RetryAt != nil || code.Sync(env.SyncStatus) == code.SyncError {
		return scheduled{}, nil
	}
	o, err := observationOf(ctx, q, row)
	return scheduled{observation: o}, err
}

// queueLook queues a look at the environment of row: a resync whose pods plan its Terraform roots, when they are due
// one, hold the tags it published to their digests, when those are, and the objects it published to their files,
// when those are. It answers false, having queued nothing, when what is due is images or files a look can read no
// more.
func queueLook(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow, every time.Duration) (bool, error) {
	env := row.Environment
	look := queuedDelivery{env: env, target: row.TargetName, kind: code.Resync, sha: derefString(env.Revision),
		trigger: code.TriggeredBySchedule, state: code.DeliveryQueued}
	if terraformDue(env, every) {
		look.terraform = env.Terraform
	}
	var err error
	if imagesDue(env, every) {
		if look.images, err = lookImages(ctx, q, env); err != nil {
			return false, err
		}
	}
	if bucketsDue(env, every) {
		if look.buckets, err = lookBuckets(ctx, q, env); err != nil {
			return false, err
		}
	}
	// What was due and can be read no more is looked at no more, until a delivery publishes again.
	if err := forgetPublished(ctx, q, env.ID, imagesDue(env, every) && look.images == nil, bucketsDue(env, every) && look.buckets == nil); err != nil || !look.looks() {
		return false, err
	}
	_, err = enqueue(ctx, q, look)
	return err == nil, err
}

// looksDue reports whether an environment that holds a revision stands where its looks run: in sync, or in drift in
// dry mode, where nothing applies the drift, so it is looked at while it lasts.
func looksDue(env queries.Environment) bool {
	dryDrift := env.DryRun && code.Sync(env.SyncStatus) == code.OutOfSync && env.RetryAt == nil
	return env.Revision != nil && (code.Sync(env.SyncStatus) == code.Synced || dryDrift)
}

// dueSince reports whether what was last looked at at last, or never since env was made, is due a look: seconds ago
// or longer, every where its target sets none.
func dueSince(env queries.Environment, last *time.Time, seconds *int32, every time.Duration) bool {
	interval := every
	if seconds != nil {
		interval = time.Duration(*seconds) * time.Second
	}
	at := env.CreatedAt
	if last != nil {
		at = *last
	}
	return !at.Add(interval).After(time.Now())
}

// terraformDue reports whether env's Terraform roots are due a look: it holds some at a revision, it is in sync, or in
// drift in dry mode, and they were last planned its Terraform drift interval ago or longer, every where its target sets
// none.
func terraformDue(env queries.Environment, every time.Duration) bool {
	return env.Terraform != nil && looksDue(env) && dueSince(env, env.TerraformObservedAt, env.TerraformDriftIntervalSeconds, every)
}

// imagesDue reports whether the images env published are due a look: it holds some at a revision, it is in sync, or
// in drift in dry mode, and they were last looked at its images' drift interval ago or longer, every where its
// target sets none.
func imagesDue(env queries.Environment, every time.Duration) bool {
	return env.ImagesDeliveryID != nil && looksDue(env) && dueSince(env, env.ImagesObservedAt, env.ImagesDriftIntervalSeconds, every)
}

// bucketsDue reports whether the files env published are due a look, as imagesDue does of its images.
func bucketsDue(env queries.Environment, every time.Duration) bool {
	return env.BucketsDeliveryID != nil && looksDue(env) && dueSince(env, env.BucketsObservedAt, env.BucketsDriftIntervalSeconds, every)
}

// forgetPublished records that an environment holds no image roots a look can read, when images is true, and no
// bucket roots, when buckets is.
func forgetPublished(ctx context.Context, q *queries.Queries, environmentID uuid.UUID, images, buckets bool) error {
	if images {
		if err := q.ForgetEnvironmentImages(ctx, environmentID); err != nil {
			return fmt.Errorf("forgetting environment %s's image roots: %w", environmentID, err)
		}
	}
	if buckets {
		if err := q.ForgetEnvironmentBuckets(ctx, environmentID); err != nil {
			return fmt.Errorf("forgetting environment %s's bucket roots: %w", environmentID, err)
		}
	}
	return nil
}

// stillWanted reports whether the environment of row still has a branch to deliver: its organization lives, its
// branch does, and the default branch's targets still give its target the branch. A merge queue's candidate is given
// its environments by the queued branch's name. One that delivers tags is wanted while its target names tags.
func stillWanted(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow, live bool) (bool, error) {
	if !live {
		return false, nil
	}
	main, err := mainSettings(ctx, q, row.Environment.RepoID)
	if err != nil {
		return false, err
	}
	branch := row.Environment.Branch
	if branch == nil {
		return wanted(main, row.TargetName, nil, true), nil
	}
	tip, err := tipOf(ctx, q, row.Environment.RepoID, *branch)
	if err != nil {
		return false, err
	}
	matched, err := matchedBranch(ctx, q, row.Environment.RepoID, *branch)
	if err != nil {
		return false, err
	}
	return wanted(main, row.TargetName, &matched, tip.head != "" && matched != ""), nil
}

// observationOf is what comparing the environment of row with its cluster takes: where it is, and the render of its
// last delivery of a commit to succeed; nil when it has none.
func observationOf(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow) (*deliverer.Observation, error) {
	env := row.Environment
	manifests, err := q.LastRender(ctx, env.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's last render: %w", env.ID, err)
	}
	releases, err := releasesOf(ctx, q, env.ID)
	if err != nil {
		return nil, err
	}
	return &deliverer.Observation{Environment: deliverer.Environment{ID: env.ID, OrgID: env.OrgID, RepoID: env.RepoID, TargetID: env.TargetID,
		Target: row.TargetName, Cluster: env.ClusterSecretID, Namespace: env.Namespace, ServiceAccount: env.ServiceAccount}, Revision: derefString(env.Revision), Manifests: manifests,
		Releases: releases, DryRun: env.DryRun}, nil
}

// Drifted queues the resync of an environment whose cluster differs from its render, with how as its reason, which
// turns it Out of sync, in a transaction that holds the repository's delivery queue (deliverer.Store); when one of its
// Helm releases differs, a delivery of its revision instead, whose Helm roots' pods put their releases back. It queues
// nothing, and answers false, when the environment ended, is paused, holds another revision by now, waits for the next
// try of a failed delivery, or a delivery of it works or waits: that delivery brings what the cluster should hold.
func (s *DeliveryStore) Drifted(ctx context.Context, o deliverer.Observation, differences string, releasesDrifted bool) (bool, error) {
	queued := false
	env := o.Environment
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "queueing environment "+env.ID.String()+"'s resync", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockDeliveryQueue(ctx, env.RepoID); err != nil {
			return fmt.Errorf("locking the repository's deliveries: %w", err)
		}
		row, err := q.EnvironmentForUpdate(ctx, env.RepoID, env.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading environment %s: %w", env.ID, err)
		}
		active, err := q.HasActiveDelivery(ctx, env.ID)
		if err != nil {
			return fmt.Errorf("finding environment %s's deliveries: %w", env.ID, err)
		}
		if active || row.Environment.Paused || row.Environment.RetryAt != nil || derefString(row.Environment.Revision) != o.Revision {
			return nil
		}
		if row.Environment.DryRun {
			// Its deliveries apply nothing: one of its branch's head lists what differs, once.
			kubernetesDrifted := true
			queued, err = q.SetEnvironmentDryObserved(ctx, queries.SetEnvironmentDryObservedParams{KubernetesDrifted: &kubernetesDrifted, ID: env.ID})
			return wrapIf(err, "recording environment "+env.ID.String()+"'s drift")
		}
		kind := code.Resync
		if releasesDrifted {
			kind = code.DeliverCommit
		}
		_, err = enqueue(ctx, q, queuedDelivery{env: row.Environment, target: row.TargetName, kind: kind, sha: o.Revision,
			trigger: code.TriggeredByDrift, state: code.DeliveryQueued, reason: differences})
		queued = err == nil
		return err
	})
	return queued, err
}

// Matched records that the cluster of an environment in dry mode holds its render, in a transaction that holds the
// repository's delivery queue (deliverer.Store): in sync again, unless its Terraform roots' plans hold changes. It
// records nothing when the environment ended, left dry mode, is paused, holds another revision by now, waits for the
// next try of a failed delivery, or a delivery of it works or waits.
func (s *DeliveryStore) Matched(ctx context.Context, o deliverer.Observation) error {
	env := o.Environment
	return s.db.Everywhere(controllerQueues).Transact(ctx, "recording that environment "+env.ID.String()+" matches its render", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockDeliveryQueue(ctx, env.RepoID); err != nil {
			return fmt.Errorf("locking the repository's deliveries: %w", err)
		}
		row, err := q.EnvironmentForUpdate(ctx, env.RepoID, env.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading environment %s: %w", env.ID, err)
		}
		active, err := q.HasActiveDelivery(ctx, env.ID)
		if err != nil {
			return fmt.Errorf("finding environment %s's deliveries: %w", env.ID, err)
		}
		if active || !row.Environment.DryRun || row.Environment.Paused || row.Environment.RetryAt != nil || derefString(row.Environment.Revision) != o.Revision {
			return nil
		}
		kubernetesDrifted := false
		_, err = q.SetEnvironmentDryObserved(ctx, queries.SetEnvironmentDryObservedParams{KubernetesDrifted: &kubernetesDrifted, ID: env.ID})
		return wrapIf(err, "recording that environment "+env.ID.String()+" matches its render")
	})
}

// lockDeliveries takes the repository's delivery queue for a push, in its transaction, when the default branch's
// /cobranch.yaml declares targets or an environment lives: before any of the push's steps locks a branch, since a
// redeliver, pause or resume takes the queue before it locks the branches at its commit, and a push that took them in
// the other order could deadlock with one. A repository that delivers nothing never takes it.
func lockDeliveries(ctx context.Context, q *queries.Queries, repoID uuid.UUID) error {
	main, err := mainSettings(ctx, q, repoID)
	if err != nil {
		return err
	}
	if len(main.Delivery.Targets) == 0 {
		live, err := q.HasLiveEnvironments(ctx, repoID)
		if err != nil || !live {
			return wrapIf(err, "finding the repository's environments")
		}
	}
	if err := q.LockDeliveryQueue(ctx, repoID); err != nil {
		return fmt.Errorf("locking the repository's deliveries: %w", err)
	}
	return nil
}

// branchTip is a live branch's head and the delivery roots of the /cobranch.yaml there: none without the file, and
// the file's error when it doesn't parse.
type branchTip struct {
	head            string
	roots           []code.Root
	settingsProblem string
	// tag is the tag that names head, for an environment that delivers tags.
	tag string
}

// tipOf reads a live branch's tip; an empty head without the branch.
func tipOf(ctx context.Context, q *queries.Queries, repoID uuid.UUID, branch string) (branchTip, error) {
	row, err := q.BranchSettings(ctx, repoID, branch)
	if errors.Is(err, pgx.ErrNoRows) {
		return branchTip{}, nil
	}
	if err != nil {
		return branchTip{}, fmt.Errorf("reading the settings of branch %s: %w", branch, err)
	}
	return tipAt(row.Head, row.Settings, row.Error)
}

// tipAt is the tip at commit head, whose /cobranch.yaml says settings, as JSON, or doesn't parse for settingsErr;
// both nil without the file.
func tipAt(head string, settings []byte, settingsErr *string) (branchTip, error) {
	t := branchTip{head: head}
	switch {
	case settingsErr != nil && *settingsErr != "":
		t.settingsProblem = *settingsErr
	case settings != nil:
		var decoded code.Settings
		if err := json.Unmarshal(settings, &decoded); err != nil {
			return branchTip{}, fmt.Errorf("decoding the settings at %s: %w", head, err)
		}
		t.roots = decoded.Delivery.Roots
	}
	return t, nil
}

// pushDelivery is a delivery queuePushDelivery queues: of event's commit of branch, or of a tag, to its environment of
// target, in
// namespace and as account when it is made; failed for planErr; waiting for a member when wait is true.
type pushDelivery struct {
	orgID  uuid.UUID
	event  jobs.Event
	branch string
	// tag is the tag delivered, by an environment that has no branch, and tagSettingsBlob the /cobranch.yaml at its
	// commit; unreachable is why the environment doesn't take the tag, when its reachableFrom branch doesn't reach it.
	tag             string
	tagSettingsBlob *string
	unreachable     string
	target          code.Target
	namespace       string
	account         string
	planErr         error
	wait            bool
}

// environment names d's environment in errors: its target's, of its branch when it has one.
func (d pushDelivery) environment() string {
	if d.branch == "" {
		return "the environment of " + d.target.Name
	}
	return "the environment of " + d.target.Name + " and " + d.branch
}

// queuePushDelivery queues one delivery of a push, unless its environment has one at the same commit that hasn't
// ended: one waiting for a member gives way to one that doesn't, which supersedes it. An environment whose cluster's
// namespace another environment holds is refused, and a paused one takes none; either way its target's annotation on
// the commit says so. A tag its reachableFrom branch doesn't reach is a failed delivery, paused or not.
func queuePushDelivery(ctx context.Context, q *queries.Queries, d pushDelivery) error {
	name := code.DeliveryAnnotation(d.target.Name)
	targetID, err := targetPrincipal(ctx, q, d.orgID, d.event.RepoID, d.target.Name)
	if err != nil {
		return err
	}
	env, refusal, err := environmentOf(ctx, q, d, targetID)
	if err == nil && refusal == "" {
		env, err = tagged(ctx, q, d, env)
	}
	switch {
	case err != nil:
		return err
	case refusal != "":
		_, err := setJobAnnotation(ctx, q, d.orgID, targetID, d.event.RepoID, d.event.SHA, name, deliveryAnnotation(code.DeliveryFailed, refusal))
		return err
	case env.Paused && d.unreachable == "":
		if err := q.MarkOutOfSync(ctx, env.ID); err != nil {
			return fmt.Errorf("marking environment %s out of sync: %w", env.ID, err)
		}
		_, err := setJobAnnotation(ctx, q, d.orgID, targetID, d.event.RepoID, d.event.SHA, name,
			code.AnnotationInput{Status: code.AnnotationPending, Summary: "The environment is paused"})
		return err
	}
	sha := d.event.SHA
	activeDelivery, err := q.ActiveDeliveryAt(ctx, env.ID, &sha, optional(d.tag))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("finding environment %s's deliveries at %s: %w", env.ID, sha, err)
	case code.DeliveryState(activeDelivery.State) != code.DeliveryWaiting || d.wait:
		return nil
	}
	state, reason := code.DeliveryQueued, ""
	switch {
	case d.planErr != nil:
		state, reason = code.DeliveryFailed, d.planErr.Error()
	case d.wait:
		state, reason = code.DeliveryWaiting, reasonWaiting
	}
	pushID := d.event.PushID
	_, err = enqueue(ctx, q, queuedDelivery{env: env, target: d.target.Name, kind: code.DeliverCommit, sha: sha, tag: d.tag,
		trigger: code.TriggeredByPush, pushID: &pushID, state: state, reason: reason, refused: d.unreachable != ""})
	return err
}

// environmentOf finds the target's live environment of the push's branch, or makes it in the namespace the push
// planned: refused, saying why, when that namespace is no DNS label or another live environment holds it in the
// target's cluster. A live environment without a namespace, made of Terraform roots alone, takes the one the push
// planned, refused the same way. A tag its reachableFrom branch doesn't reach makes none: it is refused, saying so.
func environmentOf(ctx context.Context, q *queries.Queries, d pushDelivery, targetID uuid.UUID) (queries.Environment, string, error) {
	labels, err := namespaceLabels(d.target)
	if err != nil {
		return queries.Environment{}, "", err
	}
	env, err := q.LiveEnvironment(ctx, targetID, optional(d.branch))
	if err == nil {
		if env.Namespace != "" || d.namespace == "" {
			return env, "", nil
		}
		return namespaced(ctx, q, d, env)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return env, "", fmt.Errorf("finding %s: %w", d.environment(), err)
	}
	if d.unreachable != "" {
		return env, capitalize(d.unreachable), nil
	}
	if d.namespace == "" && (d.target.Namespace != "" || d.target.NamespaceOmitted) && d.planErr != nil {
		return env, capitalize(d.planErr.Error()), nil
	}
	if refusal, err := heldNamespace(ctx, q, d); refusal != "" || err != nil {
		return env, refusal, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return env, "", fmt.Errorf("making an ID: %w", err)
	}
	env, err = q.InsertEnvironment(ctx, queries.InsertEnvironmentParams{ID: id, OrgID: d.orgID, RepoID: d.event.RepoID,
		TargetID: targetID, Branch: optional(d.branch), ClusterSecretID: d.target.ClusterSecretID, Namespace: d.namespace, NamespaceLabels: labels, ServiceAccount: d.account,
		DriftIntervalSeconds: driftIntervalSeconds(d.target), TerraformDriftIntervalSeconds: terraformIntervalSeconds(d.target),
		ImagesDriftIntervalSeconds: imagesIntervalSeconds(d.target), BucketsDriftIntervalSeconds: bucketsIntervalSeconds(d.target)})
	return env, "", wrapIf(err, "making "+d.environment())
}

// namespaced gives env, which has no namespace, the cluster and namespace the push planned for its target, which now
// has Kubernetes roots: refused, saying why, when another live environment holds that namespace there.
func namespaced(ctx context.Context, q *queries.Queries, d pushDelivery, env queries.Environment) (queries.Environment, string, error) {
	if refusal, err := heldNamespace(ctx, q, d); refusal != "" || err != nil {
		return env, refusal, err
	}
	moved, err := q.SetEnvironmentNamespace(ctx, d.target.ClusterSecretID, d.namespace, env.ID)
	if err != nil {
		return env, "", fmt.Errorf("giving %s namespace %s: %w", d.environment(), d.namespace, err)
	}
	return moved, "", nil
}

// heldNamespace is why d's environment may not take the namespace the push planned: another live environment holds it
// in the target's cluster. Empty when none does.
func heldNamespace(ctx context.Context, q *queries.Queries, d pushDelivery) (string, error) {
	holder, err := namespaceHolder(ctx, q, d)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	case holder.RepoID == d.event.RepoID && holder.Branch == nil:
		return fmt.Sprintf("Namespace %s is environment %s's", d.namespace, holder.TargetName), nil
	case holder.RepoID == d.event.RepoID:
		return fmt.Sprintf("Namespace %s is environment %s of %s's", d.namespace, holder.TargetName, *holder.Branch), nil
	}
	return fmt.Sprintf("Namespace %s is another repository's environment's", d.namespace), nil
}

// namespaceHolder finds the live environment that holds the namespace d's environment would take in its cluster;
// pgx.ErrNoRows when none does, as for an environment of Terraform roots alone, which takes no namespace.
func namespaceHolder(ctx context.Context, q *queries.Queries, d pushDelivery) (queries.NamespaceHolderRow, error) {
	if d.namespace == "" {
		return queries.NamespaceHolderRow{}, pgx.ErrNoRows
	}
	holder, err := q.NamespaceHolder(ctx, d.target.ClusterSecretID, d.namespace)
	return holder, wrapIf(err, "finding who holds namespace "+d.namespace)
}

// driftIntervalSeconds is how often target has its environments compared with their clusters, in seconds, as an
// environment keeps it; nil when it leaves that to the installation.
func driftIntervalSeconds(target code.Target) *int32 {
	if target.DriftInterval <= 0 {
		return nil
	}
	seconds := int32(target.DriftInterval / time.Second)
	return &seconds
}

// terraformIntervalSeconds is how often target has its environments' Terraform roots planned for drift, in seconds,
// as an environment keeps it; nil when it leaves that to the installation, or has no Terraform root.
func terraformIntervalSeconds(target code.Target) *int32 {
	if target.Terraform == nil || target.Terraform.DriftInterval <= 0 {
		return nil
	}
	seconds := int32(target.Terraform.DriftInterval / time.Second)
	return &seconds
}

// imagesIntervalSeconds is how often target has the images its environments published looked at, in seconds, as an
// environment keeps it; nil when it leaves that to the installation, or publishes none.
func imagesIntervalSeconds(target code.Target) *int32 {
	if target.Image == nil || target.Image.DriftInterval <= 0 {
		return nil
	}
	seconds := int32(target.Image.DriftInterval / time.Second)
	return &seconds
}

// bucketsIntervalSeconds is how often target has the files its environments published looked at, in seconds, as an
// environment keeps it; nil when it leaves that to the installation, or publishes none.
func bucketsIntervalSeconds(target code.Target) *int32 {
	interval := target.BucketsDriftInterval()
	if interval <= 0 {
		return nil
	}
	seconds := int32(interval / time.Second)
	return &seconds
}

// keepTargetSettings sets how often each of the default branch's targets has its live environments compared, their
// Terraform roots planned and their images looked at, and the account they deliver as in this installation's own cluster, as its
// /cobranch.yaml, main, now says, with their namespaces' labels; a target no environment was made for yet has nothing to keep.
func keepTargetSettings(ctx context.Context, q *queries.Queries, repoID uuid.UUID, main code.Settings) error {
	slugs, err := q.Slugs(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading the repository's slugs: %w", err)
	}
	for _, t := range main.Delivery.Targets {
		targetID, err := q.TargetPrincipal(ctx, repoID, t.Name)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("finding target %s: %w", t.Name, err)
		}
		if err := q.SetDriftIntervals(ctx, queries.SetDriftIntervalsParams{DriftIntervalSeconds: driftIntervalSeconds(t),
			TerraformDriftIntervalSeconds: terraformIntervalSeconds(t), ImagesDriftIntervalSeconds: imagesIntervalSeconds(t),
			BucketsDriftIntervalSeconds: bucketsIntervalSeconds(t), TargetID: targetID}); err != nil {
			return fmt.Errorf("keeping target %s's drift interval: %w", t.Name, err)
		}
		if err := q.SetServiceAccounts(ctx, delivery.ServiceAccountOf(t, slugs.RepoSlug), targetID); err != nil {
			return fmt.Errorf("keeping target %s's account: %w", t.Name, err)
		}
		labels, err := namespaceLabels(t)
		if err != nil {
			return err
		}
		if err := q.SetNamespaceLabels(ctx, labels, targetID); err != nil {
			return fmt.Errorf("keeping target %s's namespace labels: %w", t.Name, err)
		}
	}
	return nil
}

// namespaceLabels is target's namespace labels as an environment keeps them: a JSON object, empty without any.
func namespaceLabels(target code.Target) ([]byte, error) {
	labels := target.NamespaceLabels
	if labels == nil {
		labels = map[string]string{}
	}
	out, err := json.Marshal(labels)
	if err != nil {
		return nil, fmt.Errorf("writing target %s's namespace labels: %w", target.Name, err)
	}
	return out, nil
}

// targetPrincipal finds the principal of the repository's target of name, making it on the target's first delivery,
// as jobPrincipal does a job's.
func targetPrincipal(ctx context.Context, q *queries.Queries, orgID, repoID uuid.UUID, name string) (uuid.UUID, error) {
	id, err := q.TargetPrincipal(ctx, repoID, name)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return id, wrapIf(err, "finding target "+name)
	}
	if id, err = uuid.NewV7(); err != nil {
		return uuid.Nil, fmt.Errorf("making an ID: %w", err)
	}
	insertErr := savepoint(ctx, "making target "+name+"'s principal", func(ctx context.Context, q *queries.Queries) error {
		return q.InsertTarget(ctx, queries.InsertTargetParams{ID: id, Name: name, OrgID: orgID, RepoID: repoID})
	})
	var conflict *ConflictError
	if errors.As(insertErr, &conflict) {
		id, err = q.TargetPrincipal(ctx, repoID, name)
		return id, wrapIf(err, "finding target "+name)
	}
	return id, insertErr
}

// queuedDelivery is a delivery enqueue records: of kind, to env, its target's name, of commit sha (none for a
// teardown), of tag for an environment that delivers tags (the environment's own when empty), for trigger, from a
// push or started by someone, in state for reason. terraform is what a resync that
// looks at the environment's Terraform roots plans, and images what one that looks at the images it published
// copies; a teardown takes the environment's own Terraform, and a commit's delivery gets its own as it is claimed.
type queuedDelivery struct {
	env       queries.Environment
	target    string
	kind      code.DeliveryKind
	sha       string
	tag       string
	trigger   code.DeliveryTrigger
	pushID    *uuid.UUID
	startedBy *uuid.UUID
	state     code.DeliveryState
	reason    string
	terraform []byte
	images    []byte
	buckets   []byte
	// refused is whether the environment doesn't take what the delivery brings, a tag its branch doesn't reach: the
	// delivery records why, failed, and the environment and its other deliveries stay as they stand.
	refused bool
}

// looks reports whether d, a resync, is a look at its environment's Terraform roots, published images or published
// files.
func (d queuedDelivery) looks() bool {
	return d.terraform != nil || d.images != nil || d.buckets != nil
}

// enqueue numbers and records a delivery, superseding the environment's deliveries that haven't started applying. A
// commit's sets the target's annotation on the commit, failing it, and the delivery, when another principal holds it
// there. The environment turns Out of sync, or is in error when the delivery failed as it was queued (reconciling). It
// answers the delivery's number. A repository or organization being deleted gets teardowns only: another delivery there is repos.ErrNotFound.
func enqueue(ctx context.Context, q *queries.Queries, d queuedDelivery) (int64, error) {
	if d.kind != code.Teardown {
		live, err := liveRepository(ctx, q, d.env.RepoID)
		if err != nil {
			return 0, err
		}
		if !live {
			return 0, repos.ErrNotFound
		}
	}
	number, err := q.NextDeliveryNumber(ctx, d.env.RepoID)
	if err != nil {
		return 0, fmt.Errorf("numbering the delivery: %w", err)
	}
	reason := fmt.Sprintf("superseded by #%d", number)
	if !d.refused {
		if err := cancelDeliveries(ctx, q, d.env, d.target, reason, d.sha, true); err != nil {
			return 0, err
		}
	}
	if d.kind == code.DeliverCommit {
		name := code.DeliveryAnnotation(d.target)
		takenBy, err := setJobAnnotation(ctx, q, d.env.OrgID, d.env.TargetID, d.env.RepoID, d.sha, name, deliveryAnnotation(d.state, d.reason))
		switch {
		case err != nil:
			return 0, err
		case takenBy != "":
			d.state, d.reason = code.DeliveryFailed, "another principal, "+takenBy+", holds annotation "+name+" on this commit"
		}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return 0, fmt.Errorf("making an ID: %w", err)
	}
	var sha *string
	if d.kind != code.Teardown {
		sha = &d.sha
	} else {
		d.terraform = d.env.Terraform
	}
	if d.tag == "" {
		d.tag = derefString(d.env.Tag)
	}
	if err := q.InsertDelivery(ctx, queries.InsertDeliveryParams{ID: id, OrgID: d.env.OrgID, RepoID: d.env.RepoID, Number: number,
		EnvironmentID: d.env.ID, Kind: string(d.kind), Sha: sha, Tag: optional(d.tag), Trigger: string(d.trigger), PushID: d.pushID,
		State: string(d.state), Reason: d.reason, StartedBy: d.startedBy, Terraform: d.terraform, Images: d.images, Buckets: d.buckets}); err != nil {
		return 0, fmt.Errorf("queueing delivery #%d of %s: %w", number, d.target, err)
	}
	if d.refused {
		return number, nil
	}
	return number, reconciling(ctx, q, d)
}

// reconciling records on d's environment that d was queued for it: nothing but its time for a look; otherwise Out of sync, which leaves error, with the failures
// before it forgotten unless d is the next try after them; or in error at once, when d failed as it was queued, for
// what no retry changes.
func reconciling(ctx context.Context, q *queries.Queries, d queuedDelivery) error {
	var err error
	switch {
	case d.kind == code.Teardown:
		err = q.MarkOutOfSync(ctx, d.env.ID)
	case d.kind == code.Resync && d.looks():
		// A look at its Terraform roots leaves the environment as it stands until its pod reports a plan with changes,
		// and one at its images or its files until it ends.
		err = q.MarkLookQueued(ctx, queries.MarkLookQueuedParams{RunsTerraform: d.terraform != nil, CopiesImages: d.images != nil,
			PublishesFiles: d.buckets != nil, ID: d.env.ID})
	case d.state == code.DeliveryFailed:
		err = q.MarkEnvironmentError(ctx, d.reason, d.env.ID)
	default:
		err = q.StartReconciling(ctx, d.trigger != code.TriggeredByRetry, d.env.ID)
	}
	return wrapIf(err, "recording environment "+d.env.ID.String()+"'s state")
}

// cancelDeliveries cancels the environment's deliveries that haven't started applying for reason, its queued teardown
// too when teardowns is true, failing its target's annotation on each one's commit, whose branches get their status
// worked out again, unless it is sha, whose caller does that.
func cancelDeliveries(ctx context.Context, q *queries.Queries, env queries.Environment, target, reason, sha string, teardowns bool) error {
	rows, err := q.SupersedeDeliveries(ctx, reason, env.ID, teardowns)
	if err != nil {
		return fmt.Errorf("cancelling environment %s's deliveries: %w", env.ID, err)
	}
	for _, row := range rows {
		if code.DeliveryKind(row.Kind) != code.DeliverCommit || row.Sha == nil {
			continue // only a delivery of a commit reports on it
		}
		in := deliveryAnnotation(code.DeliveryCancelled, reason)
		if _, err := setJobAnnotation(ctx, q, env.OrgID, env.TargetID, env.RepoID, *row.Sha, code.DeliveryAnnotation(target), in); err != nil {
			return err
		}
		if *row.Sha != sha {
			if err := restatusAt(ctx, q, env.RepoID, *row.Sha); err != nil {
				return err
			}
		}
	}
	return nil
}

// deliveryAnnotation is what a delivery's target's annotation says of a delivery that just reached state, for reason.
func deliveryAnnotation(state code.DeliveryState, reason string) code.AnnotationInput {
	switch state {
	case code.DeliveryQueued:
		return code.AnnotationInput{Status: code.AnnotationPending, Summary: "Queued"}
	case code.DeliveryWaiting:
		return code.AnnotationInput{Status: code.AnnotationPending, Summary: capitalize(reason)}
	case code.DeliveryRendering, code.DeliveryApplying:
		// A rendering delivery's reason is what its roots are doing, where that isn't rendering.
		return code.AnnotationInput{Status: code.AnnotationInProgress, Summary: capitalize(cmp.Or(reason, string(state)))}
	case code.DeliverySucceeded:
		return code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: capitalize(reason)}
	}
	return code.AnnotationInput{Status: code.AnnotationFailed, Summary: capitalize(reason)}
}
