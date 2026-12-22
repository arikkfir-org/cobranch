package jobcluster

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/runner"
)

var (
	repoID        = uuid.MustParse("0193a8c0-0000-7000-8000-000000000002")
	jobID         = uuid.MustParse("0193a8c0-0000-7000-8000-000000000003")
	deliveryID    = uuid.MustParse("0193a8c0-0000-7000-8000-000000000004")
	environmentID = uuid.MustParse("0193a8c0-0000-7000-8000-000000000005")
	agentID       = uuid.MustParse("0193a8c0-0000-7000-8000-000000000006")
	rootID        = uuid.MustParse("0193a8c0-0000-7000-8000-000000000007")
)

const sha = "0811890f35dc0d4a98dfa01ce2f0cfe5de4b4e07"

func TestDescribe(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 64)
	tests := []struct {
		name            string
		workload        string
		subject         runner.Subject
		wantLabels      map[string]string
		wantAnnotations map[string]string
	}{
		{name: "a run", workload: "run",
			subject: runner.Subject{OrgSlug: "acme", RepoSlug: "site", RepoID: repoID, Ref: "refs/heads/main", SHA: sha, JobID: jobID, JobName: "ci/go", RunNumber: 7},
			wantLabels: map[string]string{labelManagedBy: "cobranch", labelWorkload: "run", labelOrganization: org.String(), labelOrganizationSlug: "acme",
				labelRepository: repoID.String(), labelRepositorySlug: "site", labelCommit: sha, labelJob: jobID.String(), labelRunNumber: "7"},
			wantAnnotations: map[string]string{annotationJobName: "ci/go", annotationRef: "refs/heads/main"}},
		{name: "a delivery's root", workload: "delivery",
			subject: runner.Subject{OrgSlug: "acme", RepoSlug: "site", RepoID: repoID, Ref: "refs/heads/main", SHA: sha, DeliveryID: deliveryID, DeliveryNumber: 12,
				DeliveryKind: "deliver", EnvironmentID: environmentID, EnvironmentName: "production", RootName: "www", RootKind: "helm"},
			wantLabels: map[string]string{labelManagedBy: "cobranch", labelWorkload: "delivery", labelOrganization: org.String(), labelOrganizationSlug: "acme",
				labelRepository: repoID.String(), labelRepositorySlug: "site", labelCommit: sha, labelDeliveryID: deliveryID.String(), labelDeliveryNumber: "12",
				labelDeliveryKind: "deliver", labelEnvironment: environmentID.String(), labelEnvironmentName: "production", labelRoot: "www", labelRootKind: "helm"},
			wantAnnotations: map[string]string{annotationRef: "refs/heads/main"}},
		{name: "a task", workload: "task", subject: runner.Subject{OrgSlug: "acme", AgentID: agentID, TaskNumber: 3},
			wantLabels: map[string]string{labelManagedBy: "cobranch", labelWorkload: "task", labelOrganization: org.String(), labelOrganizationSlug: "acme",
				labelAgent: agentID.String(), labelTaskNumber: "3"}},
		{name: "a value no label takes is an annotation, whole", workload: "run", subject: runner.Subject{OrgSlug: long, RepoSlug: "-site"},
			wantLabels:      map[string]string{labelManagedBy: "cobranch", labelWorkload: "run", labelOrganization: org.String()},
			wantAnnotations: map[string]string{labelOrganizationSlug: long, labelRepositorySlug: "-site"}},
		{name: "nothing known", workload: "delivery",
			wantLabels: map[string]string{labelManagedBy: "cobranch", labelWorkload: "delivery", labelOrganization: org.String()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var meta metav1.ObjectMeta
			describe(&meta, tt.workload, org, tt.subject)
			if !maps.Equal(meta.Labels, tt.wantLabels) {
				t.Errorf("labels = %v, want %v", meta.Labels, tt.wantLabels)
			}
			if !maps.Equal(meta.Annotations, tt.wantAnnotations) {
				t.Errorf("annotations = %v, want %v", meta.Annotations, tt.wantAnnotations)
			}
		})
	}
}

// TestPodsSayWhatTheyRunFor checks each kind of pod the cluster creates for its own label and what it runs for.
func TestPodsSayWhatTheyRunFor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name            string
		start           func(c *Cluster) error
		pod             string
		wantLabels      map[string]string
		wantAnnotations map[string]string
	}{
		{name: "a run", pod: "run-" + run.String(),
			start: func(c *Cluster) error {
				return c.Start(ctx, launch(func(l *runner.Launch) {
					l.Run.RepoID, l.Run.JobID, l.Run.JobName, l.Run.Number = repoID, jobID, "ci/go", 7
					l.Run.OrgSlug, l.Run.RepoSlug, l.Run.Ref, l.Run.SHA = "acme", "site", "refs/heads/main", sha
				}))
			},
			wantLabels: map[string]string{labelRun: run.String(), labelWorkload: "run", labelRepository: repoID.String(), labelRepositorySlug: "site",
				labelJob: jobID.String(), labelRunNumber: "7", labelCommit: sha},
			wantAnnotations: map[string]string{annotationJobName: "ci/go", annotationRef: "refs/heads/main"}},
		{name: "a delivery's root", pod: "render-" + rootID.String(),
			start: func(c *Cluster) error {
				return c.StartRender(ctx, deliverer.Render{ID: rootID, OrgID: org, Args: []string{"render"}, Timeout: time.Minute,
					Subject: runner.Subject{RepoSlug: "site", DeliveryID: deliveryID, DeliveryNumber: 12, EnvironmentName: "production", RootName: "www", RootKind: "kubernetes"}})
			},
			wantLabels: map[string]string{labelDelivery: rootID.String(), labelWorkload: "delivery", labelRepositorySlug: "site",
				labelDeliveryID: deliveryID.String(), labelDeliveryNumber: "12", labelEnvironmentName: "production", labelRoot: "www", labelRootKind: "kubernetes"}},
		{name: "a task", pod: "task-" + taskID.String() + "-1",
			start: func(c *Cluster) error {
				l := taskLaunch(1)
				l.Task.AgentID, l.Task.Number, l.Task.OrgSlug = agentID, 3, "acme"
				return c.StartTask(ctx, l)
			},
			wantLabels: map[string]string{labelTask: taskID.String(), labelTaskPod: "1", labelWorkload: "task", labelOrganizationSlug: "acme",
				labelAgent: agentID.String(), labelTaskNumber: "3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client := fake.NewClientset()
			if err := tt.start(New(client, taskConfig())); err != nil {
				t.Fatalf("start = %v", err)
			}
			pod, err := client.CoreV1().Pods(ns).Get(ctx, tt.pod, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			tt.wantLabels[labelManagedBy], tt.wantLabels[labelOrganization] = "cobranch", org.String()
			for key, want := range tt.wantLabels {
				if got := pod.Labels[key]; got != want {
					t.Errorf("label %s = %q, want %q", key, got, want)
				}
			}
			if !maps.Equal(pod.Annotations, tt.wantAnnotations) {
				t.Errorf("annotations = %v, want %v", pod.Annotations, tt.wantAnnotations)
			}
		})
	}
}
