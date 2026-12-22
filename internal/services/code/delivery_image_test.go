package code_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// imageFile is a /cobranch.yaml whose delivery key holds options, roots and environments, each indented as the key's
// value.
func imageFile(options, roots, environments string) string {
	return "delivery:\n  options:\n" + options + "  roots:\n" + roots + "  environments:\n" + environments
}

const (
	imageOptions = "    image:\n      registry: dev.example.com/acme\n"
	imageRoots   = "    image:\n      api:\n        source: ci.example.com/acme/api:${commit.short}\n        repository: api\n" +
		"        tags: [\"${commit.short}\", latest]\n"
	imageEnvironments = "    dev:\n      branches: [\"**\", \"!main\"]\n"
)

// imageCase is a /cobranch.yaml that declares image roots, and what it parses to or why it doesn't.
type imageCase struct {
	name     string
	settings string
	want     code.DeliverySettings
	wantErr  string
}

// imageCases are TestParseSettingsImage's.
func imageCases() []imageCase {
	password := uuid.MustParse("0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63")
	api := code.Root{Name: "api", Image: &code.ImageRoot{Source: "ci.example.com/acme/api:${commit.short}", Repository: "api",
		Tags: []string{"${commit.short}", "latest"}}}
	signedIn := &code.RegistryCredentials{Username: code.EnvValue{Value: "robot"}, Password: code.EnvValue{SecretID: &password}}
	return []imageCase{
		{name: "environments publish to registries of their own, one signed in",
			settings: imageFile(imageOptions, imageRoots, imageEnvironments+
				"    prod:\n      branches: [main]\n      image:\n        registry: prod.example.com:5000/acme\n"+
				"        credentials:\n          username: robot\n          password: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}\n"),
			want: code.DeliverySettings{Roots: []code.Root{api}, Targets: []code.Target{
				{Name: "dev", Branches: []string{"**", "!main"}, EveryRoot: true, Image: &code.ImageOptions{Registry: "dev.example.com/acme"}},
				{Name: "prod", Branches: []string{"main"}, EveryRoot: true,
					Image: &code.ImageOptions{Registry: "prod.example.com:5000/acme", Credentials: signedIn}},
			}}},
		{name: "sources that sign in, an environment's over the options', beside a Kubernetes root that waits for the image",
			settings: imageFile(imageOptions+"      sources:\n        ci.example.com: {username: ci, password: a}\n        cache.example.com:5000: {username: ci, password: b}\n",
				"    image:\n      api:\n        source: ci.example.com/acme/api:${commit.short}\n        repository: api\n        tags: [latest]\n"+
					"    manifests:\n      app: {path: deploy, dependsOn: [api]}\n",
				"    dev:\n      branches: [main]\n      kubernetes: {namespace: shop}\n      image:\n        sources:\n"+
					"          ci.example.com:\n            username: robot\n            password: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}\n"),
			want: code.DeliverySettings{Roots: []code.Root{
				{Name: "api", Image: &code.ImageRoot{Source: "ci.example.com/acme/api:${commit.short}", Repository: "api", Tags: []string{"latest"}}},
				{Name: "app", Path: "deploy", DependsOn: []string{"api"}}},
				Targets: []code.Target{{Name: "dev", Branches: []string{"main"}, Namespace: "shop", EveryRoot: true,
					Image: &code.ImageOptions{Registry: "dev.example.com/acme", Sources: map[string]code.RegistryCredentials{
						"ci.example.com":         *signedIn,
						"cache.example.com:5000": {Username: code.EnvValue{Value: "ci"}, Password: code.EnvValue{Value: "b"}}}}}}}},
		{name: "a drift interval, an environment's over the options'",
			settings: imageFile(imageOptions+"      driftInterval: 1h\n", imageRoots, imageEnvironments+
				"    prod:\n      branches: [main]\n      image:\n        driftInterval: 5m\n"),
			want: code.DeliverySettings{Roots: []code.Root{api}, Targets: []code.Target{
				{Name: "dev", Branches: []string{"**", "!main"}, EveryRoot: true,
					Image: &code.ImageOptions{Registry: "dev.example.com/acme", DriftInterval: time.Hour}},
				{Name: "prod", Branches: []string{"main"}, EveryRoot: true,
					Image: &code.ImageOptions{Registry: "dev.example.com/acme", DriftInterval: 5 * time.Minute}},
			}}},
		{name: "a root that names credentials", settings: imageFile(imageOptions, "    image:\n      api:\n        source: a.example.com/api:1\n        repository: api\n"+
			"        tags: [latest]\n        sourceCredentials: {username: a, password: b}\n", imageEnvironments),
			wantErr: `/cobranch.yaml: line 11: api takes no "sourceCredentials"`},
		{name: "a source named by more than its host", settings: imageFile("    image:\n      registry: dev.example.com\n      sources:\n        ci.example.com/acme: {username: a, password: b}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 6: a source is named by its registry's host, with its port if it has one, such as registry.example.com"},
		{name: "sources as a list", settings: imageFile("    image:\n      registry: dev.example.com\n      sources: [ci.example.com]\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 5: sources must map registries' hosts to their credentials"},
		{name: "a source without a password", settings: imageFile("    image:\n      registry: dev.example.com\n      sources:\n        ci.example.com: {username: a}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 6: ci.example.com needs a username, and a password or an idToken"},
	}
}

// imageRefusals are the files TestParseSettingsImage expects refused, each with why.
func imageRefusals() []imageCase {
	return []imageCase{
		{name: "no registry", settings: imageFile("", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 11: roots declares an image root for dev, so it needs image's registry, its own or options', or the root names its environments"},
		{name: "image without an image root", settings: imageFile("", "    manifests:\n      app: {path: deploy}\n",
			"    dev:\n      branches: [main]\n      image: {registry: dev.example.com}\n"),
			wantErr: "/cobranch.yaml: line 9: roots declares no image root for dev, so it takes no image"},
		{name: "kubernetes with image roots alone", settings: imageFile(imageOptions, imageRoots,
			"    dev:\n      branches: [main]\n      kubernetes: {namespace: shop}\n"),
			wantErr: "/cobranch.yaml: line 14: roots declares no Kubernetes root, so dev takes no kubernetes"},
		{name: "a registry with a scheme", settings: imageFile("    image:\n      registry: https://dev.example.com\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 4: registry must be a registry's host, with its port and a path if it has them, such as registry.example.com/acme"},
		{name: "a root without a source", settings: imageFile(imageOptions, "    image:\n      api:\n        repository: api\n        tags: [latest]\n", imageEnvironments),
			wantErr: "/cobranch.yaml: line 8: api needs a source"},
		{name: "a root without tags", settings: imageFile(imageOptions, "    image:\n      api:\n        source: a.example.com/api:1\n        repository: api\n", imageEnvironments),
			wantErr: "/cobranch.yaml: line 8: api needs tags"},
		{name: "a root of nothing", settings: imageFile(imageOptions, "    image:\n      api:\n", imageEnvironments),
			wantErr: "/cobranch.yaml: line 7: api needs a source, a repository and tags"},
		{name: "a root with a path", settings: imageFile(imageOptions, "    image:\n      api:\n        path: .\n", imageEnvironments),
			wantErr: `/cobranch.yaml: line 8: api takes no "path"`},
		{name: "a tag twice", settings: imageFile(imageOptions, "    image:\n      api:\n        source: a.example.com/api:1\n        repository: api\n        tags: [latest, latest]\n", imageEnvironments),
			wantErr: `/cobranch.yaml: line 10: tags names "latest" twice`},
		{name: "a tag's unknown variable", settings: imageFile(imageOptions, "    image:\n      api:\n        source: a.example.com/api:1\n        repository: api\n        tags: [\"${sha}\"]\n", imageEnvironments),
			wantErr: "/cobranch.yaml: line 10: ${sha} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
		{name: "a drift interval under a minute", settings: imageFile("    image:\n      registry: dev.example.com\n      driftInterval: 5s\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 5: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
		{name: "a drift interval that is no duration", settings: imageFile(imageOptions, imageRoots,
			"    dev:\n      branches: [main]\n      image: {driftInterval: often}\n"),
			wantErr: "/cobranch.yaml: line 14: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
		{name: "credentials without a password", settings: imageFile("    image:\n      registry: dev.example.com\n      credentials: {username: robot}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 5: credentials needs a username, and a password or an idToken"},
		{name: "a password that is a number", settings: imageFile("    image:\n      registry: dev.example.com\n      credentials: {username: robot, password: 12}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 5: credentials's password must be a string, or {secret: <a secret's ID>}"},
		{name: "a secret that is no ID", settings: imageFile("    image:\n      registry: dev.example.com\n      credentials: {username: robot, password: {secret: mine}}\n", imageRoots, imageEnvironments),
			wantErr: "/cobranch.yaml: line 5: a secret is named by its ID"},
	}
}

func TestParseSettingsImage(t *testing.T) {
	for _, tt := range slices.Concat(imageCases(), imageRefusals(), imageIDTokenCases()) {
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
			if !reflect.DeepEqual(settings.Delivery, tt.want) {
				t.Errorf("ParseSettings().Delivery = %+v, want %+v", settings.Delivery, tt.want)
			}
		})
	}
}
