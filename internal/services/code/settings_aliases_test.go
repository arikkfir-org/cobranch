package code_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
)

func TestParseSettingsAliases(t *testing.T) {
	const robot = "{username: robot, password: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}}"
	image := "      image:\n        registry: prod.example.com/acme\n        credentials: " + robot + "\n        sources:\n" +
		"          ci.example.com: " + robot + "\n          cache.example.com:5000: " + robot + "\n"
	tests := []struct {
		name    string
		aliased string
		written string
	}{
		{name: "jobs",
			aliased: "jobs:\n  ci/build: &build\n    on: &push\n      push: {branches: [main]}\n    script: make build\n    permissions: &permissions [repo.read, annotations.write]\n" +
				"  ci/lint: *build\n  ci/test:\n    on: *push\n    script: make test\n    permissions: *permissions\n",
			written: "jobs:\n  ci/build:\n    on: {push: {branches: [main]}}\n    script: make build\n    permissions: [repo.read, annotations.write]\n" +
				"  ci/lint:\n    on: {push: {branches: [main]}}\n    script: make build\n    permissions: [repo.read, annotations.write]\n" +
				"  ci/test:\n    on: {push: {branches: [main]}}\n    script: make test\n    permissions: [repo.read, annotations.write]\n"},
		{name: "branches",
			aliased: "branches:\n  main:\n    requires: &requires\n      annotations: [ci/build, ci/test]\n      reviews: {approvals: 2}\n  release:\n    requires: *requires\n",
			written: "branches:\n  main:\n    requires: {annotations: [ci/build, ci/test], reviews: {approvals: 2}}\n" +
				"  release:\n    requires: {annotations: [ci/build, ci/test], reviews: {approvals: 2}}\n"},
		{name: "delivery roots, and environments' credentials and sources, an alias inside an aliased block among them",
			aliased: "delivery:\n  roots:\n    image:\n      api:\n        source: ci.example.com/acme/api:${commit.short}\n        repository: api\n" +
				"        tags: &tags [\"${commit.short}\", latest]\n      web:\n        source: ci.example.com/acme/web:${commit.short}\n        repository: web\n        tags: *tags\n" +
				"  environments:\n    release:\n      branches: [main]\n      image: &image\n        registry: prod.example.com/acme\n" +
				"        credentials: &registry\n          username: robot\n          password: {secret: 0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63}\n" +
				"        sources:\n          ci.example.com: *registry\n          cache.example.com:5000: *registry\n" +
				"    staging:\n      branches: [develop]\n      image: *image\n",
			written: "delivery:\n  roots:\n    image:\n      api:\n        source: ci.example.com/acme/api:${commit.short}\n        repository: api\n" +
				"        tags: [\"${commit.short}\", latest]\n      web:\n        source: ci.example.com/acme/web:${commit.short}\n        repository: web\n" +
				"        tags: [\"${commit.short}\", latest]\n  environments:\n    release:\n      branches: [main]\n" + image +
				"    staging:\n      branches: [develop]\n" + image},
		{name: "a merge key, the mapping's own keys over the merged ones",
			aliased: "jobs:\n  ci/build: &build\n    on: {push: {}}\n    script: make build\n    timeout: 30m\n  ci/test:\n    <<: *build\n    script: make test\n",
			written: "jobs:\n  ci/build:\n    on: {push: {}}\n    script: make build\n    timeout: 30m\n  ci/test:\n    on: {push: {}}\n    script: make test\n    timeout: 30m\n"},
		{name: "a merge key of a list, an earlier mapping's keys over a later one's",
			aliased: "jobs:\n  a: &a {on: {manual: }, script: a, timeout: 10m}\n  b: &b {on: {push: {}}, script: b, checkout: false}\n  c:\n    <<: [*a, *b]\n    timeout: 20m\n",
			written: "jobs:\n  a: {on: {manual: }, script: a, timeout: 10m}\n  b: {on: {push: {}}, script: b, checkout: false}\n" +
				"  c: {on: {manual: }, script: a, checkout: false, timeout: 20m}\n"},
		{name: "a merge key in a pod's spec",
			aliased: "jobs:\n  ci/test:\n    on: {push: }\n    pod:\n      containers:\n        - &go {name: test, image: \"golang:1.27\"}\n        - {<<: *go, name: lint}\n",
			written: "jobs:\n  ci/test:\n    on: {push: }\n    pod:\n      containers:\n        - {name: test, image: \"golang:1.27\"}\n        - {name: lint, image: \"golang:1.27\"}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want, err := code.ParseSettings([]byte(tt.written))
			if err != nil {
				t.Fatalf("ParseSettings(written) = %v", err)
			}
			got, err := code.ParseSettings([]byte(tt.aliased))
			if err != nil {
				t.Fatalf("ParseSettings(aliased) = %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ParseSettings(aliased) = %+v, want %+v", got, want)
			}
		})
	}
}

func TestParseSettingsAliasRefusals(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		wantErr  string
	}{
		{name: "a key inside an aliased block names the line it is written on",
			settings: "branches:\n  main:\n    requires:\n      mergeQueue: &queue\n        timeout: 2h\n  release:\n    requires:\n      reviews: *queue\n",
			wantErr:  `/cobranch.yaml: line 5: reviews takes no "timeout"`},
		{name: "an aliased block refused as a whole names the alias's line",
			settings: "branches:\n  main:\n    requires:\n      annotations: &names [ci/build]\n  release:\n    requires:\n      reviews: *names\n",
			wantErr:  "/cobranch.yaml: line 7: reviews must be a mapping"},
		{name: "a merged key names the line it is written on",
			settings: "branches:\n  main:\n    requires:\n      mergeQueue: &queue\n        timeout: 2h\n  release:\n    requires:\n      reviews:\n        <<: *queue\n        approvals: 1\n",
			wantErr:  `/cobranch.yaml: line 5: reviews takes no "timeout"`},
		{name: "an alias inside the list it names", settings: "branches:\n  main:\n    requires:\n      annotations: &names [ci/build, *names]\n",
			wantErr: "/cobranch.yaml: line 4: alias *names is inside the block it names"},
		{name: "a mapping merged into itself", settings: "jobs:\n  ci/build: &build\n    on: {push: {}}\n    <<: *build\n",
			wantErr: "/cobranch.yaml: line 4: alias *build is inside the block it names"},
		{name: "aliases of aliases, each level ten times the last", settings: aliasBomb(5),
			wantErr: "/cobranch.yaml: line 10: aliases expand to more than 100000 nodes"},
		{name: "a merge key of a scalar", settings: "jobs:\n  ci/build:\n    <<: build\n", wantErr: "/cobranch.yaml: line 3: << merges a mapping, or a list of mappings"},
		{name: "a merge key of a list of scalars", settings: "jobs:\n  ci/build:\n    <<: [build]\n", wantErr: "/cobranch.yaml: line 3: << merges a mapping, or a list of mappings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkSettings(t, tt.settings, nil, tt.wantErr) })
	}
}

// aliasBomb is a /cobranch.yaml whose Helm values hold levels lists after a list of ten values, each of ten aliases of
// the list before it.
func aliasBomb(levels int) string {
	var b strings.Builder
	b.WriteString("delivery:\n  roots:\n    helm:\n      app:\n        values:\n          l0: &l0 [" + strings.Repeat("lol, ", 9) + "lol]\n")
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&b, "          l%d: &l%d [%s*l%d]\n", i, i, strings.Repeat(fmt.Sprintf("*l%d, ", i-1), 9), i-1)
	}
	return b.String()
}
