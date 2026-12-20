package delivery_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
)

// TestPlanForImage plans an environment's image roots apart from those it renders, each with its source and its
// destinations in the environment's registry, every variable expanded, and the credentials of each side.
func TestPlanForImage(t *testing.T) {
	signedIn := &code.RegistryCredentials{Username: code.EnvValue{Value: "robot"}, Password: code.EnvValue{SecretID: &token}}
	image := func(source, repository string, tags ...string) code.Root {
		return code.Root{Name: "api", Image: &code.ImageRoot{Source: source, Repository: repository, Tags: tags}}
	}
	api := image("ci.example.com/acme/api:${commit.short}", "${repository}/api", "${commit.short}", "${environment}")
	registry := &code.ImageOptions{Registry: "prod.example.com:5000/acme/", Credentials: signedIn}
	ci := code.RegistryCredentials{Username: code.EnvValue{Value: "ci"}, Password: code.EnvValue{Value: "ci-pass"}}
	sources := map[string]code.RegistryCredentials{"ci.example.com": ci}
	tests := []struct {
		name          string
		target        code.Target
		roots         []code.Root
		wantImages    []delivery.ImageRoot
		wantRoots     []delivery.PlannedRoot
		wantNamespace string
		wantErr       string
	}{
		{name: "an image root before the root that waits for it", target: code.Target{Name: "prod", Namespace: "shop", Image: registry},
			roots: []code.Root{api, {Name: "app", DependsOn: []string{"api"}, Path: "deploy"}},
			wantImages: []delivery.ImageRoot{{Name: "api", Source: "ci.example.com/acme/api:3b7d0c4",
				Destinations:           []string{"prod.example.com:5000/acme/site/api:3b7d0c4", "prod.example.com:5000/acme/site/api:prod"},
				DestinationCredentials: signedIn}},
			wantRoots: []delivery.PlannedRoot{{Name: "app", DependsOn: []string{"api"}, Path: "deploy", Kind: delivery.Manifests}}, wantNamespace: "shop"},
		{name: "a source by digest that signs in, to a registry that doesn't",
			target: code.Target{Name: "dev", Image: &code.ImageOptions{Registry: "dev.example.com", Sources: sources}},
			roots: []code.Root{{Name: "api", DependsOn: []string{"base"}, Image: &code.ImageRoot{Source: "ci.example.com/api@sha256:" + strings.Repeat("a", 64),
				Repository: "api", Tags: []string{"latest"}}}},
			wantImages: []delivery.ImageRoot{{Name: "api", DependsOn: []string{"base"}, Source: "ci.example.com/api@sha256:" + strings.Repeat("a", 64),
				Destinations: []string{"dev.example.com/api:latest"}, SourceCredentials: &ci}}},
		{name: "a source on a host the environment names no credentials for is read as anyone",
			target: code.Target{Name: "dev", Image: &code.ImageOptions{Registry: "dev.example.com", Sources: sources}},
			roots:  []code.Root{image("ci.example.com.attacker.test/api:1", "api", "latest"), {Name: "port", Image: &code.ImageRoot{Source: "ci.example.com:8443/api:1", Repository: "port", Tags: []string{"1"}}}},
			wantImages: []delivery.ImageRoot{
				{Name: "api", Source: "ci.example.com.attacker.test/api:1", Destinations: []string{"dev.example.com/api:latest"}},
				{Name: "port", Source: "ci.example.com:8443/api:1", Destinations: []string{"dev.example.com/port:1"}}}},
		{name: "an environment with no registry", target: code.Target{Name: "prod"}, roots: []code.Root{api},
			wantErr: "root api: it is an image root, and environment prod names no registry to publish it to"},
		{name: "a source without a tag", target: code.Target{Name: "prod", Image: registry}, roots: []code.Root{image("ci.example.com/acme/api", "api", "latest")},
			wantErr: `root api: source "ci.example.com/acme/api" is no image: name its registry, its repository and a tag or a digest`},
		{name: "a source without a registry", target: code.Target{Name: "prod", Image: registry}, roots: []code.Root{image("api:1", "api", "latest")},
			wantErr: `root api: source "api:1" is no image`},
		{name: "a repository in capitals", target: code.Target{Name: "prod", Image: registry}, roots: []code.Root{image("ci.example.com/api:1", "API", "latest")},
			wantErr: `root api: repository "API" is no repository`},
		{name: "a tag a branch's name makes invalid", target: code.Target{Name: "prod", Image: registry}, roots: []code.Root{image("ci.example.com/api:1", "api", "${branch}")},
			wantErr: `root api: tag "feature/login" is no tag`},
		{name: "two roots that publish one tag", target: code.Target{Name: "prod", Image: registry},
			roots: []code.Root{image("ci.example.com/api:1", "api", "latest"),
				{Name: "other", Image: &code.ImageRoot{Source: "ci.example.com/other:1", Repository: "api", Tags: []string{"1", "latest"}}}},
			wantErr: "root other: it publishes prod.example.com:5000/acme/api:latest, which is root api's too: give one of them a repository or tags of its own"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.target.EveryRoot = true
			got, err := delivery.PlanFor(tt.roots, tt.target, delivery.Context{Branch: "feature/login", Commit: "3b7d0c4e9f", Repository: "site"})
			want := delivery.Plan{Namespace: tt.wantNamespace, Roots: tt.wantRoots, Images: tt.wantImages, Variables: got.Variables}
			checkPlan(t, got, err, want, tt.wantErr)
		})
	}
}

// checkPlan checks that PlanFor answered want, or refused with wantErr when it names why.
func checkPlan(t *testing.T, got delivery.Plan, err error, want delivery.Plan, wantErr string) {
	t.Helper()
	if wantErr != "" {
		if !errors.Is(err, delivery.ErrInvalid) || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("PlanFor() = %v, want ErrInvalid %q", err, wantErr)
		}
		return
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("PlanFor() = %+v, %v, want %+v", got, err, want)
	}
}

// TestRecorded names a root's source by the digest a delivery recorded for it, whatever named it before, and keeps
// the rest of the root.
func TestRecorded(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	tests := []struct {
		name, source, want string
	}{
		{name: "a tag", source: "ci.example.com/acme/api:3b7d0c4", want: "ci.example.com/acme/api@" + digest},
		{name: "a tag on a registry with a port", source: "ci.example.com:5000/acme/api:latest", want: "ci.example.com:5000/acme/api@" + digest},
		{name: "a digest", source: "ci.example.com:5000/api@sha256:" + strings.Repeat("a", 64), want: "ci.example.com:5000/api@" + digest},
		{name: "a tag and a digest", source: "ci.example.com/api:1@sha256:" + strings.Repeat("a", 64), want: "ci.example.com/api@" + digest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := delivery.ImageRoot{Name: "api", DependsOn: []string{"base"}, Source: tt.source, Destinations: []string{"prod.example.com/api:latest"}}
			got := delivery.Recorded(root, digest)
			want := root
			want.Source, want.Digest = tt.want, digest
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Recorded() = %+v, want %+v", got, want)
			}
		})
	}
}
