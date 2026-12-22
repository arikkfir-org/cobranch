package code_test

import (
	"errors"
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
)

// tagFile is a /cobranch.yaml that publishes image root release, with tags, to a registry, and declares environments.
func tagFile(rootLines, environments string) string {
	return "delivery:\n  options:\n    image:\n      registry: registry.example.com/acme\n  roots:\n    image:\n      release:\n" +
		"        source: registry.example.com/acme/api:${commit.short}\n        repository: api\n" + rootLines +
		"  environments:\n" + environments
}

// TestParseSettingsTags reads an environment that delivers tags, and the roots it delivers.
func TestParseSettingsTags(t *testing.T) {
	t.Parallel()
	const tagged = "        tags: [\"${tag}\"]\n"
	registry := &code.ImageOptions{Registry: "registry.example.com/acme"}
	root := func(tag string, targets ...string) code.Root {
		return code.Root{Name: "release", Targets: targets, Image: &code.ImageRoot{Source: "registry.example.com/acme/api:${commit.short}",
			Repository: "api", Tags: []string{tag}}}
	}
	tests := []struct {
		name     string
		settings string
		want     code.DeliverySettings
	}{
		{name: "an environment of tags that main must reach", settings: tagFile(tagged+"        environments: [release]\n",
			"    release:\n      tags: [\"v*\", \"!v*-rc*\"]\n      reachableFrom: main\n"),
			want: code.DeliverySettings{Roots: []code.Root{root("${tag}", "release")}, Targets: []code.Target{
				{Name: "release", Tags: []string{"v*", "!v*-rc*"}, ReachableFrom: "main", EveryRoot: true, Image: registry}}}},
		{name: "an environment of tags beside one of branches", settings: tagFile("        tags: [\"${commit.short}\"]\n",
			"    release:\n      tags: [\"v*\"]\n    production:\n      branches: [main]\n"),
			want: code.DeliverySettings{Roots: []code.Root{root("${commit.short}")}, Targets: []code.Target{
				{Name: "release", Tags: []string{"v*"}, EveryRoot: true, Image: registry},
				{Name: "production", Branches: []string{"main"}, EveryRoot: true, Image: registry}}}},
		{name: "an escaped ${tag}", settings: tagFile("        tags: [\"$${tag}\"]\n", "    production:\n      branches: [main]\n"),
			want: code.DeliverySettings{Roots: []code.Root{root("$${tag}")}, Targets: []code.Target{
				{Name: "production", Branches: []string{"main"}, EveryRoot: true, Image: registry}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			settings, err := code.ParseSettings([]byte(tt.settings))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(settings.Delivery, tt.want) {
				t.Errorf("ParseSettings() = %+v, want %+v", settings.Delivery, tt.want)
			}
		})
	}
}

// manifestsFile is a /cobranch.yaml whose manifests root app goes to environment release, of tags, with the lines
// given under its kubernetes.
func manifestsFile(kubernetes string) string {
	return "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    release:\n      tags: [\"v*\"]\n      kubernetes:\n" + kubernetes
}

// TestParseSettingsTagRefusals refuses an environment of tags, and a use of ${tag} or ${branch}, that can't be
// delivered, at the line at fault.
func TestParseSettingsTagRefusals(t *testing.T) {
	t.Parallel()
	const tagged = "        tags: [\"${tag}\"]\n"
	const release = "    release:\n      tags: [\"v*\"]\n"
	tests := []struct {
		name     string
		settings string
		wantErr  string
	}{
		{name: "branches and tags", settings: tagFile(tagged, "    release:\n      branches: [main]\n      tags: [\"v*\"]\n"),
			wantErr: "/cobranch.yaml: line 14: release names branches and tags: an environment delivers one or the other"},
		{name: "tags that are no list", settings: tagFile(tagged, "    release:\n      tags: v*\n"),
			wantErr: "/cobranch.yaml: line 13: tags must list one or more tag patterns"},
		{name: "reachableFrom without tags", settings: tagFile(tagged, "    release:\n      branches: [main]\n      reachableFrom: main\n"),
			wantErr: "/cobranch.yaml: line 14: release delivers branches, and reachableFrom is for an environment that delivers tags"},
		{name: "reachableFrom that lists branches", settings: tagFile(tagged, release+"      reachableFrom: [main, stable]\n"),
			wantErr: "/cobranch.yaml: line 14: reachableFrom names one branch, such as main: a tag is delivered only when that branch reaches its commit"},
		{name: "reachableFrom that is a pattern", settings: tagFile(tagged, release+"      reachableFrom: \"release/*\"\n"),
			wantErr: "/cobranch.yaml: line 14: reachableFrom names one branch, such as main: a tag is delivered only when that branch reaches its commit"},
		{name: "${tag} in a root that lists no environments", settings: tagFile(tagged, release),
			wantErr: "/cobranch.yaml: line 10: release uses ${tag}, which only a tag's delivery sets: list, under its environments, the ones that deliver tags"},
		{name: "${tag} in a root an environment of branches delivers", settings: tagFile(tagged+"        environments: [release, production]\n",
			release+"    production:\n      branches: [main]\n"),
			wantErr: "/cobranch.yaml: line 10: release uses ${tag}, which only a tag's delivery sets: list, under its environments, the ones that deliver tags"},
		{name: "${branch.slug} in a root an environment of tags delivers", settings: tagFile("        tags: [\"${branch.slug}\"]\n", release),
			wantErr: "/cobranch.yaml: line 10: release uses ${branch} or ${branch.slug}, which a tag's delivery doesn't set, and release delivers tags: keep the root from it with its environments"},
		{name: "a namespace of ${branch.slug}", settings: manifestsFile("        namespace: shop-${branch.slug}\n"),
			wantErr: "/cobranch.yaml: line 9: release delivers tags, so its namespace takes no ${branch} or ${branch.slug}"},
		{name: "a namespace of ${tag}", settings: manifestsFile("        namespace: shop-${tag}\n"),
			wantErr: "/cobranch.yaml: line 9: a namespace takes no ${tag}: an environment keeps one namespace"},
		{name: "a Helm root's namespace of ${tag}", settings: "delivery:\n  roots:\n    helm:\n      web:\n        path: chart\n        namespace: shop-${tag}\n" +
			"        environments: [release]\n  environments:\n" + release,
			wantErr: "/cobranch.yaml: line 6: a namespace takes no ${tag}: an environment keeps one namespace"},
		{name: "a URL of ${branch}", settings: manifestsFile("        namespace: shop\n        url: https://${branch}.example.com\n"),
			wantErr: "/cobranch.yaml: line 10: release delivers tags, so its url takes no ${branch} or ${branch.slug}"},
		{name: "a URL of ${tag}", settings: manifestsFile("        namespace: shop\n        url: https://${tag}.example.com\n"),
			wantErr: "/cobranch.yaml: line 10: a URL takes no ${tag}: an environment keeps one URL"},
		{name: "${tag} in a root of targets", settings: "delivery:\n  targets:\n    prod:\n      branches: [main]\n      namespace: shop\n" +
			"  roots:\n    - path: deploy/${tag}\n",
			wantErr: "/cobranch.yaml: line 7: ${tag} is set only in a tag's delivery, which only environments make: declare environments rather than targets"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := code.ParseSettings([]byte(tt.settings))
			var bad *code.SettingsError
			if !errors.As(err, &bad) || err.Error() != tt.wantErr {
				t.Errorf("ParseSettings() = %v, want *SettingsError %q", err, tt.wantErr)
			}
		})
	}
}
