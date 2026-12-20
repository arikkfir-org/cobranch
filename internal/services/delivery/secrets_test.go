package delivery_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// TestPlanForSecrets plans a Terraform root whose env names a secret only when a Terraform root of the default
// branch's file, among those the environment delivers, names that secret too: a branch declares its own roots, and
// must not choose which of the secrets its environment's principal reads it is handed.
func TestPlanForSecrets(t *testing.T) {
	kubeconfig := uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f64")
	root := func(name string, env map[string]code.EnvValue) code.Root {
		return code.Root{Name: name, Path: "infra/" + name, Terraform: &code.TerraformRoot{Env: env}}
	}
	main := []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}}), {Name: "app", Path: "deploy"}}
	tests := []struct {
		name    string
		roots   []code.Root
		main    []code.Root
		wantErr string
	}{
		{name: "the default branch's own roots", roots: main, main: main},
		{name: "a branch that names the secret main's file names", main: main,
			roots: []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}})}},
		{name: "a branch that names it in another root, under another variable", main: main,
			roots: []code.Root{root("dns", map[string]code.EnvValue{"TOKEN": {SecretID: &token}, "REGION": {Value: "west"}})}},
		{name: "a branch that names a secret main's file doesn't", main: main,
			roots:   []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "LEAK": {SecretID: &kubeconfig}})},
			wantErr: "root cloud: env LEAK names secret " + kubeconfig.String() + ", which no Terraform root of the default branch's /cobranch.yaml names"},
		{name: "a branch that names a secret where main's file names none",
			main:    []code.Root{root("cloud", nil)},
			roots:   []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}})},
			wantErr: "root cloud: env API_TOKEN names secret " + token.String()},
		{name: "a secret with no default branch's roots to name it",
			roots:   []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}})},
			wantErr: "root cloud: env API_TOKEN names secret " + token.String()},
		{name: "a root to render of main's file names no secret for a branch",
			main:    []code.Root{{Name: "cloud", Path: "deploy"}},
			roots:   []code.Root{root("cloud", map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}})},
			wantErr: "root cloud: env API_TOKEN names secret " + token.String()},
	}
	target := code.Target{Name: "preview", Namespace: "shop", EveryRoot: true, Terraform: &code.TerraformOptions{Image: "example.com/terraform:1"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := delivery.PlanFor(tt.roots, target, delivery.Context{Branch: "feature/login", Commit: "3b7d0c4e9f", MainRoots: tt.main})
			if tt.wantErr != "" {
				if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) || len(plan.Terraform) != 0 {
					t.Fatalf("PlanFor() = %+v, %v, want no Terraform roots and ErrInvalid %q", plan.Terraform, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Errorf("PlanFor() = %v, want its roots planned", err)
			}
		})
	}
}

// TestGrantedSecrets answers the secrets the default branch's file names in the env of the Terraform roots a target
// delivers, once each, and for a target the file no longer declares those of the roots that name no other target.
func TestGrantedSecrets(t *testing.T) {
	other := uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f65")
	env := func(ids ...*uuid.UUID) *code.TerraformRoot {
		r := &code.TerraformRoot{Env: map[string]code.EnvValue{"REGION": {Value: "west"}}}
		for i, id := range ids {
			r.Env[strings.Repeat("K", i+1)] = code.EnvValue{SecretID: id}
		}
		return r
	}
	main := code.DeliverySettings{
		Roots: []code.Root{{Name: "cloud", Terraform: env(&token)}, {Name: "dns", Terraform: env(&token)}, {Name: "app", Path: "deploy"},
			{Name: "edge", Terraform: env(&other), Targets: []string{"production"}}},
		Targets: []code.Target{{Name: "preview", EveryRoot: true}, {Name: "legacy"}, {Name: "production"}},
	}
	tests := []struct {
		name   string
		target string
		want   []uuid.UUID
	}{
		{name: "an environment, which delivers every root", target: "preview", want: []uuid.UUID{token, other}},
		{name: "a target that lists none, without the roots that name others", target: "legacy", want: []uuid.UUID{token}},
		{name: "a target a root names", target: "production", want: []uuid.UUID{token, other}},
		{name: "a target the file no longer declares, without the roots that name others", target: "gone", want: []uuid.UUID{token}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := delivery.GrantedSecrets(main, tt.target); !slices.Equal(got, tt.want) {
				t.Errorf("GrantedSecrets(%s) = %v, want %v", tt.target, got, tt.want)
			}
		})
	}
}
