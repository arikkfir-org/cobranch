package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// Environments lists the repository's live environments, by target and then branch, of branch unless it is empty,
// each with its newest delivery, its URL and what it renders (code.Store).
func (s *CodeStore) Environments(ctx context.Context, repoID uuid.UUID, branch string) ([]code.Environment, error) {
	rows, err := s.db.Of(Repositories, repoID).EnvironmentsOf(ctx, repoID, branch)
	if err != nil {
		return nil, fmt.Errorf("listing the environments: %w", err)
	}
	out := make([]code.Environment, 0, len(rows))
	for _, r := range rows {
		out = append(out, environmentView(r.Environment, r.TargetName))
	}
	if err := s.withLatest(ctx, out); err != nil {
		return nil, err
	}
	if err := s.withCandidates(ctx, repoID, out); err != nil {
		return nil, err
	}
	return out, s.withPlans(ctx, repoID, out)
}

// Environment finds one of the repository's live environments with its newest delivery, its URL and what it renders,
// or repos.ErrNotFound (code.Store).
func (s *CodeStore) Environment(ctx context.Context, repoID, id uuid.UUID) (code.Environment, error) {
	row, err := s.db.Of(Repositories, repoID).EnvironmentByID(ctx, repoID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.Environment{}, repos.ErrNotFound
	}
	if err != nil {
		return code.Environment{}, fmt.Errorf("finding environment %s: %w", id, err)
	}
	out := []code.Environment{environmentView(row.Environment, row.TargetName)}
	if err := s.withLatest(ctx, out); err != nil {
		return code.Environment{}, err
	}
	if err := s.withCandidates(ctx, repoID, out); err != nil {
		return code.Environment{}, err
	}
	if err := s.withPlans(ctx, repoID, out); err != nil {
		return code.Environment{}, err
	}
	return out[0], nil
}

// withCandidates sets the merge queue's candidate of each environment of a candidate's hidden branch, for a member: a
// visitor's role may not read the candidates.
func (s *CodeStore) withCandidates(ctx context.Context, repoID uuid.UUID, envs []code.Environment) error {
	if auth.Visiting(ctx) {
		return nil
	}
	var numbers []int64
	for _, e := range envs {
		if n, ok := git.CandidateNumber(e.Branch); ok {
			numbers = append(numbers, n)
		}
	}
	candidates, err := candidatesOf(ctx, s.db.Of(Repositories, repoID).Queries, repoID, numbers)
	if err != nil {
		return err
	}
	for i := range envs {
		n, _ := git.CandidateNumber(envs[i].Branch)
		if c, ok := candidates[n]; ok {
			envs[i].Candidate = &code.CandidateRef{Number: c.Number, Branch: c.Branch}
		}
	}
	return nil
}

// withPlans sets each environment's URL, and the roots its branch's head renders for it, as a delivery of that head
// would plan them: from the default branch's targets and the branch's own /cobranch.yaml, in the namespace the
// environment keeps, which a render is given. An environment whose target is gone, whose file doesn't parse, or whose
// roots or URL don't plan, gets none of them.
func (s *CodeStore) withPlans(ctx context.Context, repoID uuid.UUID, envs []code.Environment) error {
	if len(envs) == 0 {
		return nil
	}
	main, err := mainSettings(ctx, s.db.Of(Repositories, repoID).Queries, repoID)
	if err != nil {
		return err
	}
	slugs, err := s.db.Of(Repositories, repoID).Slugs(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading the repository's slugs: %w", err)
	}
	tips := map[string]branchTip{}
	for i, e := range envs {
		target, err := delivery.Target(main.Delivery, e.Target.DisplayName)
		if err != nil {
			continue // its target is gone, and its teardown comes
		}
		tip, ok := tips[e.Branch]
		if !ok || e.Branch == "" {
			if tip, err = headOf(ctx, s.db.Of(Repositories, repoID).Queries, repoID, e.ID, e.Branch); err != nil {
				return err
			}
			tips[e.Branch] = tip
		}
		c := delivery.Context{Branch: e.Branch, Tag: tip.tag, Commit: tip.head, Repository: slugs.RepoSlug, Organization: slugs.OrgSlug}
		envs[i].URL, _ = delivery.URLFor(target, c, e.Namespace) // a URL that doesn't expand opens nothing
		target.Namespace, target.NamespaceOmitted = e.Namespace, false
		if plan, err := delivery.PlanFor(tip.roots, target, c); err == nil && tip.settingsProblem == "" {
			envs[i].Renders = rendersOf(plan)
		}
	}
	return nil
}

// rendersOf is what plan's roots render: each one's kind, and its path or the chart that isn't the commit's.
func rendersOf(plan delivery.Plan) []code.Render {
	var renders []code.Render
	for _, r := range plan.Roots {
		render := code.Render{Kind: string(r.Kind), Path: r.Path}
		if r.Chart != "" {
			render.Chart = &code.RenderChart{Name: r.Chart, Repository: r.Repository, Version: r.Version}
		}
		renders = append(renders, render)
	}
	return renders
}

// EnvironmentObjects lists what a live environment holds, in order, or repos.ErrNotFound without it (code.Store).
func (s *CodeStore) EnvironmentObjects(ctx context.Context, repoID, environmentID uuid.UUID) ([]code.EnvironmentObject, error) {
	if _, err := s.db.Of(Repositories, repoID).EnvironmentByID(ctx, repoID, environmentID); errors.Is(err, pgx.ErrNoRows) {
		return nil, repos.ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("finding environment %s: %w", environmentID, err)
	}
	rows, err := s.db.Of(Repositories, repoID).InventoryOf(ctx, environmentID)
	if err != nil {
		return nil, fmt.Errorf("listing environment %s's objects: %w", environmentID, err)
	}
	out := make([]code.EnvironmentObject, 0, len(rows))
	for _, r := range rows {
		o := code.EnvironmentObject{Group: r.ApiGroup, Version: r.Version, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name,
			Health: code.Health(r.Health), Message: r.Message, Ready: r.Readiness, CreatedAt: r.CreatedAt, Root: r.Root}
		if r.DeliveryNumber != nil {
			o.DeliveryNumber = *r.DeliveryNumber
		}
		out = append(out, o)
	}
	return out, nil
}

// DeliveryTargets lists the targets of the default branch's /cobranch.yaml, in its order (code.Store).
func (s *CodeStore) DeliveryTargets(ctx context.Context, repoID uuid.UUID) ([]code.Target, error) {
	main, err := mainSettings(ctx, s.db.Of(Repositories, repoID).Queries, repoID)
	if err != nil {
		return nil, err
	}
	return main.Delivery.Targets, nil
}

// ClusterSecrets finds those of ids that are secrets of the repository's organization (code.Store).
func (s *CodeStore) ClusterSecrets(ctx context.Context, repoID uuid.UUID, ids []uuid.UUID) ([]code.ClusterSecret, error) {
	rows, err := s.db.Of(Repositories, repoID).ClusterSecrets(ctx, repoID, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the clusters' secrets: %w", err)
	}
	out := make([]code.ClusterSecret, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.ClusterSecret{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, Name: r.Name})
	}
	return out, nil
}

// withLatest sets each environment's newest delivery.
func (s *CodeStore) withLatest(ctx context.Context, envs []code.Environment) error {
	if len(envs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(envs))
	for i, e := range envs {
		ids[i] = e.ID
	}
	rows, err := s.db.OfAny(Environments, ids).LatestDeliveries(ctx, ids)
	if err != nil {
		return fmt.Errorf("finding the environments' deliveries: %w", err)
	}
	latest := make(map[uuid.UUID]code.Delivery, len(rows))
	for _, r := range rows {
		latest[r.Delivery.EnvironmentID] = deliveryView(r.Delivery, r.TargetName, r.Branch, r.StartedByName, r.StartedByUsername, r.Subject)
	}
	for i := range envs {
		if d, ok := latest[envs[i].ID]; ok {
			envs[i].Latest = &d
		}
	}
	return nil
}

// Deliveries lists at most limit of a live environment's deliveries of kinds (every kind when it is empty), newest
// first, numbered before before (0 for the newest), or repos.ErrNotFound without it (code.Store).
func (s *CodeStore) Deliveries(ctx context.Context, repoID, environmentID uuid.UUID, kinds []code.DeliveryKind, before int64,
	limit int) ([]code.Delivery, error) {
	if _, err := s.db.Of(Repositories, repoID).EnvironmentByID(ctx, repoID, environmentID); errors.Is(err, pgx.ErrNoRows) {
		return nil, repos.ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("finding environment %s: %w", environmentID, err)
	}
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	rows, err := s.db.Of(Repositories, repoID).DeliveriesOf(ctx, queries.DeliveriesOfParams{EnvironmentID: environmentID, Before: before, Kinds: names, Lim: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("listing the deliveries: %w", err)
	}
	out := make([]code.Delivery, 0, len(rows))
	for _, r := range rows {
		out = append(out, deliveryView(r.Delivery, r.TargetName, r.Branch, r.StartedByName, r.StartedByUsername, r.Subject))
	}
	return out, nil
}

// ArchivedBranchDeliveries lists at most limit of an archived branch's deliveries of kinds (every kind when it is
// empty), newest first, numbered before before (0 for the newest): those of its name's environments, torn down or not,
// queued since its creation and before another branch took the name; none for an ID no archived branch of the
// repository has (code.Store).
func (s *CodeStore) ArchivedBranchDeliveries(ctx context.Context, repoID, branchID uuid.UUID, kinds []code.DeliveryKind, before int64,
	limit int) ([]code.Delivery, error) {
	names := make([]string, len(kinds))
	for i, k := range kinds {
		names[i] = string(k)
	}
	rows, err := s.db.Of(Repositories, repoID).ArchivedBranchDeliveries(ctx, queries.ArchivedBranchDeliveriesParams{RepoID: repoID, BranchID: branchID,
		Before: before, Kinds: names, Lim: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("listing archived branch %s's deliveries: %w", branchID, err)
	}
	out := make([]code.Delivery, 0, len(rows))
	for _, r := range rows {
		out = append(out, deliveryView(r.Delivery, r.TargetName, r.Branch, r.StartedByName, r.StartedByUsername, r.Subject))
	}
	return out, nil
}

// Delivery finds one of the repository's deliveries by number, or repos.ErrNotFound (code.Store).
func (s *CodeStore) Delivery(ctx context.Context, repoID uuid.UUID, number int64) (code.Delivery, error) {
	row, err := s.db.Of(Repositories, repoID).DeliveryByNumber(ctx, repoID, number)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.Delivery{}, repos.ErrNotFound
	}
	if err != nil {
		return code.Delivery{}, fmt.Errorf("finding delivery #%d: %w", number, err)
	}
	return deliveryView(row.Delivery, row.TargetName, row.Branch, row.StartedByName, row.StartedByUsername, row.Subject), nil
}

// DeliveryRoots lists the roots of the repository's delivery with the number, in the order it planned them
// (code.EnvironmentStore).
func (s *CodeStore) DeliveryRoots(ctx context.Context, repoID uuid.UUID, number int64) ([]code.DeliveryRoot, error) {
	rows, err := s.db.Of(Repositories, repoID).DeliveryRootsByNumber(ctx, repoID, number)
	if err != nil {
		return nil, fmt.Errorf("listing delivery #%d's roots: %w", number, err)
	}
	roots := make([]code.DeliveryRoot, 0, len(rows))
	for _, r := range rows {
		release, err := deliveryRelease(r.ReleaseName, r.ReleaseNamespace, r.Dropped, r.Report)
		if err != nil {
			return nil, fmt.Errorf("reading delivery #%d's root %s: %w", number, r.Name, err)
		}
		root := code.DeliveryRoot{ID: r.ID, OrgID: r.OrgID, Name: r.Name, Kind: code.DeliveryRootKind(r.Kind),
			DependsOn: r.DependsOn, State: code.DeliveryRootState(r.State), Reason: r.Reason, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
			Release: release}
		if err := json.Unmarshal(r.Objects, &root.Objects); err != nil {
			return nil, fmt.Errorf("reading the objects of delivery #%d's root %s: %w", number, r.Name, err)
		}
		if root.State == code.RootWaiting || root.State == code.RootRunning {
			// One that ended keeps what its last start failed with, and it is no problem of its any more.
			root.StartProblem = startProblem(r.Reason, r.StartFailedAt, r.StartAttemptCount, r.StartRetryAt, r.StartStalledAt)
		}
		roots = append(roots, root)
	}
	return roots, nil
}

// Redeliver queues, for actor, a delivery of the head of a live environment's branch, superseding its deliveries
// that haven't started applying, in one transaction that acts for actor and appends event delivery.redelivered
// (code.Store).
func (s *CodeStore) Redeliver(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Delivery, error) {
	var number int64
	err := s.db.Of(Repositories, repoID).Transact(ctx, "redelivering", actor, func(ctx context.Context, q *queries.Queries) error {
		row, err := environmentForUpdate(ctx, q, repoID, environmentID)
		if err != nil {
			return err
		}
		if row.Environment.Paused {
			return code.ErrEnvironmentPaused
		}
		if number, err = redeliver(ctx, q, row, actor); err != nil {
			return err
		}
		return orgEvent(ctx, q, &row.Environment.OrgID, actor, "delivery.redelivered", environmentID,
			map[string]any{"repo": repoID, "number": number})
	})
	if err != nil {
		return code.Delivery{}, err
	}
	return s.Delivery(ctx, repoID, number)
}

// PauseEnvironment pauses a live environment for actor, cancelling its deliveries that haven't started applying but its
// teardown, in one transaction that acts for actor and appends event environment.paused (code.Store).
func (s *CodeStore) PauseEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Environment, error) {
	err := s.db.Of(Repositories, repoID).Transact(ctx, "pausing the environment", actor, func(ctx context.Context, q *queries.Queries) error {
		row, err := environmentForUpdate(ctx, q, repoID, environmentID)
		if err != nil {
			return err
		}
		env := row.Environment
		if env.Paused {
			return code.ErrEnvironmentPaused
		}
		if err := q.SetEnvironmentPaused(ctx, true, env.ID); err != nil {
			return fmt.Errorf("pausing environment %s: %w", env.ID, err)
		}
		name, err := q.PrincipalName(ctx, actor)
		if err != nil {
			return fmt.Errorf("naming who pauses: %w", err)
		}
		// A teardown still runs: pausing holds back what the branch delivers, and the branch is gone.
		if err := cancelDeliveries(ctx, q, env, row.TargetName, "paused by "+name, "", false); err != nil {
			return err
		}
		return orgEvent(ctx, q, &env.OrgID, actor, "environment.paused", env.ID, map[string]any{"repo": repoID})
	})
	if err != nil {
		return code.Environment{}, err
	}
	return s.Environment(ctx, repoID, environmentID)
}

// ResumeEnvironment resumes a paused environment for actor and queues a delivery of its branch's head, in one
// transaction that acts for actor and appends event environment.resumed (code.Store).
func (s *CodeStore) ResumeEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Environment, error) {
	err := s.db.Of(Repositories, repoID).Transact(ctx, "resuming the environment", actor, func(ctx context.Context, q *queries.Queries) error {
		row, err := environmentForUpdate(ctx, q, repoID, environmentID)
		if err != nil {
			return err
		}
		if !row.Environment.Paused {
			return code.ErrEnvironmentNotPaused
		}
		if err := q.SetEnvironmentPaused(ctx, false, environmentID); err != nil {
			return fmt.Errorf("resuming environment %s: %w", environmentID, err)
		}
		number, err := deliverHead(ctx, q, row, &actor, code.TriggeredByResume)
		if err != nil {
			return err
		}
		return orgEvent(ctx, q, &row.Environment.OrgID, actor, "environment.resumed", environmentID,
			map[string]any{"repo": repoID, "number": number})
	})
	if err != nil {
		return code.Environment{}, err
	}
	return s.Environment(ctx, repoID, environmentID)
}

// StartDelivery queues a waiting delivery for actor, in one transaction that acts for actor and appends event
// delivery.started; its target's annotation stays Pending, now Queued (code.Store).
func (s *CodeStore) StartDelivery(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Delivery, error) {
	err := s.db.Of(Repositories, repoID).Transact(ctx, "starting the delivery", actor, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.DeliveryForUpdate(ctx, repoID, number)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("finding delivery #%d: %w", number, err)
		}
		d := row.Delivery
		if code.DeliveryState(d.State) != code.DeliveryWaiting || d.Sha == nil {
			return code.ErrDeliveryNotWaiting
		}
		if err := q.StartWaitingDelivery(ctx, &actor, d.ID); err != nil {
			return fmt.Errorf("starting delivery #%d: %w", number, err)
		}
		in := deliveryAnnotation(code.DeliveryQueued, "")
		if _, err := setJobAnnotation(ctx, q, d.OrgID, row.TargetID, repoID, *d.Sha, code.DeliveryAnnotation(row.TargetName), in); err != nil {
			return err
		}
		return orgEvent(ctx, q, &d.OrgID, actor, "delivery.started", d.ID, map[string]any{"repo": repoID, "number": number})
	})
	if err != nil {
		return code.Delivery{}, err
	}
	return s.Delivery(ctx, repoID, number)
}

// deliverHead queues, for actor, or for nobody when the schedule tries again, a delivery of the head of the environment's branch,
// or of the tag it was last given, superseding every one of its
// deliveries that hasn't started applying, and works out the status of the branches at the head again; it answers the
// delivery's number. A head whose /cobranch.yaml doesn't parse fails its delivery with the file's error, as a push
// of it does. A branch that is gone is repos.ErrNotFound. Its caller holds the repository's delivery queue, as
// environmentForUpdate takes it, which a push takes to queue its deliveries, not to move the head: the head may be one whose push is yet to be processed, and its delivery waits for that (awaitJobs).
func deliverHead(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow, actor *uuid.UUID, trigger code.DeliveryTrigger) (int64, error) {
	env := row.Environment
	head, err := headOf(ctx, q, env.RepoID, env.ID, derefString(env.Branch))
	if err != nil {
		return 0, err
	}
	if head.head == "" {
		return 0, repos.ErrNotFound
	}
	state, reason := code.DeliveryQueued, ""
	if head.settingsProblem != "" {
		state, reason = code.DeliveryFailed, head.settingsProblem
	}
	number, err := enqueue(ctx, q, queuedDelivery{env: env, target: row.TargetName, kind: code.DeliverCommit, sha: head.head, trigger: trigger,
		startedBy: actor, state: state, reason: reason})
	if err != nil {
		return 0, err
	}
	return number, restatusAt(ctx, q, env.RepoID, head.head)
}

// redeliver queues, for actor, a delivery of the head of the branch of row's environment, or its teardown when the
// environment has no branch to deliver any more: one whose teardown's destroy failed midway waits for this.
func redeliver(ctx context.Context, q *queries.Queries, row queries.EnvironmentForUpdateRow, actor uuid.UUID) (int64, error) {
	wanted, err := stillWanted(ctx, q, row, true)
	if err != nil {
		return 0, err
	}
	if wanted {
		return deliverHead(ctx, q, row, &actor, code.TriggeredByRedeliver)
	}
	return enqueue(ctx, q, queuedDelivery{env: row.Environment, target: row.TargetName, kind: code.Teardown, trigger: code.TriggeredByRedeliver,
		startedBy: &actor, state: code.DeliveryQueued})
}

// environmentForUpdate finds a live environment and locks it, or answers repos.ErrNotFound. It first takes the
// repository's delivery queue, as a push that delivers does before it locks a branch or reads the environment, so a
// redeliver, pause or resume waits for a push that is queueing and the push for it: neither acts on what the other is
// changing, and both lock the queue before the environment and the branches.
func environmentForUpdate(ctx context.Context, q *queries.Queries, repoID, id uuid.UUID) (queries.EnvironmentForUpdateRow, error) {
	if err := q.LockDeliveryQueue(ctx, repoID); err != nil {
		return queries.EnvironmentForUpdateRow{}, fmt.Errorf("locking the repository's deliveries: %w", err)
	}
	row, err := q.EnvironmentForUpdate(ctx, repoID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, repos.ErrNotFound
	}
	if err != nil {
		return row, fmt.Errorf("finding environment %s: %w", id, err)
	}
	return row, nil
}

// environmentView is the domain's view of an environments row, its target named target.
func environmentView(e queries.Environment, target string) code.Environment {
	sync := code.Sync(e.SyncStatus)
	out := code.Environment{ID: e.ID, Target: code.Principal{ID: e.TargetID, DisplayName: target}, Branch: derefString(e.Branch), Tag: derefString(e.Tag),
		ClusterSecretID: e.ClusterSecretID, Namespace: e.Namespace, SyncedAt: e.SyncedAt, Sync: sync, State: code.StateOf(sync, e.Paused),
		RetryAt: e.RetryAt, ObservedAt: e.ObservedAt, Health: code.Health(e.Health), Paused: e.Paused, DryRun: e.DryRun,
		CreatedAt: e.CreatedAt, Version: e.Version}
	if sync == code.SyncError {
		// Whoever reads Sync alone reads an environment that isn't in sync.
		out.Sync = code.OutOfSync
	}
	if sync != code.Synced {
		out.FailureReason = e.FailureReason
	}
	if e.Revision != nil {
		out.Revision = *e.Revision
	}
	return out
}

// deliveryView is the domain's view of a deliveries row, of target's environment of branch, started by who startedBy
// and startedByUsername name, if anyone, delivering a commit of subject.
func deliveryView(d queries.Delivery, target string, branch, startedBy, startedByUsername *string, subject string) code.Delivery {
	out := code.Delivery{ID: d.ID, Number: d.Number, EnvironmentID: d.EnvironmentID, Target: target, Branch: derefString(branch), Tag: derefString(d.Tag),
		Subject: subject, Kind: code.DeliveryKind(d.Kind), Trigger: code.DeliveryTrigger(d.Trigger), PushID: d.PushID,
		State: code.DeliveryState(d.State), Reason: d.Reason, StartedBy: principalOf(d.StartedBy, startedBy, startedByUsername),
		QueuedAt: d.QueuedAt, StartedAt: d.StartedAt, EndedAt: d.EndedAt, Version: d.Version, DryRun: d.DryRun,
		StartProblem: startProblem(d.Reason, d.StartFailedAt, d.StartAttemptCount, d.LeaseUntil, d.StartStalledAt)}
	if d.Sha != nil {
		out.SHA = *d.Sha
	}
	return out
}

// KeepRender keeps a rendering delivery's render, once, or with root that of the one of its roots root names
// (code.EnvironmentStore).
func (s *CodeStore) KeepRender(ctx context.Context, deliveryID uuid.UUID, root string, manifests []byte) error {
	keep := func() (int64, error) {
		return s.db.Of(Deliveries, deliveryID).InsertDeliveryRender(ctx, manifests, deliveryID)
	}
	if root != "" {
		keep = func() (int64, error) {
			return s.db.Of(Deliveries, deliveryID).KeepRootRender(ctx, manifests, deliveryID, root)
		}
	}
	keptCount, err := keep()
	switch {
	case err != nil:
		return fmt.Errorf("keeping delivery %s's render: %w", deliveryID, err)
	case keptCount == 0:
		return code.ErrDeliveryNotRendering
	}
	return nil
}
