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

// token is the ID of the secret root cloud reads.
var token = uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63")

// declared are the roots the cases of TestPlanForTerraform pick from, by name.
var declared = map[string]code.Root{
	"cloud": {Name: "cloud", DependsOn: []string{"app"}, Path: "infra/${environment}", Terraform: &code.TerraformRoot{
		Vars: map[string]string{"prefix": "acme-${branch.slug}", "replicas": "3"},
		Env:  map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "REGION": {Value: "west-${environment}"}}}},
	"dns": {Name: "dns", Path: "infra/dns", Terraform: &code.TerraformRoot{}},
	"app": {Name: "app", DependsOn: []string{"dns"}, Path: "deploy"},
}

// TestPlanForTerraform plans an environment's Terraform roots apart from those it renders, wherever the file
// declares them, each with the roots it depends on, of either kind, in the branch's workspace.
func TestPlanForTerraform(t *testing.T) {
	options := &code.TerraformOptions{Image: "example.com/terraform:1"}
	cloud := delivery.TerraformRoot{Name: "cloud", DependsOn: []string{"app"}, Path: "infra/production",
		Vars: map[string]string{"prefix": "acme-main", "replicas": "3"},
		Env:  map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "REGION": {Value: "west-production"}}}
	app := delivery.PlannedRoot{Name: "app", DependsOn: []string{"dns"}, Path: "deploy", Kind: delivery.Manifests}
	tests := []struct {
		name          string
		target        code.Target
		branch        string
		roots         []string
		wantTerraform []delivery.TerraformRoot
		wantRoots     []delivery.PlannedRoot
		wantWorkspace string
		wantNamespace string
		wantErr       string
	}{
		{name: "the default branch, a root to render between its Terraform roots", branch: "main", roots: []string{"app", "dns", "cloud"},
			target:        code.Target{Name: "production", Namespace: "shop", Terraform: options},
			wantTerraform: []delivery.TerraformRoot{{Name: "dns", Path: "infra/dns"}, cloud},
			wantRoots:     []delivery.PlannedRoot{app}, wantWorkspace: "default", wantNamespace: "shop"},
		{name: "another branch, of Terraform alone", branch: "feature/Login", roots: []string{"dns"},
			target:        code.Target{Name: "preview", Terraform: options},
			wantTerraform: []delivery.TerraformRoot{{Name: "dns", Path: "infra/dns"}}, wantWorkspace: "feature-login"},
		{name: "no Terraform root", branch: "feature/Login", roots: []string{"app"}, target: code.Target{Name: "preview", Namespace: "shop"},
			wantRoots: []delivery.PlannedRoot{app}, wantNamespace: "shop"},
		{name: "a root to render without a namespace", branch: "main", roots: []string{"app"}, target: code.Target{Name: "production"},
			wantErr: "root app: environment production has no namespace to deliver it to"},
		{name: "a Terraform root the environment can't run", branch: "main", roots: []string{"dns"}, target: code.Target{Name: "production"},
			wantErr: "root dns: it is a Terraform root, and environment production doesn't say how to run one"},
		{name: "a path that leaves the repository", branch: "main", roots: []string{"cloud"}, target: code.Target{Name: "..", Terraform: options},
			wantErr: `root cloud: path "infra/.." must name a directory inside the repository`},
		{name: "a branch whose slug is the default branch's workspace", branch: "Default", roots: []string{"dns"},
			target:  code.Target{Name: "preview", Terraform: options},
			wantErr: "root dns: it is a Terraform root, and branch Default's workspace would be default, the default branch's: rename the branch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			roots := make([]code.Root, 0, len(tt.roots))
			for _, name := range tt.roots {
				roots = append(roots, declared[name])
			}
			tt.target.EveryRoot = true
			got, err := delivery.PlanFor(roots, tt.target, delivery.Context{Branch: tt.branch, Commit: "3b7d0c4e9f", MainRoots: roots})
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, tt.wantErr)
				}
				return
			}
			want := delivery.Plan{Namespace: tt.wantNamespace, Roots: tt.wantRoots, Terraform: tt.wantTerraform, Workspace: tt.wantWorkspace,
				Variables: got.Variables}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("PlanFor() = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}
