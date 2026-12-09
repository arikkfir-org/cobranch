package jobcluster

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"cobranch.dev/internal/services/deliverer"
)

// names is the containers' names, in order.
func names(containers []corev1.Container) []string {
	out := make([]string, 0, len(containers))
	for _, c := range containers {
		out = append(out, c.Name)
	}
	return out
}

// variables is the names of the container's variables that its pod's Secret holds, in order.
func variables(c corev1.Container) []string {
	var out []string
	for _, v := range c.Env {
		if v.ValueFrom != nil {
			out = append(out, v.Name)
		}
	}
	return out
}

// TestTerraformPods starts a delivery's pod that runs Terraform roots: in the repository's image, with Cobranch's
// binary copied in first, before the render or alone, and with variables no other container gets.
func TestTerraformPods(t *testing.T) {
	tests := []struct {
		name           string
		alone          bool
		wantInit, want []string
	}{
		{name: "before the render", wantInit: []string{"cobranch-checkout", "cobranch-tools", "terraform"}, want: []string{"render"}},
		{name: "alone", alone: true, wantInit: []string{"cobranch-checkout", "cobranch-tools"}, want: []string{"terraform"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			delivery := uuid.New()
			client := fake.NewClientset()
			cfg := config()
			cfg.TerraformResources = corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("3Gi")}}
			c := New(client, cfg)
			render := deliverer.Render{Delivery: deliverer.Delivery{ID: delivery, OrgID: org}, Args: []string{"--target", "preview"},
				Env: map[string]string{"COBRANCH_TOKEN": "cbd_token"}, MaskedValues: []string{"cbd_token", "s3cret"}, Timeout: time.Hour,
				Terraform: &deliverer.TerraformPod{Image: "registry.example.com/tools:1", Alone: tt.alone,
					Env: map[string]string{"COBRANCH_TERRAFORM": `{"roots":[{"env":{"KEY":"s3cret"}}]}`, "COBRANCH_TERRAFORM_REPORT_URL": "http://rest/v1/…"}}}
			if err := c.StartRender(ctx, render); err != nil {
				t.Fatalf("StartRender() = %v", err)
			}
			pod, err := client.CoreV1().Pods(ns).Get(ctx, "render-"+delivery.String(), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := names(pod.Spec.InitContainers); !slices.Equal(got, tt.wantInit) {
				t.Errorf("init containers = %q, want %q", got, tt.wantInit)
			}
			if got := names(pod.Spec.Containers); !slices.Equal(got, tt.want) {
				t.Errorf("containers = %q, want %q", got, tt.want)
			}
			for _, container := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
				checkTerraformPodContainer(t, container)
			}
			secret, err := client.CoreV1().Secrets(ns).Get(ctx, pod.Name, metav1.GetOptions{})
			if err != nil || string(secret.Data["COBRANCH_TERRAFORM"]) != `{"roots":[{"env":{"KEY":"s3cret"}}]}` ||
				string(secret.Data[keyMasked]) != `["cbd_token","s3cret"]` {
				t.Errorf("Secret = %+v, %v", secret, err)
			}
		})
	}
}

// checkTerraformPodContainer holds a container of a pod that runs Terraform roots to what it may get: the Terraform
// container the repository's image, Cobranch's binary, a home it can write and its own variables, and every other
// only the pod's shared ones.
func checkTerraformPodContainer(t *testing.T, container corev1.Container) {
	t.Helper()
	want := []string{"COBRANCH_TOKEN"}
	if container.Name == "terraform" {
		want = []string{"COBRANCH_TOKEN", "COBRANCH_TERRAFORM", "COBRANCH_TERRAFORM_REPORT_URL"}
		home := slices.IndexFunc(container.Env, func(v corev1.EnvVar) bool { return v.Name == "HOME" && v.Value == "/cobranch-tools" })
		if container.Image != "registry.example.com/tools:1" || !slices.Equal(container.Command, []string{"/cobranch-tools/cobranch", "terraform"}) ||
			container.Resources.Limits.Memory().String() != "3Gi" || container.WorkingDir != "/workspace" || home < 0 ||
			*container.SecurityContext.AllowPrivilegeEscalation {
			t.Errorf("terraform container = %+v", container)
		}
	}
	if got := variables(container); !slices.Equal(got, want) {
		t.Errorf("container %s gets %q, want %q", container.Name, got, want)
	}
	mountsTools := slices.ContainsFunc(container.VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == "/cobranch-tools" })
	if wantTools := container.Name == "terraform" || container.Name == "cobranch-tools"; mountsTools != wantTools {
		t.Errorf("container %s mounts the tools: %t, want %t", container.Name, mountsTools, wantTools)
	}
}
