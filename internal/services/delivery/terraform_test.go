package delivery_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

func TestPlanForTerraform(t *testing.T) {
	token := uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63")
	roots := []code.Root{
		{Name: "cloud", Path: "infra/${environment}", Terraform: &code.TerraformRoot{
			Vars: map[string]string{"prefix": "acme-${branch.slug}", "replicas": "3"},
			Env:  map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "REGION": {Value: "west-${environment}"}}}},
		{Name: "dns", Path: "infra/dns", Terraform: &code.TerraformRoot{}},
		{Name: "app", Path: "deploy"},
	}
	options := &code.TerraformOptions{Image: "example.com/terraform:1"}
	cloud := delivery.TerraformRoot{Name: "cloud", Path: "infra/production", Vars: map[string]string{"prefix": "acme-main", "replicas": "3"},
		Env: map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "REGION": {Value: "west-production"}}}
	tests := []struct {
		name          string
		target        code.Target
		branch        string
		wantTerraform []delivery.TerraformRoot
		wantRoots     []delivery.PlannedRoot
		wantWorkspace string
		wantNamespace string
		wantErr       string
	}{
		{name: "the default branch, with a root to render after", branch: "main",
			target:        code.Target{Name: "production", Namespace: "shop", Roots: []string{"dns", "cloud", "app"}, Terraform: options},
			wantTerraform: []delivery.TerraformRoot{{Name: "dns", Path: "infra/dns"}, cloud},
			wantRoots:     []delivery.PlannedRoot{{Name: "app", Path: "deploy", Kind: delivery.Manifests}}, wantWorkspace: "default", wantNamespace: "shop"},
		{name: "another branch, of Terraform alone", branch: "feature/Login",
			target:        code.Target{Name: "preview", Roots: []string{"dns"}, Terraform: options},
			wantTerraform: []delivery.TerraformRoot{{Name: "dns", Path: "infra/dns"}}, wantWorkspace: "feature-login"},
		{name: "no Terraform root", branch: "feature/Login", target: code.Target{Name: "preview", Namespace: "shop", Roots: []string{"app"}},
			wantRoots: []delivery.PlannedRoot{{Name: "app", Path: "deploy", Kind: delivery.Manifests}}, wantNamespace: "shop"},
		{name: "a root to render without a namespace", branch: "main", target: code.Target{Name: "production", Roots: []string{"app"}},
			wantErr: "root app: environment production has no namespace to deliver it to"},
		{name: "a Terraform root the environment can't run", branch: "main", target: code.Target{Name: "production", Roots: []string{"dns"}},
			wantErr: "root dns: it is a Terraform root, and environment production doesn't say how to run one"},
		{name: "a path that leaves the repository", branch: "main", target: code.Target{Name: "..", Roots: []string{"cloud"}, Terraform: options},
			wantErr: `root cloud: path "infra/.." must name a directory inside the repository`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := delivery.PlanFor(roots, tt.target, delivery.Context{Branch: tt.branch, Commit: "3b7d0c4e9f"})
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Terraform, tt.wantTerraform) || !reflect.DeepEqual(got.Roots, tt.wantRoots) ||
				got.Workspace != tt.wantWorkspace || got.Namespace != tt.wantNamespace {
				t.Errorf("PlanFor() = %+v, want Terraform %+v, roots %+v, workspace %q, namespace %q", got, tt.wantTerraform, tt.wantRoots,
					tt.wantWorkspace, tt.wantNamespace)
			}
		})
	}
}

// TestPlanForTerraformOrder checks the Terraform roots no plan takes for where they stand: of a branch that would
// share the default branch's workspace, or listed after a root to render.
func TestPlanForTerraformOrder(t *testing.T) {
	roots := []code.Root{{Name: "dns", Path: "infra/dns", Terraform: &code.TerraformRoot{}}, {Name: "app", Path: "deploy"}}
	options := &code.TerraformOptions{Image: "example.com/terraform:1"}
	tests := []struct {
		name    string
		target  code.Target
		branch  string
		wantErr string
	}{
		{name: "a branch whose slug is the default branch's workspace", branch: "Default",
			target:  code.Target{Name: "preview", Roots: []string{"dns"}, Terraform: options},
			wantErr: "root dns: it is a Terraform root, and branch Default's workspace would be default, the default branch's: rename the branch"},
		{name: "a Terraform root after a root to render", branch: "main",
			target:  code.Target{Name: "production", Namespace: "shop", Roots: []string{"app", "dns"}, Terraform: options},
			wantErr: "root dns: it is a Terraform root, and environment production lists it after a Kubernetes root: Terraform roots come first"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := delivery.PlanFor(roots, tt.target, delivery.Context{Branch: tt.branch, Commit: "3b7d0c4e9f"})
			if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, tt.wantErr)
			}
		})
	}
}
