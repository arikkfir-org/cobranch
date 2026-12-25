// Package runner is the controller's domain: it takes the queued runs of pods and scripts, starts each in its
// organization's job namespace with the secrets its job may read and a token of its own, follows it to its end, keeps
// its logs and ends it with its pod's outcome; it posts webhook runs to their receivers, signed, with a token to
// report with; and it assigns the runs of jobs that name agents to those agents as tasks, and ends each as its task
// ends. It reaches the runs, the cluster, the secrets, the object store and the receivers only through its
// ports (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "Where a run
// executes").
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/secrets"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/runner")

// Run is a queued run the controller claimed: its job's definition as it was queued, and what names it.
type Run struct {
	ID, OrgID, RepoID, JobID uuid.UUID
	Number                   int64
	// JobName is the job's name.
	JobName           string
	OrgSlug, RepoSlug string
	SHA, Ref          string
	// Event is what triggered the run, as the run recorded it: event.json's data.
	Event json.RawMessage
	// Definition is the job as it was declared when the run was queued.
	Definition jobs.Job
	// QueuedAt is when the run was queued, which a webhook run's tries and timeout count from.
	QueuedAt time.Time
	// StartFailedAt is when its start first failed, of StartAttemptCount failures in a row; nil for none.
	StartFailedAt     *time.Time
	StartAttemptCount int
}

// Running is a run that runs: what the controller follows it by.
type Running struct {
	ID, OrgID, RepoID uuid.UUID
	Number            int64
	StartedAt         time.Time
	// Timeout is the timeout its job declared; zero for the installation's default.
	Timeout time.Duration
	// PodWait is what is kept of its pod waiting for the cluster; nil for nothing.
	PodWait *jobs.StartProblem
	// StepsStartedAt is when its first step started, as kept; nil until the controller keeps it.
	StepsStartedAt *time.Time
}

// Store keeps the runs: postgres's.
type Store interface {
	// Claim claims the queued run that waited longest and that no controller holds, until leaseUntil, or answers
	// false when none waits.
	Claim(ctx context.Context, leaseUntil time.Time) (Run, bool, error)
	// Token records the run's token by its hash and hint, until expiresAt, replacing one made before.
	Token(ctx context.Context, runID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error
	// Defer puts a queued run off until until, with why.
	Defer(ctx context.Context, runID uuid.UUID, until time.Time, reason string) error
	// FailStart keeps a queued run's failed start and puts the run off until it is tried again; once stalled, its
	// job's annotation says so.
	FailStart(ctx context.Context, runID uuid.UUID, failed jobs.FailedStart) error
	// MarkRunning marks a queued run running and its job's annotation In progress; false when it is no longer queued.
	MarkRunning(ctx context.Context, runID uuid.UUID) (bool, error)
	// Finish ends a run that hasn't ended, in state with reason, sets its job's annotation to match and deletes its
	// token; false when it had ended already.
	Finish(ctx context.Context, runID uuid.UUID, state jobs.State, reason string) (bool, error)
	// Running lists the runs of pods and scripts that run, and none of a webhook's or an agent's.
	Running(ctx context.Context) ([]Running, error)
	// RunningWebhooks lists the webhook runs that run: delivered, waiting for their receivers to report.
	RunningWebhooks(ctx context.Context) ([]Running, error)
	// Runs finds those of ids that are runs: where each stands, and its repository.
	Runs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Standing, error)
	// Organizations answers which of ids are organizations still.
	Organizations(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)
	// DropTokens deletes the tokens of runs that ended without the controller (a member cancelled them, a newer run
	// superseded them), and the tokens that expired, and answers how many.
	DropTokens(ctx context.Context) (int64, error)
	// Scheduled lists the repositories whose default branch's /cobranch.yaml declares jobs with schedules, with those
	// jobs.
	Scheduled(ctx context.Context) ([]Scheduled, error)
	// QueueSlot queues the run that a slot of the schedule of the repository's job fires, at its default branch's head,
	// unless a controller queued that slot already: false then.
	QueueSlot(ctx context.Context, repoID uuid.UUID, job string, slot time.Time) (bool, error)
	// DropSlots deletes the slots queued before a time, and answers how many.
	DropSlots(ctx context.Context, before time.Time) (int64, error)
	// KeepPodWait keeps what a running run's pod waits for, nil to forget it; once stalled, its job's annotation
	// says it can't start yet, and In progress again once forgotten.
	KeepPodWait(ctx context.Context, runID uuid.UUID, failed *jobs.FailedStart) error
	// KeepSteps keeps the run's steps as they stood when it ended, in place of any it kept before, and when its first
	// step started, unless it kept that already.
	KeepSteps(ctx context.Context, runID uuid.UUID, steps []jobs.Step) error
	// KeepStepsStart keeps when the run's first step started, unless it kept that already.
	KeepStepsStart(ctx context.Context, runID uuid.UUID, at time.Time) error
	// JobAgent finds the agent a job of the repository names: the repository's own of that name, unless it is retired,
	// and otherwise the organization's; ErrNoAgent when neither has one that works.
	JobAgent(ctx context.Context, repoID uuid.UUID, name string) (JobAgent, error)
	// StartTask marks a queued run of a job that names an agent running and assigns the agent the run's task, as the
	// job, at the run's commit, in one go; false when the run is no longer queued, when it assigns nothing.
	StartTask(ctx context.Context, run Run, t RunTask) (bool, error)
	// AgentRuns lists the runs of jobs that name agents that run, each with where its task stands.
	AgentRuns(ctx context.Context) ([]AgentRun, error)
	// CancelTask cancels the run's task, unless it ended, as the run's job, saying why, and answers whether it did.
	CancelTask(ctx context.Context, runID uuid.UUID, reason string) (bool, error)
	// CancelOrphanTasks cancels the tasks whose runs ended without them, which a member cancelled or a newer run
	// superseded, each as its run's job, and answers how many.
	CancelOrphanTasks(ctx context.Context) (int64, error)
}

// Scheduled is a repository whose default branch declares jobs with schedules: those jobs.
type Scheduled struct {
	RepoID uuid.UUID
	Jobs   []jobs.Job
}

// Standing is where a run stands, and its repository.
type Standing struct {
	RepoID uuid.UUID
	State  jobs.State
	// EndedAt is when it ended; nil while it hasn't.
	EndedAt *time.Time
}

// Secrets hands a principal the values of the secrets it may read, labelled: secrets.Service's Receive.
type Secrets interface {
	Receive(ctx context.Context, principalID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error)
}

// Launch is a run as the cluster starts it: its pod, its Secret's data, and how long it may take.
type Launch struct {
	Run Run
	// Pod is the job's pod spec, as JSON; nil for a script, which runs Script in Image.
	Pod    json.RawMessage
	Script string
	Image  string
	// Env is every variable each container gets: Cobranch's, the token among them, and the job's secrets. The
	// cluster keeps it in the run's Secret.
	Env map[string]string
	// ContainerEnv is the variables one container alone gets, by the container's name, kept in the run's Secret too:
	// what the others must not see.
	ContainerEnv map[string]map[string]string
	// MaskedValues are the values the run's logs never show: the token and the secrets.
	MaskedValues []string
	Checkout     bool
	Timeout      time.Duration
	// Artifacts are the directories the run keeps, each with the size of its volume.
	Artifacts []jobs.Artifact
	// Takes are the artifacts of other runs the run receives, each with the run that kept it.
	Takes []jobs.TakenArtifact
	// Cloud is the clouds the run's containers find themselves signed in to; nil for none.
	Cloud *jobs.Cloud
}

// CloudContainer is the container of a run's pod that keeps the run signed in to its job's clouds, with a fresh ID
// token, for as long as the job's own run, and CloudSignInContainer the one that signs it in before they start:
// Cobranch's.
const (
	CloudContainer       = "cobranch-cloud"
	CloudSignInContainer = "cobranch-cloud-sign-in"
)

// CloudVariable holds the job's clouds, as JSON, for CloudContainer and CloudSignInContainer.
const CloudVariable = "COBRANCH_CLOUD"

// ArtifactsRestoreContainer is the container of a run's pod that puts the artifacts the run takes into their
// directories, before the job's own start: Cobranch's.
const ArtifactsRestoreContainer = "cobranch-artifacts-restore"

// TakesVariable holds the artifacts the run takes, as JSON, for ArtifactsRestoreContainer alone.
const TakesVariable = "COBRANCH_TAKES"

// ArtifactsContainer is the container of a run's pod that keeps its artifacts once the job's own end: Cobranch's.
const ArtifactsContainer = "cobranch-artifacts"

// ArtifactsCheckContainer is the container of a run's pod that checks, before the job's own start, that the run can
// keep its artifacts: a run that can't reach the API or the object store fails there.
const ArtifactsCheckContainer = "cobranch-artifacts-check"

// ArtifactsVariable holds the run's artifacts, as JSON, for ArtifactsContainer and ArtifactsCheckContainer alone.
const ArtifactsVariable = "COBRANCH_ARTIFACTS"

// Outcome is how a run's pod stands.
type Outcome int

// The outcomes of a run's pod.
const (
	// Pending is a pod that hasn't ended: waiting to be scheduled, pulling its images, or running.
	Pending Outcome = iota
	// Succeeded is a pod whose every container exited 0.
	Succeeded
	// Failed is a pod that ended otherwise; its Reason says how.
	Failed
)

// Pod is how a run's pod stands, as the cluster reports it.
type Pod struct {
	Outcome Outcome
	// Reason is how a failed pod failed: the first container that failed and its exit code, its deadline passed, or the
	// node lost it.
	Reason string
	// Steps are its containers, in the order they run, as they stand.
	Steps []jobs.Step
	// Wait is why the cluster hasn't started a pending pod; nil while it starts or runs.
	Wait *jobs.PodWait
}

// ErrNoRoom is a pod the organization's quota refuses for now: its run waits for others to end.
var ErrNoRoom = errors.New("no room in the organization's quota")

// Cluster runs the pods: the Kubernetes adapter's.
type Cluster interface {
	// Prepare makes the organization's job namespace ready for runs, creating or updating it and what it holds.
	Prepare(ctx context.Context, orgID uuid.UUID) error
	// Start creates the run's Secret and pod in its organization's namespace, unless they are there already; ErrNoRoom
	// when the quota refuses the pod.
	Start(ctx context.Context, l Launch) error
	// Pods reports the organization's runs' pods, by run ID: a run without one has none.
	Pods(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]Pod, error)
	// Logs reads each of the run's pod's containers' logs, at most limit bytes each, each line with its time before it
	// (jobs.Stamp) and the run's masked values hidden, by container; none for a pod that is gone.
	Logs(ctx context.Context, orgID, runID uuid.UUID, limit int64) (map[string][]byte, error)
	// Remove deletes the run's pod, and its Secret with it.
	Remove(ctx context.Context, orgID, runID uuid.UUID) error
	// Namespaces lists the organizations that have a job namespace.
	Namespaces(ctx context.Context) ([]uuid.UUID, error)
	// Drop deletes the organization's job namespace, and everything in it.
	Drop(ctx context.Context, orgID uuid.UUID) error
}

// Archive keeps ended runs' logs: the object store.
type Archive interface {
	// Put writes a run's container's log.
	Put(ctx context.Context, repoID, runID uuid.UUID, container string, log []byte) error
}

// LogScanner searches an ended run's logs, as the archive keeps them, for what looks like a secret when its repository
// is public, and keeps what it finds for the people who manage the repository: publication.LogScanner.
type LogScanner interface {
	Scan(ctx context.Context, orgID, repoID, runID uuid.UUID, logs map[string][]byte) error
}

// Settings are the installation's for runs.
type Settings struct {
	// RunsPods is whether runs execute pods at all: off, a pod's or a script's run fails.
	RunsPods bool
	// Lease is how long a claim holds a queued run before another controller may take it.
	Lease time.Duration
	// RoomRetry is how long a run the quota refused waits before it is tried again.
	RoomRetry time.Duration
	// DefaultTimeout is a run's timeout when its job names none; MaxTimeout caps every run's, within jobs.MaxTimeout.
	DefaultTimeout, MaxTimeout time.Duration
	// ScriptImage is the image a script runs in when its job names none.
	ScriptImage string
	// RESTURL is the REST API's URL, as runs reach it; GitURL the Git server's.
	RESTURL, GitURL string
	// LogLimit is the most of each container's log the archive keeps, in bytes.
	LogLimit int64
	// VanishGrace is how long a running run may show no pod before it fails: a new pod takes a moment to show.
	VanishGrace time.Duration
	// ArtifactSize is an artifact's volume's size, in bytes, when its job names none; MaxArtifactSize the most one may ask.
	ArtifactSize, MaxArtifactSize int64
}

// Service runs the runs.
type Service struct {
	store    Store
	cluster  Cluster
	secrets  Secrets
	archive  Archive
	poster   Poster
	authz    Authorizer
	settings Settings
	// scanner searches the logs the Service keeps; nil searches none.
	scanner LogScanner
	// artifactStore and artifactArchive hold the runs' artifacts; nil settles none.
	artifactStore   ArtifactStore
	artifactArchive ArtifactArchive
	now             func() time.Time
}

// NewService returns a Service that runs store's runs on cluster, with the secrets secrets hands over, keeping their
// logs in archive, posts webhook runs with poster, and checks with authz that an organization's agent a job names reads
// its repository.
func NewService(store Store, cluster Cluster, secrets Secrets, archive Archive, poster Poster, authz Authorizer, settings Settings) *Service {
	return &Service{store: store, cluster: cluster, secrets: secrets, archive: archive, poster: poster, authz: authz, settings: settings,
		now: time.Now}
}

// WithLogScanner has the Service search each run's logs with scanner as it keeps them, and answers the Service: the
// controller's searches the logs of public repositories' runs for secrets.
func (s *Service) WithLogScanner(scanner LogScanner) *Service {
	s.scanner = scanner
	return s
}

// SetClock replaces the Service's clock, for tests.
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// timeout is how long a run of job may take: its own timeout, or the installation's default, within the installation's
// most and jobs.MaxTimeout.
func (s *Service) timeout(job jobs.Job) time.Duration {
	t := time.Duration(job.Timeout)
	if t <= 0 {
		t = s.settings.DefaultTimeout
	}
	return min(t, s.settings.MaxTimeout, jobs.MaxTimeout)
}
