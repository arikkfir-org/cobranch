package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/secrets"
)

// PermRunDelivery redelivers, pauses and resumes a repository's environments, and starts its waiting deliveries.
const PermRunDelivery = "delivery.run"

// MaxDeliveriesPage is the most deliveries a page lists.
const MaxDeliveriesPage = 100

// MaxRender is the largest render a render pod may upload, in bytes: 16 MiB.
const MaxRender = 16 << 20

// DeliveryAnnotation is the name of the annotation a target sets on each commit delivered to it: delivery/<target>,
// which no job may take.
func DeliveryAnnotation(target string) string {
	return "delivery/" + target
}

// Sync is whether an environment's cluster holds its branch's newest commit.
type Sync string

// The syncs: Synced once a delivery of the branch's head succeeded, Out of sync while a newer commit waits, the
// cluster drifted or a failed delivery waits for its next try, and SyncError once its deliveries failed too often and
// nothing tries again.
const (
	Synced    Sync = "synced"
	OutOfSync Sync = "out_of_sync"
	SyncError Sync = "error"
)

// State is where an environment's reconciliation stands
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "The state
// machine").
type State string

// The states: InSync while the cluster holds the branch's head as rendered, as last compared; Drift while it doesn't,
// as a newer commit waits, someone changed the cluster, or a failed delivery waits for its next try; InError once
// Cobranch gave up, until a new commit or a member's Sync now; and StatePaused while a member paused it, whatever else
// it is.
const (
	InSync      State = "sync"
	Drift       State = "drift"
	InError     State = "error"
	StatePaused State = "paused"
)

// StateOf is the state of an environment whose sync is sync, paused or not.
func StateOf(sync Sync, paused bool) State {
	switch {
	case paused:
		return StatePaused
	case sync == Synced:
		return InSync
	case sync == SyncError:
		return InError
	}
	return Drift
}

// Health is an environment's health: the worst of its objects', by the kstatus rules
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "Health and revision").
// Unknown until a delivery reads it.
type Health string

// The healths, best first.
const (
	Healthy     Health = "healthy"
	Progressing Health = "progressing"
	Unknown     Health = "unknown"
	Missing     Health = "missing"
	Degraded    Health = "degraded"
)

// DeliveryKind is what a delivery does: deliver a commit, apply the last render again, or delete what the environment
// holds.
type DeliveryKind string

// The kinds of deliveries.
const (
	DeliverCommit DeliveryKind = "deliver"
	Resync        DeliveryKind = "resync"
	Teardown      DeliveryKind = "teardown"
)

// DeliveryTrigger is what queued a delivery: a push to its branch or into the default branch, a member's redelivery
// (Sync now), resuming its environment, the controller's schedule, which tears down environments nothing gives a
// branch any more, drift, when the schedule found the cluster differing from the environment's render, or a retry,
// the next try after a delivery that failed.
type DeliveryTrigger string

// The triggers of deliveries.
const (
	TriggeredByPush      DeliveryTrigger = "push"
	TriggeredByRedeliver DeliveryTrigger = "redeliver"
	TriggeredByResume    DeliveryTrigger = "resume"
	TriggeredBySchedule  DeliveryTrigger = "schedule"
	TriggeredByDrift     DeliveryTrigger = "drift"
	TriggeredByRetry     DeliveryTrigger = "retry"
)

// DeliveryState is where a delivery stands (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/
// delivery.mdx, "A delivery's life").
type DeliveryState string

// The states of a delivery. A superseded one is Cancelled, saying by which; a teardown is Deleting while it waits for
// what it deleted to go.
const (
	DeliveryWaiting   DeliveryState = "waiting"
	DeliveryQueued    DeliveryState = "queued"
	DeliveryRendering DeliveryState = "rendering"
	DeliveryApplying  DeliveryState = "applying"
	DeliveryDeleting  DeliveryState = "deleting"
	DeliverySucceeded DeliveryState = "succeeded"
	DeliveryFailed    DeliveryState = "failed"
	DeliveryCancelled DeliveryState = "cancelled"
)

// Active reports whether a delivery in state s hasn't ended.
func (s DeliveryState) Active() bool {
	return s == DeliveryWaiting || s == DeliveryQueued || s == DeliveryRendering || s == DeliveryApplying || s == DeliveryDeleting
}

// Environment is a target and a live branch: where the branch delivers, and what the target's cluster holds of it.
// One whose target delivers tags has no branch, and is the one environment every tag of the target delivers to.
type Environment struct {
	ID uuid.UUID
	// Target is the target's principal, named as the target.
	Target Principal
	Branch string
	// Tag is the tag an environment that delivers tags, which has no Branch, was last given; the push that makes it gives
	// its first.
	Tag string
	// Candidate is the merge queue's candidate whose hidden branch Branch is; nil for any other branch, and for a
	// visitor.
	Candidate *CandidateRef
	// ClusterSecretID is the ID of the secret that holds the cluster's kubeconfig; nil for the installation's own cluster.
	ClusterSecretID *uuid.UUID
	// ClusterName is that secret's name, for a viewer who may manage it; empty otherwise.
	ClusterName string
	Namespace   string
	// URL is where it answers, its target's URL in the default branch's /cobranch.yaml expanded; empty without one.
	URL string
	// Renders are the roots its branch's head renders for it, in order; none while its target or its file is gone, or
	// its roots can't be planned.
	Renders []Render
	// Revision is the commit of its last successful delivery; empty before one.
	Revision string
	SyncedAt *time.Time
	Sync     Sync
	// State is where its reconciliation stands, which Sync and Paused decide.
	State State
	// FailureReason is why its last delivery failed, while it is in error or waits to try again; empty otherwise.
	FailureReason string
	// RetryAt is when its failed delivery is tried again; nil when none is due.
	RetryAt *time.Time
	// ObservedAt is when it was last compared with its cluster, or delivered; nil before either.
	ObservedAt *time.Time
	Health     Health
	// Paused environments take no delivery until resumed.
	Paused bool
	// DryRun is whether it is in dry mode: its deliveries observe its roots and apply nothing.
	DryRun    bool
	CreatedAt time.Time
	// Version counts its changes from 1: with a digest of how it reads, its ETag.
	Version int64
	// Latest is its newest delivery, nil before one.
	Latest *Delivery
}

// Render is a root a delivery renders: how, helm, kustomize or manifests, and the directory, its variables expanded,
// or for a Helm root whose chart isn't the commit's, that chart.
type Render struct {
	Kind string
	Path string
	// Chart is the chart a Helm root installs from a chart repository or a registry, nil for a chart of the commit.
	Chart *RenderChart
}

// RenderChart is a chart of a chart repository or a registry: its name there, or its oci:// address, the chart
// repository's address, empty for a registry's chart, and its version as the file names it: exact or a range.
type RenderChart struct {
	Name, Repository, Version string
}

// EnvironmentObject is an object an environment holds, in the order its last apply applied it, with its health as
// last read.
type EnvironmentObject struct {
	Group, Version, Kind, Namespace, Name string
	Health                                Health
	// Message says why it has its health, as kstatus words it.
	Message string
	// Ready is how many of its replicas, pods or completions are ready, as 2/2; empty for a kind that counts none.
	Ready string
	// CreatedAt is when the cluster created it; nil before a health read found it.
	CreatedAt *time.Time
	// DeliveryNumber is the number of the delivery whose apply recorded it; 0 once that delivery is gone.
	DeliveryNumber int64
	// Root is the name of the root whose apply last held it; empty for one applied before roots applied apart.
	Root string
}

// DeliveryTarget is a target the default branch's /cobranch.yaml declares, with the name of its cluster's secret for a
// viewer who may manage it.
type DeliveryTarget struct {
	Target
	ClusterName string
}

// ClusterSecret is a secret a target names as its cluster: its organization's, or one of its repositories' when RepoID
// is set.
type ClusterSecret struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	RepoID *uuid.UUID
	Name   string
}

// Delivery is one delivery of an environment.
type Delivery struct {
	ID uuid.UUID
	// Number counts the repository's deliveries from 1.
	Number        int64
	EnvironmentID uuid.UUID
	// Target and Branch name its environment; Tag is the tag it delivers instead, for an environment that delivers
	// tags and has no branch.
	Target string
	Branch string
	Tag    string
	Kind   DeliveryKind
	// SHA is the commit it delivers; empty for a teardown.
	SHA string
	// Subject is the first line of that commit's message; empty for a teardown.
	Subject string
	Trigger DeliveryTrigger
	// PushID is the push that queued it, for one a push queued.
	PushID *uuid.UUID
	State  DeliveryState
	// Reason says why it waits, failed or was cancelled, and for a dry delivery that succeeded, what would change.
	Reason string
	// StartProblem is its start, which the controller tried and failed and tries again, while it is queued; nil
	// without one.
	StartProblem *jobs.StartProblem
	// DryRun is whether it observes its roots and applies nothing, as its environment's dry mode had it.
	DryRun bool
	// StartedBy is who redelivered it, resumed its environment or started it from Waiting; nil for one a push queued
	// that never waited.
	StartedBy *Principal
	QueuedAt  time.Time
	StartedAt *time.Time
	EndedAt   *time.Time
	// Estimate is what Cobranch estimates it from, while it is queued or runs: how its target did over the fewest of
	// PerformanceDays that say enough (Estimate). It is nil otherwise, for one that doesn't render a commit and
	// apply it, and while its target has too little history.
	Estimate *Performance
	// Performance is how its target did over each of PerformanceDays, in their order. Only a delivery that renders
	// a commit and applies it carries it, and only when it is read by its number or its log is followed.
	Performance []Performance
	// Version counts its changes from 1: with a digest of how it reads, its ETag.
	Version int64
}

// DeliveryPage is a page of an environment's deliveries, newest first, and the number the next page lists deliveries
// before; 0 after the last.
type DeliveryPage struct {
	Deliveries []Delivery
	Next       int64
}

// Errors of environments and deliveries.
var (
	// ErrEnvironmentPaused is an environment asked to take a delivery, or to pause, while it is paused.
	ErrEnvironmentPaused = errors.New("the environment is paused")
	// ErrEnvironmentNotPaused is an environment asked to resume that isn't paused.
	ErrEnvironmentNotPaused = errors.New("the environment isn't paused")
	// ErrDeliveryNotWaiting is a delivery asked to start that doesn't wait for a member.
	ErrDeliveryNotWaiting = errors.New("the delivery doesn't wait for a member to start it")
	// ErrDeliveryNotRendering is a render uploaded for a delivery that doesn't render, or has its render already.
	ErrDeliveryNotRendering = errors.New("the delivery doesn't render, or has its render already")
	// ErrRenderTooLarge is a render larger than MaxRender.
	ErrRenderTooLarge = errors.New("the render is larger than 16 MiB")
)

// EnvironmentStore keeps a repository's environments and their deliveries.
type EnvironmentStore interface {
	// Environments lists the repository's live environments, by target and then branch, of branch unless it is
	// empty, each with its newest delivery, its URL and what it renders, but no ClusterName.
	Environments(ctx context.Context, repoID uuid.UUID, branch string) ([]Environment, error)
	// Environment finds one of the repository's live environments, as Environments has them, or repos.ErrNotFound.
	Environment(ctx context.Context, repoID, id uuid.UUID) (Environment, error)
	// EnvironmentObjects lists what a live environment holds, in order: repos.ErrNotFound without it.
	EnvironmentObjects(ctx context.Context, repoID, environmentID uuid.UUID) ([]EnvironmentObject, error)
	// EnvironmentReleases lists the Helm releases a live environment holds, by namespace and name: repos.ErrNotFound
	// without it.
	EnvironmentReleases(ctx context.Context, repoID, environmentID uuid.UUID) ([]EnvironmentRelease, error)
	// Deliveries lists at most limit of a live environment's deliveries of kinds (every kind when it is empty), newest
	// first, numbered before before (0 for the newest): repos.ErrNotFound without the environment.
	Deliveries(ctx context.Context, repoID, environmentID uuid.UUID, kinds []DeliveryKind, before int64, limit int) ([]Delivery, error)
	// ArchivedBranchDeliveries lists at most limit of an archived branch's deliveries of kinds, newest first, numbered
	// before before: those of its name's environments, torn down or not, queued since its creation and before another
	// branch took the name.
	ArchivedBranchDeliveries(ctx context.Context, repoID, branchID uuid.UUID, kinds []DeliveryKind, before int64, limit int) ([]Delivery, error)
	// DeliveryTargets lists the targets of the default branch's /cobranch.yaml, in its order; none without the file.
	DeliveryTargets(ctx context.Context, repoID uuid.UUID) ([]Target, error)
	// ClusterSecrets finds those of ids that are secrets of the repository's organization.
	ClusterSecrets(ctx context.Context, repoID uuid.UUID, ids []uuid.UUID) ([]ClusterSecret, error)
	// Delivery finds one of the repository's deliveries by number, or repos.ErrNotFound.
	Delivery(ctx context.Context, repoID uuid.UUID, number int64) (Delivery, error)
	// DeliveryRoots lists the roots of the repository's delivery with the number, in the order it planned them; none
	// before it planned them, or without it.
	DeliveryRoots(ctx context.Context, repoID uuid.UUID, number int64) ([]DeliveryRoot, error)
	// Redeliver queues, for actor, a delivery of the head of a live environment's branch, superseding its deliveries
	// that haven't started applying, in one transaction that appends event delivery.redelivered: repos.ErrNotFound
	// without it, ErrEnvironmentPaused while it is paused.
	Redeliver(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (Delivery, error)
	// PauseEnvironment pauses a live environment for actor, cancelling its deliveries that haven't started applying,
	// in one transaction that appends event environment.paused: repos.ErrNotFound without it, ErrEnvironmentPaused
	// when it is paused already.
	PauseEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (Environment, error)
	// ResumeEnvironment resumes a paused environment for actor and queues a delivery of its branch's head, in one
	// transaction that appends event environment.resumed: repos.ErrNotFound without it, ErrEnvironmentNotPaused when
	// it isn't paused.
	ResumeEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (Environment, error)
	// StartDelivery queues a waiting delivery for actor, in one transaction that appends event delivery.started:
	// repos.ErrNotFound without it, ErrDeliveryNotWaiting when it doesn't wait.
	StartDelivery(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (Delivery, error)
	// KeepRender keeps a rendering delivery's render, once, or with root that of the one of its roots root names,
	// while that root runs: ErrDeliveryNotRendering when it doesn't render, runs no such root, or has
	// one.
	KeepRender(ctx context.Context, deliveryID uuid.UUID, root string, manifests []byte) error
}

// Environments lists the repository's live environments, by target and then branch, those of branch alone when it is
// given, each with its newest delivery, its URL, what it renders and, for a viewer who may manage its cluster's
// secret, the secret's name; it takes repo.read. A visitor reads them as readEnvironments has it.
func (s *Service) Environments(ctx context.Context, v Viewer, repoID uuid.UUID, branch string) ([]Environment, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Environments")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", branch))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the environments", err)
	}
	list, err := s.store.Environments(ctx, repoID, branch)
	if err != nil {
		return nil, recordFailure(span, "reading the environments", err)
	}
	if err := s.readEnvironments(ctx, v, repoID, visiting, list); err != nil {
		return nil, recordFailure(span, "reading the environments", err)
	}
	return list, nil
}

// Environment finds one of the repository's live environments, with its newest delivery, as Environments lists it; it
// takes repo.read. One that isn't there is repos.ErrNotFound.
func (s *Service) Environment(ctx context.Context, v Viewer, repoID, id uuid.UUID) (Environment, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Environment")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", id.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return Environment{}, recordFailure(span, "reading the environment", err)
	}
	e, err := s.store.Environment(ctx, repoID, id)
	if err != nil {
		return Environment{}, recordFailure(span, "reading the environment", err)
	}
	list := []Environment{e}
	if err := s.readEnvironments(ctx, v, repoID, visiting, list); err != nil {
		return Environment{}, recordFailure(span, "reading the environment", err)
	}
	return list[0], nil
}

// EnvironmentObjects lists what one of the repository's environments holds, in the order its last apply applied it,
// each with its health as last read; it takes repo.read. One that isn't there is repos.ErrNotFound.
func (s *Service) EnvironmentObjects(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID) ([]EnvironmentObject, error) {
	ctx, span := tracer.Start(ctx, "code.Service.EnvironmentObjects")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return nil, recordFailure(span, "reading the environment's objects", err)
	}
	list, err := s.store.EnvironmentObjects(ctx, repoID, environmentID)
	if err != nil {
		return nil, recordFailure(span, "reading the environment's objects", err)
	}
	return list, nil
}

// EnvironmentReleases lists the Helm releases one of the repository's live environments holds, by namespace and name,
// with the notes their charts rendered; it takes repo.read. An environment that isn't there is repos.ErrNotFound, and
// a visitor reads none: notes are what a chart chose to print, which may hold what its values hold.
func (s *Service) EnvironmentReleases(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID) ([]EnvironmentRelease, error) {
	ctx, span := tracer.Start(ctx, "code.Service.EnvironmentReleases")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the environment's releases", err)
	}
	if _, err := s.store.Environment(ctx, repoID, environmentID); err != nil {
		return nil, recordFailure(span, "reading the environment's releases", err)
	}
	if visiting {
		return nil, nil // before the store's read, which a visitor's role may not make: their table is closed to visitors
	}
	list, err := s.store.EnvironmentReleases(ctx, repoID, environmentID)
	if err != nil {
		return nil, recordFailure(span, "reading the environment's releases", err)
	}
	return list, nil
}

// DeliveryTargets lists the targets the repository's default branch's /cobranch.yaml declares, in its order, each with
// its cluster's secret's name for a viewer who may manage it; it takes repo.read. A visitor reads none of their clusters,
// which stay private.
func (s *Service) DeliveryTargets(ctx context.Context, v Viewer, repoID uuid.UUID) ([]DeliveryTarget, error) {
	ctx, span := tracer.Start(ctx, "code.Service.DeliveryTargets")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the targets", err)
	}
	targets, err := s.store.DeliveryTargets(ctx, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the targets", err)
	}
	var ids []uuid.UUID
	for i, t := range targets {
		if visiting {
			targets[i].ClusterSecretID = nil
		} else if t.ClusterSecretID != nil {
			ids = append(ids, *t.ClusterSecretID)
		}
	}
	names, err := s.clusterNames(ctx, v, repoID, ids)
	if err != nil {
		return nil, recordFailure(span, "reading the targets", err)
	}
	out := make([]DeliveryTarget, 0, len(targets))
	for _, t := range targets {
		d := DeliveryTarget{Target: t}
		if t.ClusterSecretID != nil {
			d.ClusterName = names[*t.ClusterSecretID]
		}
		out = append(out, d)
	}
	return out, nil
}

// readEnvironments makes envs what v reads of them: for a member, each with its cluster's secret named where v may
// manage it (nameEnvironmentClusters); for a visitor, each without the cluster its target names, which stays private
// (the public access design, "What a visitor reads"), without why its last delivery failed, which a delivery's reason
// says, and with its newest delivery as visitorDeliveries has it. Either reads each one's newest delivery estimated
// (estimateDeliveries).
func (s *Service) readEnvironments(ctx context.Context, v Viewer, repoID uuid.UUID, visiting bool, envs []Environment) error {
	var latest []*Delivery
	for i := range envs {
		if envs[i].Latest != nil {
			latest = append(latest, envs[i].Latest)
		}
	}
	if err := s.estimateDeliveries(ctx, repoID, latest); err != nil {
		return err
	}
	if !visiting {
		return s.nameEnvironmentClusters(ctx, v, repoID, envs)
	}
	for i := range envs {
		envs[i].ClusterSecretID, envs[i].FailureReason = nil, ""
	}
	return s.visitorDeliveries(ctx, repoID, latest)
}

// visitorDeliveries makes deliveries what a visitor reads of them. Each is without its reason, which says what the
// target's cluster answered, and so may name the cluster, where it is and the secret that holds its kubeconfig, which
// stay private (the public access design, "What a visitor reads"). Each whose commit no live branch or tag reaches is
// without its subject too: it is the commit's message, which a visitor reads only while a live ref reaches the commit
// (D14 of the public access design), as the commit itself. It asks the Git server once a commit.
func (s *Service) visitorDeliveries(ctx context.Context, repoID uuid.UUID, deliveries []*Delivery) error {
	reached := map[string]bool{}
	for _, d := range deliveries {
		d.Reason, d.StartProblem = "", nil
		if d.Subject == "" {
			continue
		}
		ok, asked := reached[d.SHA]
		if !asked {
			err := s.reached(ctx, repoID, d.SHA)
			if err != nil && !errors.Is(err, ErrRefNotFound) {
				return err
			}
			ok = err == nil
			reached[d.SHA] = ok
		}
		if !ok {
			d.Subject = ""
		}
	}
	return nil
}

// visitorPage is visitorDeliveries over a page of deliveries, for a visitor.
func (s *Service) visitorPage(ctx context.Context, repoID uuid.UUID, visiting bool, page DeliveryPage) error {
	if !visiting {
		return nil
	}
	return s.visitorDeliveries(ctx, repoID, deliveryRefs(page.Deliveries))
}

// deliveryRefs points at each of list, for what changes them where they are.
func deliveryRefs(list []Delivery) []*Delivery {
	refs := make([]*Delivery, len(list))
	for i := range list {
		refs[i] = &list[i]
	}
	return refs
}

// nameEnvironmentCluster is e with its cluster's secret named for v, as nameEnvironmentClusters names a list's: the
// environment a read, a pause or a resume answers reads as the list does.
func (s *Service) nameEnvironmentCluster(ctx context.Context, v Viewer, repoID uuid.UUID, e Environment) (Environment, error) {
	list := []Environment{e}
	if err := s.nameEnvironmentClusters(ctx, v, repoID, list); err != nil {
		return Environment{}, err
	}
	return list[0], nil
}

// nameEnvironmentClusters sets the ClusterName of each of envs whose cluster's secret v may manage.
func (s *Service) nameEnvironmentClusters(ctx context.Context, v Viewer, repoID uuid.UUID, envs []Environment) error {
	var ids []uuid.UUID
	for _, e := range envs {
		if e.ClusterSecretID != nil {
			ids = append(ids, *e.ClusterSecretID)
		}
	}
	names, err := s.clusterNames(ctx, v, repoID, ids)
	if err != nil {
		return err
	}
	for i, e := range envs {
		if e.ClusterSecretID != nil {
			envs[i].ClusterName = names[*e.ClusterSecretID]
		}
	}
	return nil
}

// clusterNames names those of the secrets of ids, which targets name as their clusters, that v may manage where they
// live: a viewer who may not doesn't see their names among the secrets either.
func (s *Service) clusterNames(ctx context.Context, v Viewer, repoID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := s.store.ClusterSecrets(ctx, repoID, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the clusters' secrets: %w", err)
	}
	names := make(map[uuid.UUID]string, len(list))
	for _, c := range list {
		scope, scopeID := auth.ScopeOrganization, c.OrgID
		if c.RepoID != nil {
			scope, scopeID = auth.ScopeRepository, *c.RepoID
		}
		permissions, err := s.authz.Holds(ctx, v.ID, scope, scopeID)
		if err != nil {
			return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
		}
		if slices.Contains(permissions, secrets.PermManage) {
			names[c.ID] = c.Name
		}
	}
	return names, nil
}

// Deliveries lists a page of one of the repository's environments' deliveries of kinds, or of every kind when it is
// empty, newest first, before the delivery numbered before (0 for the newest); it takes repo.read. limit 0 asks for
// DefaultPageSize. A visitor reads them as visitorDeliveries has them.
func (s *Service) Deliveries(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID, kinds []DeliveryKind, before int64,
	limit int) (DeliveryPage, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Deliveries")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the deliveries", err)
	}
	limit, err = deliveriesLimit(kinds, before, limit)
	if err != nil {
		return DeliveryPage{}, err
	}
	list, err := s.store.Deliveries(ctx, repoID, environmentID, kinds, before, limit+1)
	if err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the deliveries", err)
	}
	page := deliveryPage(list, limit)
	if err := s.visitorPage(ctx, repoID, visiting, page); err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the deliveries", err)
	}
	if err := s.estimateDeliveries(ctx, repoID, deliveryRefs(page.Deliveries)); err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the deliveries", err)
	}
	return page, nil
}

// deliveriesLimit checks a page of deliveries asked for, its length, where it starts and its kinds, and answers its
// length: DefaultPageSize for 0.
func deliveriesLimit(kinds []DeliveryKind, before int64, limit int) (int, error) {
	if limit < 0 || limit > MaxDeliveriesPage || before < 0 {
		return 0, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("at most %d deliveries a page", MaxDeliveriesPage)}
	}
	for _, k := range kinds {
		if k != DeliverCommit && k != Resync && k != Teardown {
			return 0, &orgs.ValidationError{Field: "kind", Code: "kind.invalid", Message: "a delivery's kind is deliver, resync or teardown"}
		}
	}
	if limit == 0 {
		limit = DefaultPageSize
	}
	return limit, nil
}

// deliveryPage is the page of limit deliveries that list starts with, list holding one more when another page follows.
func deliveryPage(list []Delivery, limit int) DeliveryPage {
	page := DeliveryPage{Deliveries: list}
	if len(list) > limit {
		page.Deliveries = list[:limit]
		page.Next = list[limit-1].Number
	}
	return page
}

// Delivery finds one of the repository's deliveries by its number, as Deliveries lists it; it takes repo.read. One
// that isn't there is repos.ErrNotFound.
func (s *Service) Delivery(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) (Delivery, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Delivery")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return Delivery{}, recordFailure(span, "reading the delivery", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err == nil && visiting {
		err = s.visitorDeliveries(ctx, repoID, []*Delivery{&d})
	}
	if err == nil {
		err = s.readDeliveryPerformance(ctx, repoID, &d)
	}
	if err != nil {
		return Delivery{}, recordFailure(span, "reading the delivery", err)
	}
	return d, nil
}

// Redeliver queues a delivery of the head of one of the repository's environments' branch for v, superseding its
// deliveries that haven't started applying; it takes delivery.run. A paused environment is ErrEnvironmentPaused.
func (s *Service) Redeliver(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID) (Delivery, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Redeliver")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	if err := s.runDelivery(ctx, v, repoID); err != nil {
		return Delivery{}, recordFailure(span, "redelivering", err)
	}
	d, err := s.store.Redeliver(ctx, v.ID, repoID, environmentID)
	if err != nil {
		return Delivery{}, recordFailure(span, "redelivering", err)
	}
	return d, nil
}

// PauseEnvironment pauses one of the repository's environments for v, which then takes no delivery until resumed,
// cancelling those that haven't started applying; it takes delivery.run. A paused one is ErrEnvironmentPaused.
func (s *Service) PauseEnvironment(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID) (Environment, error) {
	ctx, span := tracer.Start(ctx, "code.Service.PauseEnvironment")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	if err := s.runDelivery(ctx, v, repoID); err != nil {
		return Environment{}, recordFailure(span, "pausing the environment", err)
	}
	e, err := s.store.PauseEnvironment(ctx, v.ID, repoID, environmentID)
	if err != nil {
		return Environment{}, recordFailure(span, "pausing the environment", err)
	}
	if e, err = s.nameEnvironmentCluster(ctx, v, repoID, e); err != nil {
		return Environment{}, recordFailure(span, "pausing the environment", err)
	}
	return e, nil
}

// ResumeEnvironment resumes one of the repository's paused environments for v and queues a delivery of its branch's
// head; it takes delivery.run. One that isn't paused is ErrEnvironmentNotPaused.
func (s *Service) ResumeEnvironment(ctx context.Context, v Viewer, repoID, environmentID uuid.UUID) (Environment, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ResumeEnvironment")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.environment.id", environmentID.String()))
	if err := s.runDelivery(ctx, v, repoID); err != nil {
		return Environment{}, recordFailure(span, "resuming the environment", err)
	}
	e, err := s.store.ResumeEnvironment(ctx, v.ID, repoID, environmentID)
	if err != nil {
		return Environment{}, recordFailure(span, "resuming the environment", err)
	}
	if e, err = s.nameEnvironmentCluster(ctx, v, repoID, e); err != nil {
		return Environment{}, recordFailure(span, "resuming the environment", err)
	}
	return e, nil
}

// StartDelivery queues one of the repository's deliveries that waits for a member, its tip pushed from outside the
// organization, for v; it takes delivery.run. One that doesn't wait is ErrDeliveryNotWaiting.
func (s *Service) StartDelivery(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) (Delivery, error) {
	ctx, span := tracer.Start(ctx, "code.Service.StartDelivery")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	if err := s.runDelivery(ctx, v, repoID); err != nil {
		return Delivery{}, recordFailure(span, "starting the delivery", err)
	}
	d, err := s.store.StartDelivery(ctx, v.ID, repoID, number)
	if err != nil {
		return Delivery{}, recordFailure(span, "starting the delivery", err)
	}
	return d, nil
}

// UploadRender keeps the render of one of the repository's deliveries' roots, the one root names, which its pod
// uploads with the delivery's own token: ErrForbidden under any other credential, ErrRenderTooLarge past MaxRender,
// and ErrDeliveryNotRendering when the delivery doesn't render, runs no such root, or has that render already. The
// controller applies it. Without root it keeps the delivery's whole render, as the one pod of a delivery an older
// version's controller started uploads it.
func (s *Service) UploadRender(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, root string, manifests []byte) error {
	ctx, span := tracer.Start(ctx, "code.Service.UploadRender")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.Int("cobranch.render.bytes", len(manifests)))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return recordFailure(span, "uploading the render", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return recordFailure(span, "uploading the render", err)
	}
	if err := s.authz.Renders(ctx, d.ID); err != nil {
		return recordFailure(span, "uploading the render", err)
	}
	if len(manifests) > MaxRender {
		return recordFailure(span, "uploading the render", ErrRenderTooLarge)
	}
	if err := s.store.KeepRender(ctx, d.ID, root, manifests); err != nil {
		return recordFailure(span, "uploading the render", err)
	}
	return nil
}

// runDelivery checks that v holds delivery.run on the repository: repos.ErrNotFound without repo.read.
func (s *Service) runDelivery(ctx context.Context, v Viewer, repoID uuid.UUID) error {
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return err
	}
	if !slices.Contains(permissions, PermRunDelivery) {
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, PermRunDelivery)
	}
	return nil
}
