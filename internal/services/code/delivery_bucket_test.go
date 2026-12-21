package code_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// The parts of a /cobranch.yaml whose production environment publishes bucket root site, the artifact job ci/site
// keeps: bucketFile joins a root's keys and an environment's bucket key to them.
const (
	bucketJob    = "jobs:\n  ci/site:\n    on:\n      push: {}\n    script: make site\n    artifacts: [{source: /dist}]\n"
	bucketSecret = "0190a3e8-7d0b-7c5e-9a51-3c1f2b6d4e70"
	bucketKey    = "{url: gs://example-bucket, credentials: {key: {secret: " + bucketSecret + "}}}"
)

func bucketFile(root, bucket string) string {
	file := bucketJob + "delivery:\n  roots:\n    bucket:\n      site:\n" + root + "  environments:\n    production:\n      branches: [main]\n"
	if bucket != "" {
		file += "      bucket: " + bucket + "\n"
	}
	return file
}

// TestParseSettingsBucketRoot reads a bucket root: its artifact, with the job that keeps it, its prefix and its
// rules, in order, and refuses one that names no artifact a job keeps, or a rule that says what no rule may.
func TestParseSettingsBucketRoot(t *testing.T) {
	const source = "        source: {artifact: dist}\n"
	taken := &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true}
	tests := []struct {
		name, root, wantErr string
		want                *code.BucketRoot
	}{
		{name: "an artifact alone", root: source, want: &code.BucketRoot{Artifact: taken}},
		{name: "a prefix and rules, in order", root: source + "        prefix: site/${branch}/\n        objects:\n" +
			"          - paths: [\"bundles/**\"]\n            cacheControl: \"public, max-age=31536000, immutable\"\n            overwrite: false\n" +
			"          - paths: [setup.sh, \"!*.md\"]\n            cacheControl: no-cache\n            contentType: text/x-shellscript\n",
			want: &code.BucketRoot{Artifact: taken, Prefix: "site/${branch}/", Objects: []code.ObjectRule{
				{Paths: []string{"bundles/**"}, CacheControl: "public, max-age=31536000, immutable"},
				{Paths: []string{"setup.sh", "!*.md"}, CacheControl: "no-cache", ContentType: "text/x-shellscript", Overwrite: true}}}},
		{name: "no source", root: "        prefix: site/\n", wantErr: "line 11: site needs a source"},
		{name: "a source that is a reference", root: "        source: ci.example.com/site:1\n",
			wantErr: "line 11: source must be artifact: the name of an artifact a job keeps"},
		{name: "an artifact no job keeps", root: "        source: {artifact: image}\n", wantErr: "line 11: no job keeps artifact image"},
		{name: "a path", root: source + "        path: dist\n", wantErr: `line 12: site takes no "path"`},
		{name: "a prefix that starts with a slash", root: source + "        prefix: /site/\n", wantErr: "line 12: prefix starts an object's key, which starts with no /"},
		{name: "a prefix with an unknown variable", root: source + "        prefix: ${tag}/\n", wantErr: "line 12: ${tag} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
		{name: "rules that are no list", root: source + "        objects: {}\n", wantErr: "line 12: objects must list one to 50 rules"},
		{name: "a rule without paths", root: source + "        objects:\n          - cacheControl: no-cache\n", wantErr: "line 13: a rule of objects needs paths"},
		{name: "a rule with an unknown key", root: source + "        objects:\n          - paths: [a]\n            prune: true\n",
			wantErr: `line 14: a rule of objects takes no "prune"`},
		{name: "a rule whose overwrite is no flag", root: source + "        objects:\n          - paths: [a]\n            overwrite: never\n",
			wantErr: "line 14: overwrite must be true or false"},
		{name: "a header of two lines", root: source + "        objects:\n          - paths: [a]\n            cacheControl: \"no-cache\\nX-Evil: 1\"\n",
			wantErr: "line 14: cacheControl must be one line"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(bucketFile(tt.root, bucketKey)))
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
			if got := settings.Delivery.Roots[0].Bucket; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("root site = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestParseSettingsBucketEnvironment reads where an environment publishes bucket roots, its bucket's URL and the
// credentials that sign in to it, its own over options', and refuses a store it can't publish to, a key written in
// the file, and an environment that names no bucket for the roots the file declares.
func TestParseSettingsBucketEnvironment(t *testing.T) {
	secret := uuid.MustParse(bucketSecret)
	idToken := "{url: gs://example-bucket, credentials: {idToken: {audience: //iam.example.com/pool, exchange: {url: https://sts.example.com/v1/token, scope: storage}}}}"
	tests := []struct {
		name, bucket, options, wantErr string
		want                           *code.BucketOptions
	}{
		{name: "a stored key", bucket: bucketKey, want: &code.BucketOptions{URL: "gs://example-bucket", Credentials: &code.BucketCredentials{KeySecretID: &secret}}},
		{name: "an ID token", bucket: idToken, want: &code.BucketOptions{URL: "gs://example-bucket", Credentials: &code.BucketCredentials{
			IDToken: &code.RegistryIDToken{Audience: "//iam.example.com/pool",
				Exchange: code.TokenExchange{URL: "https://sts.example.com/v1/token", Audience: "//iam.example.com/pool", Scope: "storage"}}}}},
		{name: "options' credentials under its own URL", bucket: "{url: gs://other-bucket}",
			options: "  options:\n    bucket: " + bucketKey + "\n",
			want:    &code.BucketOptions{URL: "gs://other-bucket", Credentials: &code.BucketCredentials{KeySecretID: &secret}}},
		{name: "a drift interval, its own over options'", bucket: "{driftInterval: 5m}",
			options: "  options:\n    bucket: " + strings.Replace(bucketKey, "{url", "{driftInterval: 1h, url", 1) + "\n",
			want:    &code.BucketOptions{URL: "gs://example-bucket", Credentials: &code.BucketCredentials{KeySecretID: &secret}, DriftInterval: 5 * time.Minute}},
		{name: "a drift interval too short", bucket: "{url: gs://example-bucket, driftInterval: 10s}",
			wantErr: "line 15: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
		{name: "no bucket", wantErr: "line 14: roots declares a bucket root, so production needs bucket's url and credentials, its own or options'"},
		{name: "no credentials", bucket: "{url: gs://example-bucket}",
			wantErr: "line 14: roots declares a bucket root, so production needs bucket's url and credentials, its own or options'"},
		{name: "another store", bucket: "{url: s3://example-bucket}",
			wantErr: "line 15: url must be a bucket's, such as gs://example-bucket: Google Cloud Storage is the one store a bucket root publishes to"},
		{name: "a path in the URL", bucket: "{url: gs://example-bucket/site}",
			wantErr: "line 15: url must be a bucket's, such as gs://example-bucket: Google Cloud Storage is the one store a bucket root publishes to"},
		{name: "a key in the file", bucket: "{url: gs://example-bucket, credentials: {key: '{\"type\": \"service_account\"}'}}",
			wantErr: "line 15: credentials's key must be {secret: <a secret's ID>}"},
		{name: "a key and an ID token", bucket: "{url: gs://example-bucket, credentials: {key: {secret: " + bucketSecret + "}, idToken: {}}}",
			wantErr: "line 15: credentials needs a key or an idToken, and not both"},
		{name: "an unknown key", bucket: "{url: gs://example-bucket, prune: true}", wantErr: `line 15: bucket takes no "prune"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := bucketFile("        source: {artifact: dist}\n", tt.bucket)
			if tt.options != "" {
				file = strings.Replace(file, "delivery:\n", "delivery:\n"+tt.options, 1)
			}
			settings, err := code.ParseSettings([]byte(file))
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
			if got := settings.Delivery.Targets[0].Bucket; !reflect.DeepEqual(got, tt.want) {
				t.Errorf("production's bucket = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestParseSettingsBucketUndeclared refuses an environment's bucket in a file that declares no bucket root.
func TestParseSettingsBucketUndeclared(t *testing.T) {
	file := "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n" +
		"      kubernetes: {namespace: app}\n      bucket: " + bucketKey + "\n"
	_, err := code.ParseSettings([]byte(file))
	if want := "/cobranch.yaml: line 9: roots declares no bucket root, so production takes no bucket"; err == nil || err.Error() != want {
		t.Errorf("ParseSettings() = %v, want %q", err, want)
	}
}
