// Package deliverer is the controller's delivery domain: it takes the queued deliveries, renders each commit in a pod
// in its organization's job namespace with a token of its own, applies the render that pod uploads to the environment's
// namespace, in this installation's cluster or in the one a target's kubeconfig reaches, prunes what the render stopped
// holding, and follows the environment's health. On a schedule it compares each environment with its cluster and
// applies its last render again where they differ, tries failed deliveries again, and tears environments down,
// deleting what they hold. It reaches the deliveries, the pods, the clusters, the secrets and
// the logs only through its ports (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx,
// "A delivery's life").
package deliverer

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/deliverer")

// Delivery is a queued delivery the controller claimed: what names it, what it does, its environment and its target.
type Delivery struct {
	ID, OrgID, RepoID, EnvironmentID, TargetID uuid.UUID
	Number                                     int64
	Kind                                       code.DeliveryKind
	// Target is the target's name, Branch and SHA what it delivers (no commit for a teardown), Tag the tag it delivers
	// instead of a branch for an environment that delivers tags, and Namespace the environment's.
	Target, Branch, Tag, SHA string
	OrgSlug, RepoSlug        string
	// Cluster is the secret holding the kubeconfig of the environment's cluster; nil for this installation's own.
	Cluster   *uuid.UUID
	Namespace string
	// ServiceAccount is the account the environment delivers as in this installation's own cluster.
	ServiceAccount string
	// TargetNamesNoCluster is whether the default branch's /cobranch.yaml names no cluster secret for its target by
	// now, while its environment still delivers through one: a delivery of a commit then moves the environment to
	// this installation's cluster, when the operator listed its repository.
	TargetNamesNoCluster bool
	// Terraform is what its pods run of Terraform: a commit's Terraform roots, each planned and applied in a pod of
	// its own; for a resync, a look at them; for a teardown, what its pods destroy. Nil without any.
	Terraform *Terraform
	// Images are the image roots its pods copy, each in a pod of its own; for a resync, a look at the tags its
	// environment published, each held to the digest recorded for it and copied again where it lacks it. Nil
	// without any.
	Images *Images
	// Buckets are the bucket roots its pods publish, each in a pod of its own. Nil without any.
	Buckets *Buckets
	// StartFailedAt is when its start first failed, of StartAttemptCount failures in a row; nil for none.
	StartFailedAt     *time.Time
	StartAttemptCount int
	// Problem is why its commit can't be planned for its target, which fails it as it is claimed: a member redelivered
	// a commit that a push would have failed as it queued it. Empty otherwise.
	Problem string
	// Awaits is what it waits for when its commit's jobs haven't ended: its claim put it back in the queue, and
	// nothing starts. Empty otherwise.
	Awaits string
	// DryRun is whether its environment was in dry mode when it was claimed: its Terraform roots only plan, its
	// Kubernetes roots are only compared with the cluster, and nothing is applied.
	DryRun bool
}

// environment is the environment d delivers to.
func (d Delivery) environment() Environment {
	return Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID, TargetID: d.TargetID, Target: d.Target,
		Cluster: d.Cluster, Namespace: d.Namespace, ServiceAccount: d.ServiceAccount}
}

// Working is a delivery the controller follows: one that renders, one whose apply a controller left, or a teardown that
// deletes.
type Working struct {
	ID, OrgID, RepoID uuid.UUID
	Number            int64
	Kind              code.DeliveryKind
	State             code.DeliveryState
	StartedAt         time.Time
	// Rendered is whether its render pod uploaded its render.
	Rendered bool
	// Terraform is whether its pod runs Terraform roots, which may take longer than a render, Images whether its
	// pods copy images, Buckets whether they publish files, and Namespace its environment's, empty for one that
	// renders nothing.
	Terraform bool
	Images    bool
	Buckets   bool
	Namespace string
	// RootsPlanned is whether its claim planned its roots, each of which runs in a pod of its own. One a controller
	// of an older version claimed has one pod for all of them.
	RootsPlanned bool
}

// looks reports whether w is a look at an environment's Terraform roots, or at the images or the files it published:
// a resync whose pods plan the first, hold the second to their digests and the third to their artifact, where any
// other resync applies the environment's last render again without a pod.
func (w Working) looks() bool { return w.Kind == code.Resync && (w.Terraform || w.Images || w.Buckets) }

// Object is an object an environment holds, as its inventory records it, with its health as last read: how much of it
// is ready, as 2/2 (empty for a kind that counts none), and when its cluster created it (nil until a read finds it).
type Object struct {
	Group, Version, Kind, Namespace, Name, UID string
	// Root is the name of the root whose apply last held the object; empty for one applied before roots applied apart.
	Root string
	// Action is what the apply that answered the object did to it; empty from anything else.
	Action    code.ObjectAction
	Health    code.Health
	Message   string
	Ready     string
	CreatedAt *time.Time
}

// key is what makes an object the same one across renders: its group, kind, namespace and name.
func (o Object) key() string { return o.Group + "/" + o.Kind + "/" + o.Namespace + "/" + o.Name }

// String names the object as kubectl does, kind/name.
func (o Object) String() string { return o.Kind + "/" + o.Name }

// Apply is a delivery the controller applies, a commit's or a resync: its render, and what its environment held before
// it.
type Apply struct {
	ID, OrgID, RepoID, EnvironmentID, TargetID uuid.UUID
	Number                                     int64
	Kind                                       code.DeliveryKind
	Target, SHA, Namespace                     string
	// NamespaceLabels are the labels the environment's target sets on a namespace Cobranch makes for it.
	NamespaceLabels map[string]string
	// ServiceAccount is the account the environment delivers as in this installation's own cluster.
	ServiceAccount string
	// Cluster is the secret holding the kubeconfig of the environment's cluster; nil for this installation's own.
	Cluster *uuid.UUID
	// Revision is the environment's commit before it, empty before its first, and Health its health then.
	Revision string
	Health   code.Health
	// Manifests is the render: the one its pod uploaded, or for a resync the environment's last delivery of a commit
	// to succeed. Rendered is false when a resync finds none.
	Manifests []byte
	Rendered  bool
	// Inventory is what the environment holds: its last inventory. Releases are the Helm releases it holds, whose
	// objects the apply keeps in it and never prunes.
	Inventory []Object
	Releases  []Release
	// DryRun is whether the delivery is dry: its render is compared with the cluster and nothing is applied.
	// PlannedTerraformRoots then names its Terraform roots whose plans hold changes, ReleaseChanges says what
	// its Helm roots' dry runs would change, ImageChanges which tags its image roots would copy to, and
	// BucketChanges which objects its bucket roots would write.
	DryRun                bool
	PlannedTerraformRoots []string
	ReleaseChanges        []string
	ImageChanges          []string
	BucketChanges         []string
}

// environment is the environment a applies to.
func (a Apply) environment() Environment {
	return Environment{ID: a.EnvironmentID, OrgID: a.OrgID, RepoID: a.RepoID, TargetID: a.TargetID, Target: a.Target,
		Cluster: a.Cluster, Namespace: a.Namespace, NamespaceLabels: a.NamespaceLabels, ServiceAccount: a.ServiceAccount}
}

// Teardown is a teardown the controller holds while it deletes: its environment, what that holds, and when it started
// deleting.
type Teardown struct {
	ID, OrgID, RepoID uuid.UUID
	Number            int64
	Environment       Environment
	Inventory         []Object
	StartedAt         time.Time
	// Roots are the environment's roots in the order the teardown takes them apart, each as it stands.
	Roots []Root
	// Terraform is what the environment holds of Terraform, whose roots its pods destroy; nil without any. Branch and
	// the slugs name what those pods check out.
	Terraform                      *Terraform
	Branch, Tag, OrgSlug, RepoSlug string
	// Releases are the Helm releases the environment holds, which its pods uninstall.
	Releases []Release
}

// Outcome is how an apply ended: the environment's new inventory, its health, and how the delivery ended, with the
// annotation its target sets on the commit, which a resync doesn't.
type Outcome struct {
	Apply     Apply
	Inventory []Object
	// Pruned are the objects the apply deleted, each under the root that held it.
	Pruned []Object
	Health code.Health
	State  code.DeliveryState
	Reason string
	Report code.AnnotationInput
	// TerraformDrifted, KubernetesDrifted, ImagesDrifted and BucketsDrifted are what a dry delivery found: whether
	// a Terraform root's plan holds changes, whether the cluster differs from the render, whether a tag lacks its
	// image, and whether a bucket lacks an object.
	TerraformDrifted  bool
	KubernetesDrifted bool
	ImagesDrifted     bool
	BucketsDrifted    bool
}

// Environment is a live environment: where it is, and whose.
type Environment struct {
	ID, OrgID, RepoID, TargetID uuid.UUID
	// Target is its target's name.
	Target string
	// Cluster is the secret holding the kubeconfig of its cluster; nil for this installation's own.
	Cluster   *uuid.UUID
	Namespace string
	// NamespaceLabels are the labels its target sets on its namespace when Cobranch makes it; set only where an apply
	// prepares the namespace.
	NamespaceLabels map[string]string
	// ServiceAccount is the account it delivers as in this installation's own cluster, which Cobranch makes in its
	// namespace there.
	ServiceAccount string
}

// kind is what r is delivered by, as its pod says it: helm, terraform, image, bucket or kubernetes.
func (r Root) kind() string {
	switch {
	case r.Helm:
		return "helm"
	case r.Terraform:
		return "terraform"
	case r.Image:
		return "image"
	case r.Bucket:
		return "bucket"
	}
	return "kubernetes"
}

// refFlag is the flag of `cobranch render` and `cobranch release` that names what d delivers: its branch, or its tag
// for an environment that delivers tags.
func (d Delivery) refFlag() []string {
	if d.Branch == "" {
		return []string{"--tag", d.Tag}
	}
	return []string{"--branch", d.Branch}
}

// subject is what the pod of d's root runs for.
func (d Delivery) subject(root Root) runner.Subject {
	return runner.Subject{OrgSlug: d.OrgSlug, RepoSlug: d.RepoSlug, RepoID: d.RepoID, Ref: code.DeliveryRef(d.Branch, d.Tag), SHA: d.SHA,
		DeliveryID: d.ID, DeliveryNumber: d.Number, DeliveryKind: string(d.Kind), EnvironmentID: d.EnvironmentID, EnvironmentName: d.Target,
		RootName: root.Name, RootKind: root.kind()}
}

// subject is what the pod that takes t's root apart runs for.
func (t Teardown) subject(root Root) runner.Subject {
	return Delivery{ID: t.ID, RepoID: t.RepoID, Number: t.Number, Kind: code.Teardown, EnvironmentID: t.Environment.ID,
		Target: t.Environment.Target, Branch: t.Branch, Tag: t.Tag, OrgSlug: t.OrgSlug, RepoSlug: t.RepoSlug}.subject(root)
}

// Observation is a live environment the schedule found due to be compared with its cluster: the commit it holds and
// that commit's render, which its last delivery to succeed applied.
type Observation struct {
	Environment Environment
	Revision    string
	Manifests   []byte
	// Releases are the Helm releases it holds, each compared with the cluster too.
	Releases []Release
	// DryRun is whether the environment is in dry mode: one that matches its render again is recorded so.
	DryRun bool
}

// Backoff is how a failed delivery is tried again: after Initial, doubled for each failure before it, Retries times,
// and then no more, its environment in error.
type Backoff struct {
	Initial time.Duration
	Retries int
}

// RootState is where one of a delivery's roots stands.
type RootState string

// Where a root stands: waiting for the roots it depends on, or for room; running in its pod; applying, for a
// Kubernetes root whose render is in; and how it ended, skipped when a root it depends on didn't succeed.
const (
	RootWaiting   RootState = "waiting"
	RootRunning   RootState = "running"
	RootApplying  RootState = "applying"
	RootSucceeded RootState = "succeeded"
	RootFailed    RootState = "failed"
	RootSkipped   RootState = "skipped"
)

// ended reports whether a root in state s runs no more.
func (s RootState) ended() bool { return s == RootSucceeded || s == RootFailed || s == RootSkipped }

// EveryRoot names the one root of a delivery to a target that lists none: every root its commit declares for the
// target, rendered together, in the file's order. No root a file names can take the name.
const EveryRoot = "*"

// Root is one of a delivery's roots, as its claim planned it and as it stands: its pod's key, its name, whether
// Terraform runs it rather than Kubernetes, and the names of the roots that must succeed before it starts.
type Root struct {
	ID        uuid.UUID
	Name      string
	Terraform bool
	// Image is whether it is an image root, whose pod copies an image to its environment's registry.
	Image bool
	// Bucket is whether it is a bucket root, whose pod publishes an artifact's files to its environment's bucket.
	Bucket    bool
	DependsOn []string
	State     RootState
	Reason    string
	// Rendered is whether its pod uploaded its render, and StartedAt when its pod started.
	Rendered  bool
	StartedAt time.Time
	// Helm is whether it is a Helm release, which its pod installs, upgrades or uninstalls with Helm; Release names
	// the release, and Dropped is whether the commit no longer declares it, so that the delivery uninstalls it.
	Helm    bool
	Release Release
	Dropped bool
	// Report is what its pod reported of its release; nil until it reports.
	Report *ReleaseReport
	// StartFailedAt is when its start first failed, of StartAttemptCount failures in a row, and StartRetryAt when it
	// is tried again; nil for none.
	StartFailedAt     *time.Time
	StartAttemptCount int
	StartRetryAt      *time.Time
	// PodWait is what is kept of a running root's pod waiting for the cluster; nil for nothing.
	PodWait *jobs.StartProblem
}

// Held is a rendering delivery a controller holds while it runs its roots: the delivery, and its roots in the order
// its claim planned them.
type Held struct {
	Delivery Delivery
	Roots    []Root
}

// RootApply is a Kubernetes root the controller applies: its render and its environment.
type RootApply struct {
	DeliveryID  uuid.UUID
	Environment Environment
	Manifests   []byte
}

// Standing is where a delivery stands, and its repository.
type Standing struct {
	RepoID uuid.UUID
	State  code.DeliveryState
}

// Store keeps the deliveries: postgres's.
type Store interface {
	// Claim claims the queued delivery that waited longest, that no controller holds and whose environment isn't
	// applying or deleting another, until leaseUntil, or answers false when none waits. It plans the roots of a
	// delivery of a commit, and of a look at Terraform roots or published images, and keeps them.
	Claim(ctx context.Context, leaseUntil time.Time) (Delivery, bool, error)
	// MoveToOwnCluster has an environment that delivers through a cluster secret deliver into this installation's own
	// cluster from now on, in the namespace it has, and forgets the secret. It answers why it can't, moving nothing,
	// when another live environment holds that namespace there.
	MoveToOwnCluster(ctx context.Context, environmentID uuid.UUID) (string, error)
	// HoldRoots holds a rendering delivery whose roots are planned until leaseUntil, once no controller holds it, and
	// answers it with its roots; false when it no longer renders or a controller holds it.
	HoldRoots(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (Held, bool, error)
	// KeepLease holds a delivery a controller holds until heldUntil, to render its roots or to apply it, until
	// leaseUntil instead; false when it no longer renders or applies, or no longer until heldUntil, as another
	// controller holds it.
	KeepLease(ctx context.Context, deliveryID uuid.UUID, heldUntil, leaseUntil time.Time) (bool, error)
	// ReleaseRoots lets go of a delivery HoldRoots held until heldUntil, if it still renders and no other controller
	// holds it since.
	ReleaseRoots(ctx context.Context, deliveryID uuid.UUID, heldUntil time.Time) error
	// StartRoot marks a waiting root of a delivery that renders, or a teardown that deletes, running, before its pod
	// starts; false when the root no longer waits, as another controller started it, or its delivery ended.
	StartRoot(ctx context.Context, rootID uuid.UUID) (bool, error)
	// UnstartRoot puts a root StartRoot marked running back to waiting, when its pod didn't start.
	UnstartRoot(ctx context.Context, rootID uuid.UUID) error
	// FailStart keeps a queued delivery's failed start and puts the delivery off until it is tried again.
	FailStart(ctx context.Context, deliveryID uuid.UUID, failed jobs.FailedStart) error
	// FailRootStart keeps a waiting root's failed start, with when it is tried again.
	FailRootStart(ctx context.Context, rootID uuid.UUID, failed jobs.FailedStart) error
	// ForgetRootStart forgets a root's failed start.
	ForgetRootStart(ctx context.Context, rootID uuid.UUID) error
	// KeepRootPodWait keeps what a running root's pod waits for, nil to forget it.
	KeepRootPodWait(ctx context.Context, rootID uuid.UUID, failed *jobs.FailedStart) error
	// WaitRoot says why a waiting root waits, until it starts.
	WaitRoot(ctx context.Context, rootID uuid.UUID, reason string) error
	// KeepImages keeps a delivery's image roots over those its claim planned: with the run a root takes its
	// artifact from.
	KeepImages(ctx context.Context, deliveryID uuid.UUID, images Images) error
	// KeepBuckets keeps a delivery's bucket roots over those its claim planned, as KeepImages does its image roots.
	KeepBuckets(ctx context.Context, deliveryID uuid.UUID, buckets Buckets) error
	// ReleaseRoutesClosed answers when the cluster route last served an environment's Helm root of release, other than
	// root rootID, which no longer runs, nor its delivery: the newest of when each such root, or its delivery, ended.
	// False when one of them may still reach the cluster, and when none ran.
	ReleaseRoutesClosed(ctx context.Context, environmentID uuid.UUID, release Release, rootID uuid.UUID) (time.Time, bool, error)
	// EndRoot ends a root that hasn't ended, in state with reason.
	EndRoot(ctx context.Context, rootID uuid.UUID, state RootState, reason string) error
	// KeepRootObjects adds, to the objects a root acted on, those of objects it doesn't hold yet, each with what it did
	// to it: a teardown's Kubernetes root's, those it deleted.
	KeepRootObjects(ctx context.Context, rootID uuid.UUID, objects []Object) error
	// TakeRootApply marks a running root whose render is in, or one whose apply a controller left, applying until
	// leaseUntil, and answers what its apply needs; false when it is neither, or its delivery no longer renders.
	TakeRootApply(ctx context.Context, rootID uuid.UUID, leaseUntil time.Time) (RootApply, bool, error)
	// RecordRoot ends a root's apply in state with reason, and adds what it applied to its environment's inventory,
	// in place of the same objects there.
	RecordRoot(ctx context.Context, rootID uuid.UUID, a RootApply, applied []Object, state RootState, reason string) error
	// JoinRenders keeps a rendering delivery's render, once: its roots' renders, in the order it planned them. It
	// answers why it can't when the delivery should fail for it: together they are larger than a render may be.
	JoinRenders(ctx context.Context, deliveryID uuid.UUID) (string, error)
	// Token records one of the delivery's tokens by its hash and hint, until expiresAt: each of its pods holds its own,
	// which names the pod's root.
	Token(ctx context.Context, deliveryID, rootID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error
	// Route finds the Helm root whose pod holds the token with hash tokenHash, while the token holds, the root hasn't
	// ended and its delivery renders, or its teardown deletes: the root and its environment, with the token's expiry as
	// its deadline. False for any other token.
	Route(ctx context.Context, tokenHash []byte) (Route, bool, error)
	// RouteOpen reports whether organization orgID's Helm root rootID still runs, as Route requires of its token's.
	RouteOpen(ctx context.Context, orgID, rootID uuid.UUID) (bool, error)
	// MarkRendering marks a queued delivery rendering and, for a delivery of a commit, its target's annotation In
	// progress; false when it is no longer queued.
	MarkRendering(ctx context.Context, deliveryID uuid.UUID) (bool, error)
	// SayDoing says what a rendering delivery's roots are doing, as its reason and, for a delivery of a commit, on
	// its target's annotation: nothing changes for one that says so already, or renders no more.
	SayDoing(ctx context.Context, deliveryID uuid.UUID, doing string) error
	// MarkDeleting marks a queued teardown deleting; false when it is no longer queued.
	MarkDeleting(ctx context.Context, deliveryID uuid.UUID) (bool, error)
	// Working lists the deliveries that render, those whose apply a controller left, and the teardowns no controller
	// holds.
	Working(ctx context.Context) ([]Working, error)
	// TakeApply marks a delivery that rendered, a queued resync, or a delivery whose apply a controller left, applying
	// until leaseUntil, and answers what its apply needs; false when it is none of those.
	TakeApply(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (Apply, bool, error)
	// Record records how an apply ended: the delivery's end, and, unless it had ended already, the environment's
	// inventory, health, revision and sync and, for a commit's, its target's annotation.
	Record(ctx context.Context, o Outcome) error
	// TakeTeardown holds a teardown that deletes until leaseUntil, once no controller holds it, and answers what its
	// environment holds; false when none may take it.
	TakeTeardown(ctx context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (Teardown, bool, error)
	// LookAgain holds a teardown that deletes until at, when the controller looks at what remains again.
	LookAgain(ctx context.Context, deliveryID uuid.UUID, at time.Time) error
	// EndTeardown ends a teardown in state with reason: one that succeeded ends its environment, unless a newer delivery
	// of it waits, which then holds nothing; one that failed leaves it holding remaining, Out of sync.
	EndTeardown(ctx context.Context, t Teardown, remaining []Object, state code.DeliveryState, reason string) error
	// Schedule looks at each live environment none of whose deliveries works or waits and that is due: one whose
	// failed delivery is due its next try, or one last looked at its drift interval ago, every where its target sets
	// none. It queues its teardown when its branch is gone or the default branch's targets no longer give it one, a
	// delivery of its branch's head when a try is due, and otherwise answers it to be compared, if it holds a
	// revision and is neither paused nor in error. It answers how many deliveries it queued.
	Schedule(ctx context.Context, every time.Duration) (int, []Observation, error)
	// Drifted queues the resync of an environment whose cluster differs from its render, saying how, and turns it Out
	// of sync; false when a delivery of it works or waits by now, it is paused, or it holds another revision. When a
	// release drifted, it queues a delivery of the environment's revision instead, whose Helm roots' pods upgrade.
	Drifted(ctx context.Context, o Observation, differences string, releasesDrifted bool) (bool, error)
	// Matched records that the cluster of an environment in dry mode holds its render: in sync again, unless its
	// Terraform roots' plans hold changes. It records nothing when a delivery of it works or waits by now, it is
	// paused, or it holds another revision.
	Matched(ctx context.Context, o Observation) error
	// RangeObservations lists the environments in sync, with no delivery working or waiting, neither paused nor being
	// deleted, that hold a Helm release of a registry's chart whose root names a range of versions, each with those
	// releases alone and without its render: what the look at version ranges reads.
	RangeObservations(ctx context.Context) ([]Observation, error)
	// Finish ends a delivery that hasn't ended, in state with reason, sets its target's annotation to match and deletes
	// its token; false when it had ended already.
	Finish(ctx context.Context, deliveryID uuid.UUID, state code.DeliveryState, reason string) (bool, error)
	// Deliveries finds the delivery of each of ids, the keys of pods: a delivery's own ID or one of its roots'. It
	// answers where each stands, and its repository, by the key.
	Deliveries(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Standing, error)
	// DropTokens deletes the tokens of deliveries that no longer render, and those that expired, and answers how many.
	DropTokens(ctx context.Context) (int64, error)
	// DropRenders deletes each environment's renders past its newest keep, but those of deliveries that haven't ended
	// and its last to succeed, and answers how many.
	DropRenders(ctx context.Context, keep int) (int64, error)
	// Progressing lists the live environments whose health is Progressing.
	Progressing(ctx context.Context) ([]Environment, error)
	// Objects lists what an environment holds, in order.
	Objects(ctx context.Context, environmentID uuid.UUID) ([]Object, error)
	// Releases lists the Helm releases an environment holds.
	Releases(ctx context.Context, environmentID uuid.UUID) ([]Release, error)
	// RecordRelease ends a Helm root's turn Succeeded, in one transaction that holds its environment: its
	// environment's inventory holds the objects its release holds now, held, in place of left, what it held before
	// that the release no longer does, and the environment holds the release as installed. The root keeps what its
	// release did to each object of held, and pruned, those of left that are gone.
	RecordRelease(ctx context.Context, rootID uuid.UUID, env Environment, r Release, held, left, pruned []Object) error
	// ForgetRelease ends a Helm root's turn Succeeded once its release is uninstalled, in one transaction that holds
	// its environment: the environment no longer holds the release, nor left, what the uninstall let go. Of left, the
	// root keeps those the uninstall deleted, pruned.
	ForgetRelease(ctx context.Context, rootID uuid.UUID, env Environment, r Release, left []Object) error
	// SetHealth records the health of an environment's objects and its own, and, when its own changed, sets the
	// annotation of its revision's delivery to report.
	SetHealth(ctx context.Context, environmentID uuid.UUID, objects []Object, health code.Health, report code.AnnotationInput) error
}

// Render is one of a delivery's pods, as its organization's job namespace starts it, its commit checked out first
// when Checkout says so: its Terraform part, or without one Cobranch's own command with Args. ID is its key: the ID of
// the root it runs, or of the teardown whose Terraform roots it destroys.
type Render struct {
	ID, OrgID uuid.UUID
	// Args are Cobranch's command line, its subcommand first: `render`, `release`, `image` or `bucket`.
	Args     []string
	Checkout bool
	// Env is what the pod's containers get: the token among them. The cluster keeps it in the pod's Secret.
	Env map[string]string
	// MaskedValues are the values its logs never show: the token, and the secrets its Terraform roots' environments
	// name.
	MaskedValues []string
	Timeout      time.Duration
	// Terraform is what the pod runs of Terraform; nil for one that renders.
	Terraform *TerraformPod
	// Artifact is the artifact an image root's or a bucket root's pod unpacks, which gets a volume of its size at its Target; nil
	// without one.
	Artifact *jobs.TakenArtifact
	// Subject is what the pod runs for: the delivery, its environment and the root.
	Subject runner.Subject
}

// Pods runs the render pods in the organizations' job namespaces: the job cluster's.
type Pods interface {
	// Prepare makes the organization's job namespace ready, creating or updating it and what it holds.
	Prepare(ctx context.Context, orgID uuid.UUID) error
	// StartRender creates the pod and its Secret, unless they are there already; runner.ErrNoRoom when the quota
	// refuses it, runner.ErrRefused when the cluster refuses its spec.
	StartRender(ctx context.Context, r Render) error
	// Renders reports the organization's deliveries' pods, by their keys.
	Renders(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]runner.Pod, error)
	// RenderLogs reads each of the containers' logs of the pod with key id, at most limit bytes each, its masked
	// values hidden, by container; none for a pod that is gone.
	RenderLogs(ctx context.Context, orgID, id uuid.UUID, limit int64) (map[string][]byte, error)
	// RemoveRender deletes the pod with key id, and its Secret with it.
	RemoveRender(ctx context.Context, orgID, id uuid.UUID) error
	// Namespaces lists the organizations that have a job namespace.
	Namespaces(ctx context.Context) ([]uuid.UUID, error)
}

// ErrRefused is a render, or an environment's namespace, the cluster won't take: Apply and Prepare wrap it with why,
// and the delivery fails, saying so.
var ErrRefused = errors.New("refused")

// Target is a cluster, as deliveries apply to it and teardowns delete from it: this installation's own, as a listed
// repository delivers into it, or another, which Clusters opens.
type Target interface {
	// Capabilities are the cluster's Kubernetes version and the API versions it serves, which a root reads to know the
	// cluster answers before its pod runs.
	Capabilities(ctx context.Context) (string, []string, error)
	// Prepare makes the environment's namespace when it is missing and the delivery's credentials may, labelled, and
	// refuses one that is another environment's (ErrRefused).
	Prepare(ctx context.Context, env Environment) error
	// Apply applies the render to the environment's namespace, all of it or, when an object is refused (ErrRefused),
	// none of it, and answers what it applied, in order: on an error partway too.
	Apply(ctx context.Context, env Environment, manifests []byte) ([]Object, error)
	// Drift lists how the environment's namespace differs from the render, one difference an object, and nothing when
	// applying the render would change nothing. It changes nothing.
	Drift(ctx context.Context, env Environment, manifests []byte) ([]string, error)
	// Prune deletes what previous holds and current doesn't, when it is still the environment's, and answers what
	// it deleted or found gone, on an error too.
	Prune(ctx context.Context, env Environment, previous, current []Object) ([]Object, error)
	// Health reads the objects' healths, in order, and the worst of them.
	Health(ctx context.Context, objects []Object) ([]Object, code.Health, error)
	// Teardown deletes those of objects that are still the environment's, CRDs never, and answers which of them the
	// cluster no longer holds, one gone already counting as deleted, and which remain, as finalizers hold them.
	Teardown(ctx context.Context, env Environment, objects []Object) (gone, remaining []Object, err error)
	// Release deletes the environment's namespace if Cobranch made it, and answers whether it is gone, or was never
	// Cobranch's.
	Release(ctx context.Context, env Environment) (bool, error)
	// API is the cluster's API server, which a Helm root's pod reaches through the cluster route: its address, and a
	// transport that adds the target's credentials, or its impersonation, to each request that carries none.
	API() (*url.URL, http.RoundTripper)
	// ReleaseDrift lists how the cluster differs from release r as the environment delivered it: a release that is
	// gone, at another revision, not deployed, or of other digests, and each object of its newest revision that
	// Helm applying it again would change. It changes nothing.
	ReleaseDrift(ctx context.Context, r Release) ([]string, error)
	// Disown makes those of objects that carry the environment's label no longer its, keeping all else of them: what
	// a release took over from the environment's earlier renders.
	Disown(ctx context.Context, env Environment, objects []Object) error
}

// Charts reads which versions of a chart that isn't a commit's its chart repository or registry offers now, for the
// look at a Helm root whose version is a range: charts.Look, which reaches no address in the ranges job pods may not
// reach.
type Charts interface {
	// Newest is the newest version of source's chart that source's version admits, read from the chart repository's
	// index or the registry's tags, without downloading the chart.
	Newest(ctx context.Context, source ChartSource) (string, error)
}

// OwnCluster is this installation's own cluster, which takes only the repositories its operator listed: the in-cluster
// adapter's.
type OwnCluster interface {
	// Lists is whether the operator listed repository repoID, whose environments then deliver into the cluster.
	Lists(repoID uuid.UUID) bool
	// Target is the cluster as env, of a repository the operator listed, delivers into it: in the namespace Cobranch
	// owns for env, as the account Cobranch makes there.
	Target(env Environment) (Target, error)
}

// Clusters opens the other clusters, each through a kubeconfig: the remote adapter's.
type Clusters interface {
	// Open is the cluster kubeconfig reaches; ErrRefused, saying why, for one it won't use.
	Open(ctx context.Context, kubeconfig []byte) (Target, error)
}

// Secrets hands a principal the values of the secrets it may read, labelled: secrets.Service's Receive.
type Secrets interface {
	Receive(ctx context.Context, principalID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error)
}

// Archive keeps ended renders' logs: the object store.
type Archive interface {
	// Put writes the log of a container of one of a delivery's pods, by the pod's key.
	Put(ctx context.Context, repoID, id uuid.UUID, container string, log []byte) error
}

// Settings are the installation's for deliveries.
type Settings struct {
	// RunsPods is whether the installation runs pods: a delivery renders in one.
	RunsPods bool
	// Lease is how long a claim holds a queued delivery, or an apply a delivery, before another controller may take
	// it.
	Lease time.Duration
	// Timeout is how long a root's render may take, and TerraformTimeout how long one Terraform root may, in its
	// pod: to plan and apply for a delivery, or to be destroyed for a teardown. ImageTimeout is how long an image
	// root's copy, or a bucket root's upload, may take.
	Timeout, TerraformTimeout, ImageTimeout time.Duration
	// RESTURL is the REST API's URL, as render pods reach it; GitURL the Git server's; ClusterRouteURL the cluster
	// route's, through which a Helm root's pod reaches its environment's cluster, empty where the installation serves
	// none.
	RESTURL, GitURL, ClusterRouteURL string
	// ClusterRouteCutTimeout is how long past a root's end its pod's requests may still be in flight on the cluster
	// route, which cuts them by then.
	ClusterRouteCutTimeout time.Duration
	// LogLimit is the most of each render container's log the archive keeps, in bytes.
	LogLimit int64
	// VanishGrace is how long a rendering delivery may show no pod before it fails.
	VanishGrace time.Duration
	// HealthEvery is how often a Progressing environment's health is read again.
	HealthEvery time.Duration
	// KeepRenders is how many renders each environment keeps; a sweep deletes older ones.
	KeepRenders int
	// DriftInterval is how often each environment is compared with its cluster, where its target sets none;
	// TeardownTimeout how long a teardown waits for what it deleted to go.
	DriftInterval, TeardownTimeout time.Duration
	// VersionRangeInterval is how often FollowRanges runs; a chart whose reads failed n times in a row waits it doubled
	// n times, at most DriftInterval, before it is read again.
	VersionRangeInterval time.Duration
}

// Service delivers the deliveries.
type Service struct {
	store     Store
	pods      Pods
	own       OwnCluster
	clusters  Clusters
	secrets   Secrets
	archive   Archive
	charts    Charts
	artifacts Artifacts
	settings  Settings
	now       func() time.Time

	mu sync.Mutex
	// lastHealthRead is when each Progressing environment's health was last read.
	lastHealthRead map[uuid.UUID]time.Time
	// routes are the clusters the cluster route reached for each Helm root, by the root's ID.
	routes map[uuid.UUID]routedTarget
	// chartBackoffs are the charts whose reads failed at the look at version ranges, and when each is read again.
	chartBackoffs map[ChartSource]chartBackoff
}

// Ports are what a Service works through. An installation that lets no repository into its own cluster has no Own:
// nil, and deliveries to it fail, saying so; one that runs no pods has NoPods. Without Charts, nothing looks for a
// newer chart in a Helm root's range between deliveries.
type Ports struct {
	Store    Store
	Pods     Pods
	Own      OwnCluster
	Clusters Clusters
	Secrets  Secrets
	Archive  Archive
	Charts   Charts
	// Artifacts finds the run an image root takes an artifact from.
	Artifacts Artifacts
}

// Artifacts finds the runs that keep artifacts: the runner's store.
type Artifacts interface {
	// Keeper finds the latest run of the repository's job at a commit, and the artifact of that name it kept.
	Keeper(ctx context.Context, repoID uuid.UUID, sha, job, artifact string) (runner.Keeper, error)
}

// NewService returns a Service that renders the store's deliveries in pods and applies them to this installation's
// cluster, or to the one a target's kubeconfig, a secret it reads, reaches, keeping the renders' logs in the archive.
func NewService(p Ports, settings Settings) *Service {
	return &Service{store: p.Store, pods: p.Pods, own: p.Own, clusters: p.Clusters, secrets: p.Secrets, archive: p.Archive,
		charts: p.Charts, artifacts: p.Artifacts, settings: settings, now: time.Now, lastHealthRead: map[uuid.UUID]time.Time{}, routes: map[uuid.UUID]routedTarget{},
		chartBackoffs: map[ChartSource]chartBackoff{}}
}

// SetClock replaces the Service's clock, for tests.
func (s *Service) SetClock(now func() time.Time) { s.now = now }
