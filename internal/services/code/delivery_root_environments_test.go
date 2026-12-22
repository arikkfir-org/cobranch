package code_test

import (
	"errors"
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
)

// heldFile is a /cobranch.yaml whose branches publish image root api as dev and whose main also publishes bucket
// root site as production; roots replaces its roots' environments keys.
func heldFile(image, bucket string) string {
	return bucketJob + "delivery:\n  roots:\n    image:\n      api:\n        source: ci.example.com/api:1\n        repository: api\n        tags: [latest]\n" + image +
		"    bucket:\n      site:\n        source: {artifact: dist}\n        bucket: web\n        prefix: site/\n" + bucket +
		"  environments:\n    dev:\n      branches: [\"**\", \"!main\"]\n      image: {registry: dev.example.com}\n" +
		"    production:\n      branches: [main]\n      image: {registry: example.com}\n      buckets: {web: " + bucketKey + "}\n"
}

// TestParseSettingsRootEnvironments reads the environments a root names, so that an environment needs a bucket or a
// registry only for the roots it delivers, and refuses a list that is empty, repeats a name or names an environment
// the file doesn't declare.
func TestParseSettingsRootEnvironments(t *testing.T) {
	tests := []struct {
		name, image, bucket, wantErr string
		want                         map[string][]string
	}{
		{name: "a bucket root for production alone", bucket: "        environments: [production]\n", want: map[string][]string{"api": nil, "site": {"production"}}},
		{name: "each root for one environment", image: "        environments: [dev]\n", bucket: "        environments: [production]\n",
			wantErr: "line 27: roots declares no image root for production, so it takes no image"},
		{name: "every environment without the key",
			wantErr: "line 21: roots declares a bucket root for dev, so it needs buckets, each with a url and credentials, its own or options', or the root names its environments"},
		{name: "an empty list", bucket: "        environments: []\n", wantErr: "line 19: environments must list one or more environments' names"},
		{name: "a name twice", bucket: "        environments: [production, production]\n", wantErr: `line 19: environments names "production" twice`},
		{name: "a pattern", bucket: "        environments: [\"prod*\"]\n", wantErr: "line 19: environments must list one or more environments' names"},
		{name: "an environment the file doesn't declare", bucket: "        environments: [staging]\n",
			wantErr: `line 9: site names environment "staging", which environments doesn't declare`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(heldFile(tt.image, tt.bucket)))
			if tt.wantErr != "" {
				var bad *code.SettingsError
				if !errors.As(err, &bad) || err.Error() != "/cobranch.yaml: "+tt.wantErr {
					t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			for _, r := range settings.Delivery.Roots {
				got[r.Name] = r.Targets
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("roots' environments = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestParseSettingsRootEnvironmentsUndeclared refuses a root's environments in a file that declares none.
func TestParseSettingsRootEnvironmentsUndeclared(t *testing.T) {
	for _, environments := range []string{"", "  environments:\n"} {
		file := "delivery:\n  roots:\n    manifests:\n      app: {path: deploy, environments: [production]}\n" + environments
		_, err := code.ParseSettings([]byte(file))
		if want := `/cobranch.yaml: line 3: app names environment "production", which environments doesn't declare`; err == nil || err.Error() != want {
			t.Errorf("ParseSettings() = %v, want %q", err, want)
		}
	}
}

// TestParseSettingsRootEnvironmentsOptions gives an environment a bucket root doesn't name no bucket.
func TestParseSettingsRootEnvironmentsOptions(t *testing.T) {
	settings, err := code.ParseSettings([]byte(heldFile("", "        environments: [production]\n")))
	if err != nil {
		t.Fatal(err)
	}
	if dev := settings.Delivery.Targets[0]; len(dev.Buckets) > 0 || dev.Image == nil {
		t.Errorf("dev = %+v, want a registry and no buckets", dev)
	}
}

// TestParseSettingsRootEnvironmentsEveryKind takes the key on a root of every kind, and leaves an environment it
// doesn't name without Terraform's settings, but with its namespace.
func TestParseSettingsRootEnvironmentsEveryKind(t *testing.T) {
	for _, kind := range []string{"kustomize", "manifests", "helm", "terraform"} {
		t.Run(kind, func(t *testing.T) {
			file := "delivery:\n  roots:\n    " + kind + ":\n      app: {path: deploy, environments: [production]}\n" +
				"  environments:\n    dev:\n      branches: [dev]\n    production:\n      branches: [main]\n"
			if kind == "terraform" {
				file += "      terraform: {image: hashicorp/terraform:1.9}\n"
			}
			settings, err := code.ParseSettings([]byte(file))
			if err != nil {
				t.Fatal(err)
			}
			if got := settings.Delivery.Roots[0].Targets; !reflect.DeepEqual(got, []string{"production"}) {
				t.Errorf("app's environments = %v, want [production]", got)
			}
			// dev keeps its place in the cluster, where a Kubernetes root held away from it is pruned.
			if dev := settings.Delivery.Targets[0]; dev.Terraform != nil || dev.NamespaceOmitted != (kind != "terraform") {
				t.Errorf("dev = %+v, want no Terraform settings, and a namespace only beside a Kubernetes root", dev)
			}
		})
	}
}
