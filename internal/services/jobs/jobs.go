// Package jobs is the domain of a repository's jobs: what /cobranch.yaml declares under jobs, the events that trigger
// them, and the runs they queue. It holds the types every part of Cobranch reads jobs and runs through, and the pure
// rules that match a job to an event; parsing the file is package code's, keeping runs is a store's
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx).
package jobs

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Kind is the kind of work a job does: one of a pod, a script, a webhook or an agent's task.
type Kind string

// The kinds of work.
const (
	KindPod     Kind = "pod"
	KindScript  Kind = "script"
	KindWebhook Kind = "webhook"
	KindAgent   Kind = "agent"
)

// MaxTimeout is the longest a run of any job may take, whatever the installation allows.
const MaxTimeout = 24 * time.Hour

// DefaultPermissions are what a run's token may do when its job lists no permissions: read the repository and set
// annotations, sorted as a job's permissions are.
var DefaultPermissions = []string{"annotations.write", "repo.read"}

// Job is one job as a /cobranch.yaml declares it under jobs, by its name: its triggers, its work, the secrets it
// receives, what its runs' tokens may do and how long a run may take.
type Job struct {
	// Name is the job's key under jobs: its principal's name in its repository and the annotation its runs report.
	Name string `json:"name"`
	// On is what triggers it.
	On Triggers `json:"on"`
	// Pod is a Kubernetes pod spec, as JSON; nil unless the job runs a pod.
	Pod json.RawMessage `json:"pod,omitempty"`
	// Script is a Bash script, run in Image; empty unless the job runs a script.
	Script string `json:"script,omitempty"`
	// Image is the container image a script runs in; empty for the installation's script image.
	Image string `json:"image,omitempty"`
	// Webhook is where the job posts its runs; nil unless the job is a webhook.
	Webhook *Webhook `json:"webhook,omitempty"`
	// Agent is the agent whose task each run is; nil unless the job names one.
	Agent *Agent `json:"agent,omitempty"`
	// Secrets maps environment variables to the IDs of the secrets whose values they carry.
	Secrets map[string]uuid.UUID `json:"secrets,omitempty"`
	// Permissions are what a run's token may do, within the repository's job ceiling, sorted.
	Permissions []string `json:"permissions"`
	// Timeout is how long a run may take; zero for the installation's default.
	Timeout Duration `json:"timeout,omitempty"`
	// Checkout is whether a run's pod fetches its commit into /workspace first.
	Checkout bool `json:"checkout"`
	// Queue names the queue of the repository the job's runs wait their turn in, one run of the queue at a time, in
	// the order they joined it, never superseding or superseded; empty for a job whose newer run supersedes its older.
	Queue string `json:"queue,omitempty"`
	// Artifacts are the directories a run keeps, by name.
	Artifacts []Artifact `json:"artifacts,omitempty"`
	// Takes are the artifacts of the file's other jobs a run receives before it starts.
	Takes []TakenArtifact `json:"takes,omitempty"`
	// Cloud is the clouds a run's containers find themselves signed in to; nil for none.
	Cloud *Cloud `json:"cloud,omitempty"`
}

// Cloud is the clouds a job's runs sign in to, each by the trust its owner gave the installation's ID tokens.
type Cloud struct {
	Google *GoogleCloud `json:"google,omitempty"`
}

// GoogleCloud is the Google Cloud identity a job's runs take, with no key: a workload identity pool's provider that
// trusts the installation's issuer, and the service account they act as, if any.
type GoogleCloud struct {
	// Provider is the provider's resource name: projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>.
	Provider string `json:"provider"`
	// ServiceAccount is the email of the service account the runs impersonate; empty to act as the federated identity.
	ServiceAccount string `json:"serviceAccount,omitempty"`
}

// Audience is the audience of the ID token the provider takes, and of its exchange at Google's token service.
func (g GoogleCloud) Audience() string { return "//iam.googleapis.com/" + g.Provider }

// TakenArtifact is another job's artifact a run receives, unpacked into a directory of its own.
type TakenArtifact struct {
	Name string `json:"name"`
	// Job is the file's job that keeps it.
	Job string `json:"job"`
	// Target is the directory, where Cobranch mounts a volume that holds the artifact's files.
	Target string `json:"target"`
	// Required fails the run when Job's run of the commit kept none.
	Required bool `json:"required"`
	// RunNumber is the run that kept it and Size its archive's bytes, once the run starts: 0 when none was kept.
	RunNumber int64 `json:"runNumber,omitempty"`
	Size      int64 `json:"size,omitempty"`
}

// Artifact is a directory a job's run keeps as one archive, named among its repository's jobs' artifacts.
type Artifact struct {
	Name string `json:"name"`
	// Source is the directory, where Cobranch mounts an empty volume of Size bytes: the installation's default when 0.
	// One in the workspace gets no volume, and its archive is held to Size.
	Source string `json:"source"`
	Size   int64  `json:"sizeBytes,omitempty"`
	// SaveOnFailures keeps it when the run fails too.
	SaveOnFailures bool `json:"saveOnFailures,omitempty"`
	// Retention is how long it is kept, from MinArtifactRetention up; the installation's default when 0.
	Retention Duration `json:"retention,omitempty"`
	// Required fails the run when it can't be kept: its directory ends empty, or its upload fails.
	Required bool `json:"required"`
}

// MinArtifactRetention is the shortest a job may keep an artifact: long enough for the commit's jobs and deliveries
// that take it to start.
const MinArtifactRetention = time.Hour

// Kind is the kind of work the job does.
func (j Job) Kind() Kind {
	switch {
	case j.Agent != nil:
		return KindAgent
	case j.Webhook != nil:
		return KindWebhook
	case j.Pod != nil:
		return KindPod
	default:
		return KindScript
	}
}

// Webhook is where a webhook job posts its runs, signed with the value of a secret.
type Webhook struct {
	URL             string    `json:"url"`
	SigningSecretID uuid.UUID `json:"signingSecret"`
}

// Agent is the agent a job's runs are tasks of, by its name, the repository's agent first and then the
// organization's, and what each run asks of it beside the agent's own standing instructions. The agent's image, model
// and secrets are its own.
type Agent struct {
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
}

// Triggers are the events that trigger a job; a nil field never does.
type Triggers struct {
	Push       *PushTrigger       `json:"push,omitempty"`
	Tag        *TagTrigger        `json:"tag,omitempty"`
	Annotation *AnnotationTrigger `json:"annotation,omitempty"`
	Review     *ReviewTrigger     `json:"review,omitempty"`
	Event      *EventTrigger      `json:"event,omitempty"`
	Schedule   []Schedule         `json:"schedule,omitempty"`
	Manual     *ManualTrigger     `json:"manual,omitempty"`
}

// PushTrigger fires when a push creates or moves a branch that Branches matches, every branch without patterns.
type PushTrigger struct {
	Branches []string `json:"branches,omitempty"`
}

// TagTrigger fires when a push creates or moves a tag that Tags matches, every tag without patterns.
type TagTrigger struct {
	Tags []string `json:"tags,omitempty"`
}

// AnnotationTrigger fires when an annotation that Names lists reaches a status Statuses lists, on the head of a live
// branch that Branches matches.
type AnnotationTrigger struct {
	Names    []string `json:"names"`
	Statuses []string `json:"statuses"`
	Branches []string `json:"branches,omitempty"`
}

// ReviewTrigger fires when a review of a state States lists is submitted on the head of a branch Branches matches.
type ReviewTrigger struct {
	States   []string `json:"states"`
	Branches []string `json:"branches,omitempty"`
}

// EventTrigger fires when a principal posts an event that Names lists.
type EventTrigger struct {
	Names []string `json:"names"`
}

// Schedule fires at each slot of a five-field cron expression, in UTC.
type Schedule struct {
	Cron string `json:"cron"`
}

// ManualTrigger lets a principal with jobs.run start the job on a branch.
type ManualTrigger struct{}

// Duration is a time.Duration that JSON keeps as Go writes durations, such as "30m0s".
type Duration time.Duration

// MarshalJSON writes d as Go writes durations.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String()) //nolint:wrapcheck // a string always marshals
}

// UnmarshalJSON reads d as Go writes durations.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err //nolint:wrapcheck // json's own error, returned to json
	}
	duration, err := time.ParseDuration(s)
	if err != nil {
		return err //nolint:wrapcheck // time's own error, returned to json
	}
	*d = Duration(duration)
	return nil
}

// OutsidePushes is what happens to the work of a tip pushed from outside the repository's organization: its runs, and
// whatever else follows a push.
type OutsidePushes string

// What outside pushes do.
const (
	// OutsideWait leaves their runs Waiting until a member starts each.
	OutsideWait OutsidePushes = "wait"
	// OutsideRun queues them like any other.
	OutsideRun OutsidePushes = "run"
)

// DefaultCeiling is the repository role every job stays within when /cobranch.yaml names none.
const DefaultCeiling = "Automation"

// RepositorySettings are what the default branch's /cobranch.yaml says under repository: outsidePushes, and jobs'
// ceiling.
type RepositorySettings struct {
	// OutsidePushes is what happens to the work of tips pushed from outside the organization.
	OutsidePushes OutsidePushes `json:"outsidePushes"`
	// Ceiling names the repository role whose permissions bound every job's, repository.jobs.ceiling.
	Ceiling string `json:"ceiling"`
}

// DefaultRepositorySettings are a repository's when its default branch's /cobranch.yaml says nothing of them.
var DefaultRepositorySettings = RepositorySettings{Ceiling: DefaultCeiling, OutsidePushes: OutsideWait}

// EventKind is what happened that may trigger jobs.
type EventKind string

// The kinds of events.
const (
	EventPush       EventKind = "push"
	EventTag        EventKind = "tag"
	EventAnnotation EventKind = "annotation"
	EventReview     EventKind = "review"
	EventPosted     EventKind = "event"
	EventSchedule   EventKind = "schedule"
	EventManual     EventKind = "manual"
)

// Event is something that happened in a repository, which triggers the jobs whose triggers match it.
type Event struct {
	Kind   EventKind `json:"kind"`
	RepoID uuid.UUID `json:"-"`
	// SHA is the commit runs execute at.
	SHA string `json:"sha"`
	// Ref is the branch or tag the event happened on, in full: refs/heads/… or refs/tags/….
	Ref string `json:"ref"`
	// Name is the annotation's name, the posted event's, or the job's for a schedule or a manual start, which trigger
	// only the job they name.
	Name string `json:"name,omitempty"`
	// State is the annotation's status, or the review's state.
	State string `json:"state,omitempty"`
	// ActorID is who caused it: the pusher, the annotation's or review's principal, the poster or the starter.
	ActorID uuid.UUID `json:"actor,omitzero"`
	// PushID is the push that caused it, for a push or a tag.
	PushID uuid.UUID `json:"push,omitzero"`
	// CauseRunID is the run that set the annotation, for an annotation another run set.
	CauseRunID uuid.UUID `json:"causeRun,omitzero"`
	// Data is what a posted event carries, any JSON up to MaxEventData bytes, which a run reads as event.json's data.
	Data json.RawMessage `json:"data,omitempty"`
	// Slot is the minute a schedule fired for.
	Slot time.Time `json:"slot,omitzero"`
	// Candidate is the merge queue's candidate that an event on its hidden branch is on; nil for any other event.
	Candidate *Candidate `json:"candidate,omitempty"`
}

// Candidate is a merge queue's candidate, as a run on it reads it in event.json: its number, the queued branch and the
// head it was queued at, and the default branch's tip that the candidate merges it into. A job's triggers match the
// queued branch's name, so a candidate runs what a push of its branch runs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx, "What runs on a
// candidate").
type Candidate struct {
	Number int64  `json:"number"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
	Base   string `json:"base"`
}

// MaxEventData is the most a posted event's data may take, in bytes.
const MaxEventData = 64 << 10

// State is where a run stands.
type State string

// The states of a run.
const (
	// StateWaiting waits for a member to start it: its tip was pushed from outside the organization.
	StateWaiting State = "waiting"
	// StateQueued waits for the controller.
	StateQueued State = "queued"
	// StateRunning runs.
	StateRunning State = "running"
	// StateSucceeded ended well.
	StateSucceeded State = "succeeded"
	// StateFailed ended badly, or never started.
	StateFailed State = "failed"
	// StateCancelled was cancelled, or superseded by a newer run.
	StateCancelled State = "cancelled"
)

// Active reports whether a run in state s has yet to end.
func (s State) Active() bool {
	return s == StateWaiting || s == StateQueued || s == StateRunning
}

// Step is one of a run's pod's containers, in the order they run: the checkout's, then the job's init containers', then
// its containers'. A run's page lists them, each with its log.
type Step struct {
	// Name is the container's: cobranch-checkout for the checkout's, main for a script's, and as the job names them for
	// a pod's.
	Name  string
	State StepState
	// ExitCode is how it exited, once it ended; 0 until then.
	ExitCode int32
	// Reason is what the cluster says of why it ended or waits, such as OOMKilled or ImagePullBackOff, or that its run's
	// end stopped it; empty when it says nothing more than its state.
	Reason string
	// StartedAt is when it started, and EndedAt when it ended; nil until then.
	StartedAt, EndedAt *time.Time
}

// StepState is where a step stands.
type StepState string

// The states of a step. One still waiting when its run ended never ran.
const (
	StepWaiting   StepState = "waiting"
	StepRunning   StepState = "running"
	StepSucceeded StepState = "succeeded"
	StepFailed    StepState = "failed"
)

// StepsStarted is when the earliest of steps started; nil while none has. A run waits until then. First it waits in
// its queue, then for its pod to start.
func StepsStarted(steps []Step) *time.Time {
	var first *time.Time
	for _, s := range steps {
		if s.StartedAt != nil && (first == nil || s.StartedAt.Before(*first)) {
			first = s.StartedAt
		}
	}
	return first
}

// LogLine is one whole line of a container's log, as a running job's page receives it while the container writes it.
type LogLine struct {
	// Text is the line, without its newline.
	Text string
	// At is when the cluster logged it. It is zero for a log whose lines carry no times.
	At time.Time
}

// Stamp splits a line of a run's log into the time it was logged and its text, as the controller keeps them: the time in
// RFC 3339 and a space before the text, as Kubernetes reads a container's log with timestamps. ok is false for a line
// without one, such as a line of a log kept before logs kept their times, or one the log's limit cut short.
func Stamp(line []byte) (at time.Time, text []byte, ok bool) {
	stamp, text, found := bytes.Cut(line, []byte(" "))
	if !found { // an empty line the limit cut before its space, or a stamp alone
		stamp = bytes.TrimSuffix(line, []byte("\n"))
		text = line[len(stamp):]
	}
	at, err := time.Parse(time.RFC3339Nano, string(stamp))
	if err != nil {
		return time.Time{}, line, false
	}
	return at, text, true
}
