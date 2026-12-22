package deliverer

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/runner"
)

func TestSubject(t *testing.T) {
	t.Parallel()
	id, repoID, environmentID := uuid.New(), uuid.New(), uuid.New()
	d := Delivery{ID: id, RepoID: repoID, EnvironmentID: environmentID, Number: 12, Kind: code.DeliverCommit, Target: "production", Branch: "main",
		SHA: "abc", OrgSlug: "acme", RepoSlug: "site"}
	want := runner.Subject{OrgSlug: "acme", RepoSlug: "site", RepoID: repoID, Ref: "refs/heads/main", SHA: "abc", DeliveryID: id, DeliveryNumber: 12,
		DeliveryKind: "deliver", EnvironmentID: environmentID, EnvironmentName: "production"}
	teardown := Teardown{ID: id, RepoID: repoID, Number: 12, Environment: Environment{ID: environmentID, Target: "production"}, OrgSlug: "acme", RepoSlug: "site"}
	tests := []struct {
		name     string
		root     Root
		wantKind string
	}{
		{name: "a Helm root", root: Root{Name: "chart", Helm: true}, wantKind: "helm"},
		{name: "a Terraform root", root: Root{Name: "gcp", Terraform: true}, wantKind: "terraform"},
		{name: "an image root", root: Root{Name: "app", Image: true}, wantKind: "image"},
		{name: "a bucket root", root: Root{Name: "pages", Bucket: true}, wantKind: "bucket"},
		{name: "a root that renders", root: Root{Name: "www"}, wantKind: "kubernetes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := want
			want.RootName, want.RootKind = tt.root.Name, tt.wantKind
			if got := d.subject(tt.root); got != want {
				t.Errorf("a delivery's subject = %+v, want %+v", got, want)
			}
			// A teardown delivers no commit, and here no branch.
			want.Ref, want.SHA, want.DeliveryKind = "", "", "teardown"
			if got := teardown.subject(tt.root); got != want {
				t.Errorf("a teardown's subject = %+v, want %+v", got, want)
			}
		})
	}
}
