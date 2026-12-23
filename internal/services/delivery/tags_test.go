package delivery_test

import (
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

func TestTargetsOfTag(t *testing.T) {
	d := code.DeliverySettings{Targets: []code.Target{
		{Name: "production", Branches: []string{"main"}},
		{Name: "release", Tags: []string{"v*", "!v*-rc*"}},
		{Name: "candidates", Tags: []string{"v*-rc*"}},
		{Name: "everything", Branches: []string{"**"}},
	}}
	tests := []struct {
		tag  string
		want []string
	}{
		{"v1.2.3", []string{"release"}},
		{"v1.2.3-rc1", []string{"candidates"}},
		{"nightly", nil},
		{"main", nil},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			var got []string
			for _, target := range delivery.TargetsOfTag(d, tt.tag) {
				got = append(got, target.Name)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("TargetsOfTag(%q) = %v, want %v", tt.tag, got, tt.want)
			}
		})
	}
	if got := delivery.TargetsOf(d, "v1.2.3"); len(got) != 1 || got[0].Name != "everything" {
		t.Errorf("TargetsOf(v1.2.3) = %+v, want everything alone: a target of tags delivers no branch", got)
	}
}

// TestPlanForTag plans a tag's delivery to an environment of tags: ${tag} is set and ${branch} isn't, its namespace
// leaves the branch out, and its Terraform roots run in the default workspace.
func TestPlanForTag(t *testing.T) {
	registry := &code.ImageOptions{Registry: "registry.example.com/acme"}
	release := code.Root{Name: "release", Image: &code.ImageRoot{Source: "ci.example.com/acme/api:${commit.short}", Repository: "api", Tags: []string{"${tag}"}}}
	cloud := code.Root{Name: "cloud", Path: "infra", Terraform: &code.TerraformRoot{Vars: map[string]string{"version": "${tag}"}}}
	tag := delivery.Context{Tag: "v1.2.3", Commit: "3b7d0c4e9f", Repository: "shop", Organization: "acme"}
	tests := []struct {
		name          string
		target        code.Target
		roots         []code.Root
		c             delivery.Context
		wantImages    []delivery.ImageRoot
		wantTerraform []delivery.TerraformRoot
		wantWorkspace string
		wantNamespace string
		wantErr       string
	}{
		{name: "an image of the commit published as the tag", target: code.Target{Name: "release", Image: registry}, roots: []code.Root{release}, c: tag,
			wantImages: []delivery.ImageRoot{{Name: "release", Source: "ci.example.com/acme/api:3b7d0c4", Destinations: []string{"registry.example.com/acme/api:v1.2.3"}}}},
		{name: "a Terraform root in the default workspace", target: code.Target{Name: "release", Terraform: &code.TerraformOptions{Image: "example.com/terraform:1"}},
			roots: []code.Root{cloud}, c: tag, wantWorkspace: delivery.DefaultWorkspace,
			wantTerraform: []delivery.TerraformRoot{{Name: "cloud", Path: "infra", Vars: map[string]string{"version": "v1.2.3"}}}},
		{name: "a namespace of the target alone", target: code.Target{Name: "release", NamespaceOmitted: true}, roots: []code.Root{{Name: "app", Path: "deploy"}},
			c: tag, wantNamespace: "acme-shop-release"},
		{name: "${branch} in a tag's delivery", target: code.Target{Name: "release", Image: registry},
			roots: []code.Root{{Name: "release", Image: &code.ImageRoot{Source: "ci.example.com/acme/api:1", Repository: "api", Tags: []string{"${branch}"}}}},
			c:     tag, wantErr: "root release: tag ${branch}: unknown variable ${branch}"},
		{name: "${tag} in a branch's delivery", target: code.Target{Name: "release", Image: registry}, roots: []code.Root{release},
			c: delivery.Context{Branch: "main", Commit: "3b7d0c4e9f"}, wantErr: "root release: tag ${tag}: unknown variable ${tag}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.target.EveryRoot = true
			got, err := delivery.PlanFor(tt.roots, tt.target, tt.c)
			if got.Variables["tag"] != tt.c.Tag || got.Variables["branch"] != tt.c.Branch {
				t.Errorf("PlanFor() variables = %v, want tag %q and branch %q, the one that is set", got.Variables, tt.c.Tag, tt.c.Branch)
			}
			var roots []delivery.PlannedRoot
			if tt.wantNamespace != "" {
				roots = []delivery.PlannedRoot{{Name: "app", Path: "deploy", Kind: delivery.Manifests}}
			}
			want := delivery.Plan{Namespace: tt.wantNamespace, Roots: roots, Images: tt.wantImages, Terraform: tt.wantTerraform,
				Workspace: tt.wantWorkspace, Variables: got.Variables}
			checkPlan(t, got, err, want, tt.wantErr)
		})
	}
}
