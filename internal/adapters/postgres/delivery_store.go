package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
)

// DeliveryStore keeps the deliveries the controller delivers (db/migrations/00029_environments.sql), their tokens,
// renders and the environments' inventories (db/migrations/00045_delivery_controller.sql): deliverer.Store on
// PostgreSQL. What it changes is Cobranch's own doing, which names nobody; each change of a delivery's state sets its
// target's annotation on its commit to match, as the target, in the same transaction.
type DeliveryStore struct {
	db *DB
	// backoff is how an environment's failed delivery is tried again.
	backoff deliverer.Backoff
}

// NewDeliveryStore returns the deliveries' store on pool's database, which has a failed delivery tried again as
// backoff says.
func NewDeliveryStore(pool *pgxpool.Pool, backoff deliverer.Backoff) *DeliveryStore {
	return &DeliveryStore{db: newDB(pool), backoff: backoff}
}

// failed records on an environment that its delivery deliveryID failed for reason: its next try is due after the
// backoff's delay, or it is in error once the backoff's retries are spent, and at once when the delivery left a
// Terraform root partway through its apply, which may have changed part of what the root manages: a person reads why
// before anything tries again.
func (s *DeliveryStore) failed(ctx context.Context, q *queries.Queries, environmentID, deliveryID uuid.UUID, reason string) error {
	applyLeft, err := q.TerraformApplyLeft(ctx, deliveryID)
	if err != nil {
		return fmt.Errorf("reading delivery %s's Terraform roots: %w", deliveryID, err)
	}
	if applyLeft {
		return wrapIf(q.MarkEnvironmentError(ctx, reason, environmentID), "recording environment "+environmentID.String()+"'s failed apply")
	}
	err = q.FailEnvironment(ctx, queries.FailEnvironmentParams{Reason: reason, RetryCount: int32(min(s.backoff.Retries, math.MaxInt32)),
		InitialSeconds: s.backoff.Initial.Seconds(), ID: environmentID})
	return wrapIf(err, "recording environment "+environmentID.String()+"'s failed delivery")
}

var _ deliverer.Store = (*DeliveryStore)(nil)

// deliveryTarget is a delivery whose state just changed: what its target's annotation needs.
type deliveryTarget struct {
	OrgID, RepoID uuid.UUID
	Sha           string
	TargetID      uuid.UUID
	TargetName    string
}

// annotate sets the delivery's target's annotation on its commit to in, as the target, and works out the status of
// the branches there again. Another principal holding the annotation changes nothing: the delivery failed as it was
// queued then. A teardown has no commit to annotate.
func annotate(ctx context.Context, q *queries.Queries, d deliveryTarget, in code.AnnotationInput) error {
	if d.Sha == "" {
		return nil
	}
	if _, err := setJobAnnotation(ctx, q, d.OrgID, d.TargetID, d.RepoID, d.Sha, code.DeliveryAnnotation(d.TargetName), in); err != nil {
		return err
	}
	return restatusAt(ctx, q, d.RepoID, d.Sha)
}

// terraformOf reads what a delivery, or an environment, keeps of Terraform: nil without any.
func terraformOf(encoded []byte) (*deliverer.Terraform, error) {
	if encoded == nil {
		return nil, nil
	}
	var t deliverer.Terraform
	if err := json.Unmarshal(encoded, &t); err != nil {
		return nil, fmt.Errorf("decoding Terraform roots: %w", err)
	}
	return &t, nil
}

// Token records one of the delivery's tokens by its hash and hint, until expiresAt, for the pod of its root rootID;
// uuid.Nil records one of no root's, which no cluster route serves (deliverer.Store).
func (s *DeliveryStore) Token(ctx context.Context, deliveryID, rootID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error {
	var root *uuid.UUID
	if rootID != uuid.Nil {
		root = &rootID
	}
	err := s.db.Everywhere(controllerQueues).InsertDeliveryToken(ctx, queries.InsertDeliveryTokenParams{DeliveryID: deliveryID, RootID: root,
		TokenHash: hash, Hint: hint, ExpiresAt: expiresAt})
	return wrapIf(err, "recording delivery "+deliveryID.String()+"'s token")
}

// Route finds the Helm root that runs whose pod holds the token with hash tokenHash, and its environment
// (deliverer.Store).
func (s *DeliveryStore) Route(ctx context.Context, tokenHash []byte) (deliverer.Route, bool, error) {
	row, err := s.db.Everywhere(authenticating).ClusterRouteByTokenHash(ctx, tokenHash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return deliverer.Route{}, false, nil
	case err != nil:
		return deliverer.Route{}, false, fmt.Errorf("finding the root of a token: %w", err)
	}
	return deliverer.Route{RootID: row.RootID, DeliveryID: row.DeliveryID, Root: row.RootName, Deadline: row.ExpiresAt,
		Environment: deliverer.Environment{ID: row.EnvironmentID, OrgID: row.OrgID, RepoID: row.RepoID, TargetID: row.TargetID,
			Target: row.TargetName, Cluster: row.ClusterSecretID, Namespace: row.Namespace, ServiceAccount: row.ServiceAccount}}, true, nil
}

// RouteOpen reports whether organization orgID's Helm root rootID still runs (deliverer.Store).
func (s *DeliveryStore) RouteOpen(ctx context.Context, orgID, rootID uuid.UUID) (bool, error) {
	open, err := s.db.In(orgID).ClusterRouteOpen(ctx, rootID)
	if err != nil {
		return false, fmt.Errorf("checking that root %s runs: %w", rootID, err)
	}
	return open, nil
}

// MoveToOwnCluster has an environment that delivers through a cluster secret deliver into the installation's own
// cluster from now on, in the namespace it has (deliverer.Store).
func (s *DeliveryStore) MoveToOwnCluster(ctx context.Context, environmentID uuid.UUID) (string, error) {
	refusal := ""
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "moving an environment to the installation's cluster", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		env, err := q.EnvironmentNamespace(ctx, environmentID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && env.ClusterSecretID == nil) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading environment %s's cluster: %w", environmentID, err)
		}
		// An environment of Terraform roots alone has no namespace, and shares none.
		err = pgx.ErrNoRows
		if env.Namespace != "" {
			_, err = q.NamespaceHolder(ctx, nil, env.Namespace)
		}
		switch {
		case err == nil:
			refusal = "Namespace " + env.Namespace + " is another environment's in this installation's cluster"
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("finding who holds namespace %s: %w", env.Namespace, err)
		}
		_, err = q.ForgetEnvironmentCluster(ctx, environmentID)
		return wrapIf(err, "forgetting environment "+environmentID.String()+"'s cluster secret")
	})
	return refusal, err
}

// MarkRendering marks a queued delivery rendering and, for a delivery of a commit, its target's annotation In
// progress (deliverer.Store).
func (s *DeliveryStore) MarkRendering(ctx context.Context, deliveryID uuid.UUID) (bool, error) {
	marked := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "marking the delivery rendering", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.MarkDeliveryRendering(ctx, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("marking delivery %s rendering: %w", deliveryID, err)
		}
		marked = true
		return annotate(ctx, q, deliveryTarget(row), deliveryAnnotation(code.DeliveryRendering, ""))
	})
	return marked, err
}

// SayDoing says what a rendering delivery's roots are doing, on the delivery and, for a delivery of a commit, on
// its target's annotation (deliverer.Store).
func (s *DeliveryStore) SayDoing(ctx context.Context, deliveryID uuid.UUID, doing string) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "saying what the delivery's roots are doing", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.SayDeliveryDoing(ctx, doing, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("saying what delivery %s's roots are doing: %w", deliveryID, err)
		}
		return annotate(ctx, q, deliveryTarget(row), deliveryAnnotation(code.DeliveryRendering, doing))
	})
}

// MarkDeleting marks a queued teardown deleting (deliverer.Store).
func (s *DeliveryStore) MarkDeleting(ctx context.Context, deliveryID uuid.UUID) (bool, error) {
	n, err := s.db.Everywhere(controllerQueues).MarkDeliveryDeleting(ctx, deliveryID)
	if err != nil {
		return false, fmt.Errorf("marking teardown %s deleting: %w", deliveryID, err)
	}
	return n > 0, nil
}

// Working lists the deliveries that render, those whose apply a controller left, and the teardowns no controller holds
// (deliverer.Store).
func (s *DeliveryStore) Working(ctx context.Context) ([]deliverer.Working, error) {
	rows, err := s.db.Everywhere(controllerQueues).WorkingDeliveries(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the deliveries that render and apply: %w", err)
	}
	out := make([]deliverer.Working, 0, len(rows))
	for _, r := range rows {
		out = append(out, deliverer.Working{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, Number: r.Number, Kind: code.DeliveryKind(r.Kind),
			State: code.DeliveryState(r.State), StartedAt: r.StartedAt, Rendered: r.Rendered, Terraform: r.RunsTerraform, Images: r.CopiesImages, Buckets: r.PublishesFiles,
			Namespace:    r.Namespace,
			RootsPlanned: r.RootsPlanned})
	}
	return out, nil
}

// TakeApply marks a delivery that rendered, a queued resync, or a delivery whose apply a controller left, applying until
// leaseUntil and, for a commit's, its target's annotation to match, and answers its render and what its environment
// holds (deliverer.Store).
func (s *DeliveryStore) TakeApply(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Apply, bool, error) {
	var a deliverer.Apply
	taken := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "taking the delivery's apply", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.TakeDeliveryApply(ctx, leaseUntil, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("taking delivery %s's apply: %w", deliveryID, err)
		}
		kind := code.DeliveryKind(row.Kind)
		manifests, rendered, err := renderOf(ctx, q, kind, deliveryID, row.EnvironmentID)
		if err != nil {
			return err
		}
		inventory, err := objectsOf(ctx, q, row.EnvironmentID)
		if err != nil {
			return err
		}
		var labels map[string]string
		if err := json.Unmarshal(row.NamespaceLabels, &labels); err != nil {
			return fmt.Errorf("reading environment %s's namespace labels: %w", row.EnvironmentID, err)
		}
		a = deliverer.Apply{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, EnvironmentID: row.EnvironmentID, TargetID: row.TargetID,
			Number: row.Number, Kind: kind, Target: row.TargetName, SHA: row.Sha, Namespace: row.Namespace, NamespaceLabels: labels, ServiceAccount: row.ServiceAccount,
			Cluster: row.ClusterSecretID, Revision: derefString(row.Revision), Health: code.Health(row.EnvironmentHealth), Manifests: manifests, Rendered: rendered,
			Inventory: inventory, DryRun: row.DryRun}
		if err := addReleases(ctx, q, &a); err != nil {
			return err
		}
		taken = true
		if kind != code.DeliverCommit {
			return nil
		}
		return annotate(ctx, q, deliveryTarget{OrgID: row.OrgID, RepoID: row.RepoID, Sha: row.Sha, TargetID: row.TargetID, TargetName: row.TargetName},
			deliveryAnnotation(code.DeliveryApplying, ""))
	})
	return a, taken, err
}

// addReleases adds to a the Helm releases its environment holds and, when a is dry, what its Terraform roots, its
// image roots, its bucket roots and its Helm roots' releases would change.
func addReleases(ctx context.Context, q *queries.Queries, a *deliverer.Apply) error {
	var err error
	if a.Releases, err = releasesOf(ctx, q, a.EnvironmentID); err != nil || !a.DryRun {
		return err
	}
	if a.PlannedTerraformRoots, err = q.PlannedTerraformRoots(ctx, a.ID); err != nil {
		return fmt.Errorf("listing delivery %s's Terraform roots that would change: %w", a.ID, err)
	}
	if a.ImageChanges, _, err = imageDrift(ctx, q, a.ID); err != nil {
		return err
	}
	reports, err := bucketReports(ctx, q, a.ID)
	if err != nil {
		return err
	}
	a.BucketChanges = deliverer.BucketDrift(reports)
	a.ReleaseChanges, err = releaseChanges(ctx, q, a.ID)
	return err
}

// imageDrift lists how the tags of a delivery's image roots differ from the images they should hold, as its pods
// reported them (deliverer.ImageDrift), and whether any still lacks its image, its pod having only looked: none for
// a delivery without image roots.
func imageDrift(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID) (differences []string, pending bool, err error) {
	rows, err := q.ImageRoots(ctx, deliveryID)
	if err != nil {
		return nil, false, fmt.Errorf("listing delivery %s's image roots: %w", deliveryID, err)
	}
	reports := make([]code.ImageRootReport, 0, len(rows))
	for _, row := range rows {
		report := code.ImageRootReport{Name: row.Name, State: code.ImageRootState(row.State)}
		if err := json.Unmarshal(row.Destinations, &report.Destinations); err != nil {
			return nil, false, fmt.Errorf("decoding image root %s's destinations: %w", row.Name, err)
		}
		pending = pending || report.State == code.ImagePending
		reports = append(reports, report)
	}
	return deliverer.ImageDrift(reports), pending, nil
}

// renderOf is what a delivery of kind applies: its own render, or for a resync its environment's last delivery of a
// commit to succeed; false when a resync finds none.
func renderOf(ctx context.Context, q *queries.Queries, kind code.DeliveryKind, deliveryID, environmentID uuid.UUID) ([]byte, bool, error) {
	if kind != code.Resync {
		manifests, err := q.DeliveryRender(ctx, deliveryID)
		if err != nil {
			return nil, false, fmt.Errorf("reading delivery %s's render: %w", deliveryID, err)
		}
		return manifests, true, nil
	}
	manifests, err := q.LastRender(ctx, environmentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading environment %s's last render: %w", environmentID, err)
	}
	return manifests, true, nil
}

// startRecord starts Record's transaction: it deletes the delivery's token. For a commit's delivery that succeeded, it
// first takes the repository's delivery queue, as a push does before it locks a branch, since the delivery records
// merges (deliverOnSuccess).
func startRecord(ctx context.Context, q *queries.Queries, o deliverer.Outcome) error {
	a := o.Apply
	if a.Kind == code.DeliverCommit && o.State == code.DeliverySucceeded {
		if err := q.LockDeliveryQueue(ctx, a.RepoID); err != nil {
			return fmt.Errorf("locking the repository's deliveries: %w", err)
		}
	}
	if err := q.DeleteDeliveryToken(ctx, a.ID); err != nil {
		return fmt.Errorf("deleting delivery %s's token: %w", a.ID, err)
	}
	return nil
}

// deliverOnSuccess records the merges of the repository that a commit's delivery delivered, when the delivery
// succeeded (deliverMerges).
func deliverOnSuccess(ctx context.Context, q *queries.Queries, state code.DeliveryState, repoID uuid.UUID) error {
	if state != code.DeliverySucceeded {
		return nil
	}
	_, err := deliverMerges(ctx, q, repoID)
	return err
}

// Record records how an apply ended, in one transaction: the delivery's end and its token's; the environment's
// inventory; for one that succeeded the environment's revision, health and sync, and for one that failed its failure (failed);
// and, for a commit's, the target's annotation (deliverer.Store). A delivery that ended already, as another controller took its apply
// when its lease lapsed, records nothing more: the environment's inventory may be a newer delivery's by then.
// A commit's delivery that succeeded also records the merges it delivered (deliverMerges).
func (s *DeliveryStore) Record(ctx context.Context, o deliverer.Outcome) error {
	a := o.Apply
	return s.db.Everywhere(controllerQueues).Transact(ctx, "recording the delivery's apply", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := startRecord(ctx, q, o); err != nil {
			return err
		}
		row, err := q.FinishDelivery(ctx, string(o.State), o.Reason, a.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("ending delivery %s: %w", a.ID, err)
		}
		if err := setInventory(ctx, q, a.EnvironmentID, a.ID, o.Inventory); err != nil {
			return err
		}
		if err := addPruned(ctx, q, a.ID, o.Pruned); err != nil {
			return err
		}
		if o.State == code.DeliverySucceeded {
			err = q.SetEnvironmentDelivered(ctx, queries.SetEnvironmentDeliveredParams{Revision: a.SHA, Health: string(o.Health),
				DryRun: a.DryRun, DeliveryID: a.ID, TerraformDrifted: o.TerraformDrifted, KubernetesDrifted: o.KubernetesDrifted,
				ImagesDrifted: o.ImagesDrifted, BucketsDrifted: o.BucketsDrifted, ID: a.EnvironmentID})
		} else {
			err = s.failed(ctx, q, a.EnvironmentID, a.ID, o.Reason)
		}
		if err != nil {
			return fmt.Errorf("recording environment %s's delivery: %w", a.EnvironmentID, err)
		}
		if a.Kind != code.DeliverCommit {
			return nil
		}
		if err := deliverOnSuccess(ctx, q, o.State, row.RepoID); err != nil {
			return err
		}
		return annotate(ctx, q, deliveryTarget{OrgID: row.OrgID, RepoID: row.RepoID, Sha: row.Sha, TargetID: row.TargetID, TargetName: row.TargetName}, o.Report)
	})
}

// TakeTeardown holds a teardown that deletes until leaseUntil, once no controller holds it, and answers what its
// environment holds and its roots, in the order it takes them apart, which it plans the first time
// (deliverer.Store).
func (s *DeliveryStore) TakeTeardown(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Teardown, bool, error) {
	var t deliverer.Teardown
	taken := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "taking the teardown", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		row, err := q.TakeTeardown(ctx, leaseUntil, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("taking teardown %s: %w", deliveryID, err)
		}
		env := deliverer.Environment{ID: row.EnvironmentID, OrgID: row.OrgID, RepoID: row.RepoID, TargetID: row.TargetID, Target: row.TargetName,
			Cluster: row.ClusterSecretID, Namespace: row.Namespace, ServiceAccount: row.ServiceAccount}
		t = deliverer.Teardown{ID: row.ID, OrgID: row.OrgID, RepoID: row.RepoID, Number: row.Number, Environment: env, StartedAt: row.StartedAt,
			Branch: derefString(row.Branch), Tag: derefString(row.Tag), OrgSlug: row.OrgSlug, RepoSlug: row.RepoSlug}
		if err := addHoldings(ctx, q, &t, row.Terraform); err != nil {
			return err
		}
		if !row.RootsPlanned {
			if err := planTeardown(ctx, q, t); err != nil {
				return err
			}
		}
		if t.Roots, err = rootsOf(ctx, q, deliveryID); err != nil {
			return err
		}
		taken = true
		return nil
	})
	return t, taken, err
}

// addHoldings adds to t what its environment holds, which its teardown takes apart: its objects, its Terraform roots
// as terraform records them, and its Helm releases; none, and no namespace, for an environment in dry mode, which
// applied nothing.
func addHoldings(ctx context.Context, q *queries.Queries, t *deliverer.Teardown, terraform []byte) error {
	envID := t.Environment.ID
	dry, err := q.EnvironmentDryRun(ctx, envID)
	if err != nil {
		return fmt.Errorf("reading environment %s: %w", envID, err)
	}
	if dry {
		t.Environment.Namespace = ""
		return nil
	}
	if t.Inventory, err = objectsOf(ctx, q, envID); err != nil {
		return err
	}
	if t.Terraform, err = terraformOf(terraform); err != nil {
		return fmt.Errorf("reading teardown %s's Terraform roots: %w", t.ID, err)
	}
	t.Releases, err = releasesOf(ctx, q, envID)
	return err
}

// LookAgain holds a teardown that deletes until at (deliverer.Store).
func (s *DeliveryStore) LookAgain(ctx context.Context, deliveryID uuid.UUID, at time.Time) error {
	return wrapIf(s.db.Everywhere(controllerQueues).LeaseTeardown(ctx, at, deliveryID), "holding teardown "+deliveryID.String())
}

// EndTeardown ends a teardown in state with reason, in one transaction that holds the repository's delivery queue
// (deliverer.Store). One that succeeded ends its environment, keeping its last inventory as its history, unless a newer
// delivery of it waits, as its branch came back: that environment then holds nothing and has no revision. Holding the
// queue, it sees the delivery of a push that brought the branch back, or ends first and that push makes a new
// environment. One that failed leaves the environment holding remaining, Out of sync, for the schedule to tear down
// again; unless a Terraform root began to destroy and didn't end, which may have destroyed part of what it manages:
// the environment is then in error, and no teardown follows until a member redelivers it.
func (s *DeliveryStore) EndTeardown(ctx context.Context, t deliverer.Teardown, remaining []deliverer.Object, state code.DeliveryState,
	reason string) error {
	envID := t.Environment.ID
	return s.db.Everywhere(controllerQueues).Transact(ctx, "ending the teardown", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.LockDeliveryQueue(ctx, t.RepoID); err != nil {
			return fmt.Errorf("locking the repository's deliveries: %w", err)
		}
		if _, err := q.FinishDelivery(ctx, string(state), reason, t.ID); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return fmt.Errorf("ending teardown %s: %w", t.ID, err)
		}
		if state != code.DeliverySucceeded {
			if err := setInventory(ctx, q, envID, t.ID, remaining); err != nil {
				return err
			}
			destroyLeft, err := q.TerraformApplyLeft(ctx, t.ID)
			if err != nil {
				return fmt.Errorf("reading teardown %s's Terraform roots: %w", t.ID, err)
			}
			if destroyLeft {
				return wrapIf(q.MarkEnvironmentError(ctx, reason, envID), "recording environment "+envID.String()+"'s failed destroy")
			}
			return wrapIf(q.MarkOutOfSync(ctx, envID), "marking environment "+envID.String()+" out of sync")
		}
		endedCount, err := q.EndEnvironment(ctx, envID, t.ID)
		switch {
		case err != nil:
			return fmt.Errorf("ending environment %s: %w", envID, err)
		case endedCount > 0:
			return nil
		}
		if err := setInventory(ctx, q, envID, t.ID, nil); err != nil {
			return err
		}
		return wrapIf(q.EmptyEnvironment(ctx, envID), "emptying environment "+envID.String())
	})
}

// Finish ends a delivery that hasn't ended, in state with reason, sets its target's annotation to match, turns its
// environment Out of sync, counting the failure of one that failed (failed), and deletes its token (deliverer.Store).
func (s *DeliveryStore) Finish(ctx context.Context, deliveryID uuid.UUID, state code.DeliveryState, reason string) (bool, error) {
	finished := false
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "ending the delivery", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if err := q.DeleteDeliveryToken(ctx, deliveryID); err != nil {
			return fmt.Errorf("deleting delivery %s's token: %w", deliveryID, err)
		}
		row, err := q.FinishDelivery(ctx, string(state), reason, deliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("ending delivery %s: %w", deliveryID, err)
		}
		finished = true
		switch {
		case state == code.DeliveryFailed && code.DeliveryKind(row.Kind) != code.Teardown:
			err = s.failed(ctx, q, row.EnvironmentID, deliveryID, reason)
		case state == code.DeliverySucceeded && code.DeliveryKind(row.Kind) == code.Resync:
			err = looked(ctx, q, deliveryID, row.EnvironmentID)
		default:
			err = wrapIf(q.MarkOutOfSync(ctx, row.EnvironmentID), "marking environment "+row.EnvironmentID.String()+" out of sync")
		}
		if err != nil {
			return err
		}
		if code.DeliveryKind(row.Kind) != code.DeliverCommit {
			return nil
		}
		return annotate(ctx, q, deliveryTarget{OrgID: row.OrgID, RepoID: row.RepoID, Sha: row.Sha, TargetID: row.TargetID, TargetName: row.TargetName},
			deliveryAnnotation(state, reason))
	})
	return finished, err
}

// looked records a look at an environment that ended well. A look at Terraform roots leaves it in sync when no
// root's plan holds changes, and otherwise in drift and due a delivery of its branch's head, which the schedule
// queues next. A look at published images copied again to each tag that lacked its image, so it leaves the
// environment in sync; one whose pods only looked, the default branch having put its target in dry mode since,
// leaves a tag that lacks its image as a plan that holds changes. One in dry mode is in drift while either lasts,
// due that delivery only as it leaves sync, and in sync again only when its cluster matches too.
func looked(ctx context.Context, q *queries.Queries, deliveryID, environmentID uuid.UUID) error {
	found, err := lookFound(ctx, q, deliveryID)
	if err != nil {
		return err
	}
	dry, err := q.EnvironmentDryRun(ctx, environmentID)
	switch {
	case err != nil:
		return fmt.Errorf("reading environment %s: %w", environmentID, err)
	case dry:
		// Nothing applies what a look at an environment in dry mode finds, so the look itself says where it stands.
		observed := queries.SetEnvironmentDryObservedParams{ID: environmentID}
		if found.runsTerraform {
			observed.TerraformDrifted = &found.terraformDrifted
		}
		if found.copiesImages {
			observed.ImagesDrifted = &found.imagesPending
		}
		if found.publishesFiles {
			observed.BucketsDrifted = &found.bucketsPending
		}
		_, err := q.SetEnvironmentDryObserved(ctx, observed)
		return wrapIf(err, "recording environment "+environmentID.String()+"'s look")
	case found.terraformDrifted || found.imagesPending || found.bucketsPending:
		return wrapIf(q.SetEnvironmentLookDrifted(ctx, deliveryID, environmentID), "recording environment "+environmentID.String()+"'s drift")
	}
	return wrapIf(q.SetEnvironmentLooked(ctx, deliveryID, environmentID), "recording environment "+environmentID.String()+"'s look")
}

// lookResult is what a look found: which sides it had, whether a Terraform root's plan holds changes, and whether a
// tag still lacks its image or an object its file, its pod having only looked.
type lookResult struct {
	runsTerraform, copiesImages, publishesFiles     bool
	terraformDrifted, imagesPending, bucketsPending bool
}

// lookFound reads what the look deliveryID found, and says on it how its environment's images and files had
// drifted: each tag that lacked its image, what it held, and whether it is copied again, and each object that was
// missing or changed.
func lookFound(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID) (lookResult, error) {
	look, err := q.DeliveryLook(ctx, deliveryID)
	if err != nil {
		return lookResult{}, fmt.Errorf("reading delivery %s: %w", deliveryID, err)
	}
	found := lookResult{runsTerraform: look.RunsTerraform, copiesImages: look.CopiesImages, publishesFiles: look.PublishesFiles}
	plannedCount, err := q.TerraformRootsPlanned(ctx, deliveryID)
	if err != nil {
		return found, fmt.Errorf("reading delivery %s's Terraform roots: %w", deliveryID, err)
	}
	found.terraformDrifted = plannedCount > 0
	differences, pending, err := imageDrift(ctx, q, deliveryID)
	if err != nil {
		return found, err
	}
	found.imagesPending = pending
	reports, err := bucketReports(ctx, q, deliveryID)
	if err != nil {
		return found, err
	}
	found.bucketsPending = slices.ContainsFunc(reports, func(r code.BucketRootReport) bool { return r.State == code.BucketPending })
	differences = append(differences, deliverer.BucketDrift(reports)...)
	if reason := deliverer.DriftReason(differences); reason != "" {
		if err := q.SetDeliveryReason(ctx, reason, deliveryID); err != nil {
			return found, fmt.Errorf("saying how delivery %s found what its environment published: %w", deliveryID, err)
		}
	}
	return found, nil
}

// Deliveries finds those of ids that are deliveries: where each stands, and its repository (deliverer.Store).
func (s *DeliveryStore) Deliveries(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]deliverer.Standing, error) {
	rows, err := s.db.Everywhere(controllerQueues).DeliveriesStanding(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the deliveries: %w", err)
	}
	out := make(map[uuid.UUID]deliverer.Standing, len(rows))
	for _, r := range rows {
		out[r.ID] = deliverer.Standing{RepoID: r.RepoID, State: code.DeliveryState(r.State)}
	}
	return out, nil
}

// DropTokens deletes the tokens of deliveries that no longer render, and those that expired (deliverer.Store).
func (s *DeliveryStore) DropTokens(ctx context.Context) (int64, error) {
	n, err := s.db.Everywhere(controllerQueues).DeleteDeadDeliveryTokens(ctx)
	return n, wrapIf(err, "deleting the tokens of ended deliveries")
}

// DropRenders deletes each environment's renders past its newest keep, but those of deliveries that haven't ended and
// its last to succeed, and answers how many; it forgets the renders of the roots of deliveries that no longer render
// too, which their delivery's render holds joined (deliverer.Store).
func (s *DeliveryStore) DropRenders(ctx context.Context, keep int) (int64, error) {
	n, err := s.db.Everywhere(controllerQueues).DeleteOldRenders(ctx, int32(min(keep, math.MaxInt32))) //nolint:gosec // min caps it
	if err != nil {
		return 0, fmt.Errorf("deleting old renders: %w", err)
	}
	if err := s.db.Everywhere(controllerQueues).ClearEndedRootRenders(ctx); err != nil {
		return 0, fmt.Errorf("forgetting the renders of ended deliveries' roots: %w", err)
	}
	return n, nil
}

// Progressing lists the live environments whose health is Progressing (deliverer.Store).
func (s *DeliveryStore) Progressing(ctx context.Context) ([]deliverer.Environment, error) {
	rows, err := s.db.Everywhere(controllerQueues).ProgressingEnvironments(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the environments that are progressing: %w", err)
	}
	out := make([]deliverer.Environment, 0, len(rows))
	for _, r := range rows {
		out = append(out, deliverer.Environment{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, TargetID: r.TargetID, Target: r.TargetName,
			Cluster: r.ClusterSecretID, Namespace: r.Namespace, ServiceAccount: r.ServiceAccount})
	}
	return out, nil
}

// Objects lists what an environment holds, in order (deliverer.Store).
func (s *DeliveryStore) Objects(ctx context.Context, environmentID uuid.UUID) ([]deliverer.Object, error) {
	return objectsOf(ctx, s.db.Everywhere(controllerQueues).Queries, environmentID)
}

// SetHealth records the health of an environment's objects and its own and, when its own changed, sets the annotation
// of its revision's delivery to report (deliverer.Store). An environment that turned Healthy may deliver merges. It
// records them in a second transaction (deliverMergesAlone), because this one locks the environment before any branch.
// When the second fails, the hourly maintenance run records them.
func (s *DeliveryStore) SetHealth(ctx context.Context, environmentID uuid.UUID, objects []deliverer.Object, health code.Health,
	report code.AnnotationInput) error {
	healthyRepoID := uuid.Nil // the repository of the environment, once it turned Healthy at a revision
	err := s.db.Everywhere(controllerQueues).Transact(ctx, "recording the environment's health", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		p := queries.SetObjectHealthsParams{EnvironmentID: environmentID}
		for i, o := range objects {
			p.Positions, p.Healths, p.Messages = append(p.Positions, int32(i)), append(p.Healths, string(o.Health)), append(p.Messages, o.Message) //nolint:gosec // an inventory holds far fewer than 2^31 objects
			p.Readinesses, p.CreatedAts = append(p.Readinesses, o.Ready), append(p.CreatedAts, createdAt(o))
		}
		if err := q.SetObjectHealths(ctx, p); err != nil {
			return fmt.Errorf("recording environment %s's objects' health: %w", environmentID, err)
		}
		row, err := q.SetEnvironmentHealth(ctx, string(health), environmentID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return fmt.Errorf("recording environment %s's health: %w", environmentID, err)
		case row.Revision == nil:
			return nil
		}
		if health == code.Healthy {
			healthyRepoID = row.RepoID
		}
		return annotate(ctx, q, deliveryTarget{OrgID: row.OrgID, RepoID: row.RepoID, Sha: *row.Revision, TargetID: row.TargetID, TargetName: row.TargetName}, report)
	})
	if err != nil || healthyRepoID == uuid.Nil {
		return err
	}
	_, err = deliverMergesAlone(ctx, s.db, healthyRepoID)
	return err
}

// objectsOf reads an environment's inventory, in order.
func objectsOf(ctx context.Context, q *queries.Queries, environmentID uuid.UUID) ([]deliverer.Object, error) {
	rows, err := q.EnvironmentObjects(ctx, environmentID)
	if err != nil {
		return nil, fmt.Errorf("reading environment %s's objects: %w", environmentID, err)
	}
	out := make([]deliverer.Object, 0, len(rows))
	for _, r := range rows {
		out = append(out, deliverer.Object{Group: r.ApiGroup, Version: r.Version, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name,
			UID: r.Uid, Root: r.Root, Health: code.Health(r.Health), Message: r.Message, Ready: r.Readiness, CreatedAt: r.CreatedAt})
	}
	return out, nil
}

// createdAt is when o's cluster created it, as the inventory's queries take it: RFC 3339, or empty when unknown.
func createdAt(o deliverer.Object) string {
	if o.CreatedAt == nil {
		return ""
	}
	return o.CreatedAt.UTC().Format(time.RFC3339Nano)
}

// setInventory replaces an environment's inventory with objects, as delivery deliveryID left it.
func setInventory(ctx context.Context, q *queries.Queries, environmentID, deliveryID uuid.UUID, objects []deliverer.Object) error {
	if err := q.DeleteEnvironmentObjects(ctx, environmentID); err != nil {
		return fmt.Errorf("clearing environment %s's inventory: %w", environmentID, err)
	}
	p := queries.InsertEnvironmentObjectsParams{EnvironmentID: environmentID}
	for i, o := range objects {
		health := o.Health
		if health == "" {
			health = code.Unknown
		}
		p.Positions = append(p.Positions, int32(i)) //nolint:gosec // an inventory holds far fewer than 2^31 objects
		p.ApiGroups, p.Versions, p.Kinds = append(p.ApiGroups, o.Group), append(p.Versions, o.Version), append(p.Kinds, o.Kind)
		p.Namespaces, p.Names, p.Uids = append(p.Namespaces, o.Namespace), append(p.Names, o.Name), append(p.Uids, o.UID)
		p.DeliveryIds, p.Healths, p.Messages = append(p.DeliveryIds, deliveryID), append(p.Healths, string(health)), append(p.Messages, o.Message)
		p.Readinesses, p.CreatedAts, p.Roots = append(p.Readinesses, o.Ready), append(p.CreatedAts, createdAt(o)), append(p.Roots, o.Root)
	}
	if err := q.InsertEnvironmentObjects(ctx, p); err != nil {
		return fmt.Errorf("recording environment %s's inventory: %w", environmentID, err)
	}
	return nil
}

// derefString is a nullable column's text, empty for null.
func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
