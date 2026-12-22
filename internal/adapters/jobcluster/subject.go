package jobcluster

import (
	"strconv"

	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"cobranch.dev/internal/services/runner"
)

// The keys that say what a pod runs for, beside the label of its workload (labelRun, labelDelivery, labelTask), which
// the controller selects by. Each is a label, which a selector takes, unless its value can't be one.
const (
	// labelWorkload is the kind of pod: run, delivery or task.
	labelWorkload         = "cobranch.dev/workload"
	labelOrganizationSlug = "cobranch.dev/organization-slug"
	// labelRepository is the repository's ID.
	labelRepository     = "cobranch.dev/repository"
	labelRepositorySlug = "cobranch.dev/repository-slug"
	labelCommit         = "cobranch.dev/commit"
	// labelJob is the job's ID: its name, which may hold a '/', is annotationJobName.
	labelJob       = "cobranch.dev/job"
	labelRunNumber = "cobranch.dev/run-number"
	// labelDeliveryID is the delivery's ID: labelDelivery holds its root's, which the pod is named after.
	labelDeliveryID      = "cobranch.dev/delivery-id"
	labelDeliveryNumber  = "cobranch.dev/delivery-number"
	labelDeliveryKind    = "cobranch.dev/delivery-kind"
	labelEnvironmentName = "cobranch.dev/environment-name"
	labelRoot            = "cobranch.dev/root"
	labelRootKind        = "cobranch.dev/root-kind"
	// labelAgent is the agent's ID.
	labelAgent      = "cobranch.dev/agent"
	labelTaskNumber = "cobranch.dev/task-number"
	// annotationJobName and annotationRef are never labels: a job's name and a ref hold a '/'.
	annotationJobName = "cobranch.dev/job-name"
	annotationRef     = "cobranch.dev/ref"
)

// describe writes on meta what a pod of the kind workload runs for: orgID's organization and s. Whoever operates the
// cluster reads a pod by them and selects pods with them, where the pod's own label holds one ID alone. Each fact is a
// label, except a value that can't be a label's, which is an annotation under the same key, whole. Runs', deliveries'
// and tasks' pods all get theirs here, so one key means one thing on each.
func describe(meta *metav1.ObjectMeta, workload string, orgID uuid.UUID, s runner.Subject) {
	if meta.Labels == nil {
		meta.Labels = map[string]string{}
	}
	meta.Labels[labelManagedBy], meta.Labels[labelWorkload] = "cobranch", workload
	facts := []struct{ key, value string }{
		{labelOrganization, idText(orgID)}, {labelOrganizationSlug, s.OrgSlug},
		{labelRepository, idText(s.RepoID)}, {labelRepositorySlug, s.RepoSlug}, {labelCommit, s.SHA},
		{labelJob, idText(s.JobID)}, {labelRunNumber, numberText(s.RunNumber)},
		{labelDeliveryID, idText(s.DeliveryID)}, {labelDeliveryNumber, numberText(s.DeliveryNumber)},
		{labelDeliveryKind, s.DeliveryKind}, {labelEnvironment, idText(s.EnvironmentID)},
		{labelEnvironmentName, s.EnvironmentName}, {labelRoot, s.RootName}, {labelRootKind, s.RootKind},
		{labelAgent, idText(s.AgentID)}, {labelTaskNumber, numberText(s.TaskNumber)},
	}
	for _, f := range facts {
		switch {
		case f.value == "":
		case len(validation.IsValidLabelValue(f.value)) == 0:
			meta.Labels[f.key] = f.value
		default:
			annotate(meta, f.key, f.value)
		}
	}
	annotate(meta, annotationJobName, s.JobName)
	annotate(meta, annotationRef, s.Ref)
}

// annotate sets meta's annotation key to value, unless value is empty.
func annotate(meta *metav1.ObjectMeta, key, value string) {
	if value == "" {
		return
	}
	if meta.Annotations == nil {
		meta.Annotations = map[string]string{}
	}
	meta.Annotations[key] = value
}

// idText is id as text; empty for none.
func idText(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

// numberText is n as text; empty for none, since numbers start at 1.
func numberText(n int64) string {
	if n == 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}
