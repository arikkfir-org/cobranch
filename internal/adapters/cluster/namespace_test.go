package cluster_test

import (
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/cluster"
)

// TestOwnerRefusal lets an environment use only the namespaces labelled as its own and its installation's, and says
// how to hand over any other that isn't someone else's.
func TestOwnerRefusal(t *testing.T) {
	t.Parallel()
	owner := cluster.Owner{Installation: "cobranch-cobranch", Environment: "01a26c2d-05b7-748b-b160-32dcc3c9b39a"}
	tests := []struct {
		name   string
		labels map[string]string
		want   string // in the refusal; empty for none
	}{
		{name: "its own", labels: map[string]string{cluster.InstallationLabel: owner.Installation, cluster.EnvironmentLabel: owner.Environment}},
		{name: "another environment's", labels: map[string]string{cluster.InstallationLabel: owner.Installation, cluster.EnvironmentLabel: "other"},
			want: "namespace site is another environment's"},
		{name: "another installation's", labels: map[string]string{cluster.InstallationLabel: "other", cluster.EnvironmentLabel: owner.Environment},
			want: "namespace site is another installation's"},
		{name: "one nobody labelled", want: "label it cobranch.dev/installation=cobranch-cobranch and cobranch.dev/environment=01a26c2d-05b7-748b-b160-32dcc3c9b39a"},
		{name: "one a root adopted", labels: map[string]string{cluster.EnvironmentLabel: owner.Environment}, want: "Cobranch didn't make it"},
		{name: "a job namespace", labels: map[string]string{cluster.InstallationLabel: owner.Installation}, want: "Cobranch didn't make it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := owner.Refusal("site", tt.labels)
			if (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("Refusal() = %q, want %q", got, tt.want)
			}
		})
	}
}
