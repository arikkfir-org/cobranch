package code_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// terraformFile is a /cobranch.yaml whose delivery key holds options, roots and environments, each indented as the
// key's value.
func terraformFile(options, roots, environments string) string {
	return "delivery:\n  options:\n" + options + "  roots:\n" + roots + "  environments:\n" + environments
}

const (
	terraformOptions = "    terraform:\n      image: ghcr.io/opentofu/opentofu:1.10.7\n      command: tofu\n      driftInterval: 1h\n"
	terraformRoots   = "    terraform:\n      cloud:\n        path: infra/cloud\n" +
		"        env:\n          API_TOKEN: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}\n          REGION: west-${environment}\n" +
		"        vars:\n          prefix: acme-${branch.slug}\n          replicas: 3\n          public: true\n" +
		"      dns:\n        path: infra/dns\n    manifests:\n      app:\n        path: deploy\n"
)

// terraformCase is a /cobranch.yaml that declares Terraform roots, and the targets it parses to or why it doesn't.
type terraformCase struct {
	name     string
	settings string
	want     []code.Target
	wantErr  string
}

// terraformCases are TestParseSettingsTerraform's.
func terraformCases() []terraformCase {
	tofu := &code.TerraformOptions{Image: "ghcr.io/opentofu/opentofu:1.10.7", Command: "tofu", DriftInterval: time.Hour}
	return []terraformCase{
		{name: "Terraform roots before a Kubernetes one, and an environment of Terraform alone, with its own image",
			settings: terraformFile(terraformOptions, terraformRoots,
				"    production:\n      branches: [main]\n      roots: [dns, cloud, app]\n      kubernetes: {namespace: shop}\n"+
					"    preview:\n      branches: [\"feature/**\"]\n      roots: [cloud]\n      terraform: {image: example.com/terraform:1, driftInterval: 5m}\n"),
			want: []code.Target{
				{Name: "production", Branches: []string{"main"}, Namespace: "shop", Roots: []string{"dns", "cloud", "app"}, Terraform: tofu},
				{Name: "preview", Branches: []string{"feature/**"}, Roots: []string{"cloud"},
					Terraform: &code.TerraformOptions{Image: "example.com/terraform:1", Command: "tofu", DriftInterval: 5 * time.Minute}},
			}},
		{name: "a Terraform root after a Kubernetes one", settings: terraformFile(terraformOptions, terraformRoots,
			"    production:\n      branches: [main]\n      roots: [dns, app, cloud]\n      kubernetes: {namespace: shop}\n"),
			wantErr: `/cobranch.yaml: line 26: production lists Terraform root "cloud" after a Kubernetes root: an environment's Terraform roots come first`},
		{name: "no image", settings: terraformFile("    terraform: {command: tofu}\n", terraformRoots,
			"    production:\n      branches: [main]\n      roots: [cloud]\n"),
			wantErr: "/cobranch.yaml: line 22: production lists a Terraform root, so it needs terraform's image, its own or options'"},
		{name: "terraform without a Terraform root", settings: terraformFile(terraformOptions, terraformRoots,
			"    production:\n      branches: [main]\n      roots: [app]\n      kubernetes: {namespace: shop}\n      terraform: {image: a}\n"),
			wantErr: "/cobranch.yaml: line 28: production lists no Terraform root, so it takes no terraform"},
		{name: "kubernetes without a Kubernetes root", settings: terraformFile(terraformOptions, terraformRoots,
			"    production:\n      branches: [main]\n      roots: [cloud]\n      kubernetes: {namespace: shop}\n"),
			wantErr: "/cobranch.yaml: line 27: production lists no Kubernetes root, so it takes no kubernetes"},
		{name: "a command with a space", settings: terraformFile("    terraform: {image: a, command: tofu apply}\n", terraformRoots, ""),
			wantErr: "/cobranch.yaml: line 3: command must be the command the image runs, such as terraform or tofu"},
		{name: "an image with a space", settings: terraformFile("    terraform: {image: a b}\n", terraformRoots, ""),
			wantErr: "/cobranch.yaml: line 3: image must be the image its Terraform roots run in"},
		{name: "a Terraform root that substitutes", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, substitute: true}\n", ""),
			wantErr: `/cobranch.yaml: line 5: cloud takes no "substitute"`},
		{name: "a var that is a list", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, vars: {zones: [a, b]}}\n", ""),
			wantErr: "/cobranch.yaml: line 5: var zones must be a string, a number or a boolean"},
		{name: "a var's unknown variable", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, vars: {zone: \"${zone}\"}}\n", ""),
			wantErr: "/cobranch.yaml: line 5: ${zone} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
		{name: "an env variable of Cobranch's own", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, env: {COBRANCH_TOKEN: a}}\n", ""),
			wantErr: `/cobranch.yaml: line 5: "COBRANCH_TOKEN" is no environment variable a root may set`},
		{name: "an env variable that is a number", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, env: {RETRIES: 3}}\n", ""),
			wantErr: "/cobranch.yaml: line 5: env RETRIES must be a string, or {secret: <a secret's ID>}"},
		{name: "an env secret that is no ID", settings: terraformFile("", "    terraform:\n      cloud: {path: infra, env: {TOKEN: {secret: token}}}\n", ""),
			wantErr: "/cobranch.yaml: line 5: a secret is named by its ID"},
	}
}

func TestParseSettingsTerraform(t *testing.T) {
	token := uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63")
	roots := []code.Root{
		{Name: "cloud", Path: "infra/cloud", Terraform: &code.TerraformRoot{
			Vars: map[string]string{"prefix": "acme-${branch.slug}", "replicas": "3", "public": "true"},
			Env:  map[string]code.EnvValue{"API_TOKEN": {SecretID: &token}, "REGION": {Value: "west-${environment}"}}}},
		{Name: "dns", Path: "infra/dns", Terraform: &code.TerraformRoot{}},
		{Name: "app", Path: "deploy"},
	}
	for _, tt := range terraformCases() {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(settings.Delivery.Targets, tt.want) {
				t.Errorf("ParseSettings().Delivery.Targets = %+v, want %+v", settings.Delivery.Targets, tt.want)
			}
			if !reflect.DeepEqual(settings.Delivery.Roots, roots) {
				t.Errorf("ParseSettings().Delivery.Roots = %+v, want %+v", settings.Delivery.Roots, roots)
			}
		})
	}
}
