package runner

import "github.com/google/uuid"

// Subject is what a pod runs for, which the cluster writes on the pod for whoever inspects the cluster. A fact the
// pod has none of stays empty, and is left out.
type Subject struct {
	OrgSlug, RepoSlug string
	RepoID            uuid.UUID
	// Ref is the branch or tag it runs for, in full: refs/heads/… or refs/tags/….
	Ref, SHA string
	// JobID, JobName and RunNumber are a run's.
	JobID     uuid.UUID
	JobName   string
	RunNumber int64
	// The delivery, its environment and the root are a delivery's pod's; DeliveryKind is deliver, resync or teardown,
	// and RootKind helm, terraform, image, bucket or kubernetes.
	DeliveryID         uuid.UUID
	DeliveryNumber     int64
	DeliveryKind       string
	EnvironmentID      uuid.UUID
	EnvironmentName    string
	RootName, RootKind string
	// AgentID and TaskNumber are a task's.
	AgentID    uuid.UUID
	TaskNumber int64
}

// Subject is what r's pod runs for.
func (r Run) Subject() Subject {
	return Subject{OrgSlug: r.OrgSlug, RepoSlug: r.RepoSlug, RepoID: r.RepoID, Ref: r.Ref, SHA: r.SHA, JobID: r.JobID,
		JobName: r.JobName, RunNumber: r.Number}
}
