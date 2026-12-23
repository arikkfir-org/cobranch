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
// keeps: bucketFile joins a root's keys, after which it names bucket web, and what the environment sets for that
// bucket to them.
const (
	bucketJob    = "jobs:\n  ci/site:\n    on:\n      push: {}\n    script: make site\n    artifacts: [{source: /dist}]\n"
	bucketSecret = "0190a3e8-7d0b-7c5e-9a51-3c1f2b6d4e70"
	bucketKey    = "{url: gs://example-bucket, credentials: {key: {secret: " + bucketSecret + "}}}"
)

func bucketFile(root, bucket string) string {
	file := bucketJob + "delivery:\n  roots:\n    bucket:\n      site:\n" + root + "        bucket: web\n  environments:\n    production:\n      branches: [main]\n"
	if bucket != "" {
		file += "      buckets: {web: " + bucket + "}\n"
	}
	return file
}

// TestParseSettingsBucketRoot reads a bucket root: its artifact, with the job that keeps it, its prefix, whether it
// deletes what the artifact lacks and its headers, in the file's order, and refuses one that names no artifact a
// job keeps, one that deletes without saying under which prefix, and headers no object carries.
func TestParseSettingsBucketRoot(t *testing.T) {
	const source = "        source: {artifact: dist}\n"
	const kept = source + "        deleteAbsent: false\n"
	taken := &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true}
	tests := []struct {
		name, root, wantErr string
		want                *code.BucketRoot
	}{
		{name: "an artifact under a prefix", root: source + "        prefix: docs/\n", want: &code.BucketRoot{Artifact: taken, Bucket: "web", Prefix: "docs/", DeleteAbsent: true}},
		{name: "the whole bucket, written so", root: source + "        prefix: \"\"\n", want: &code.BucketRoot{Artifact: taken, Bucket: "web", DeleteAbsent: true}},
		{name: "no prefix, deleting nothing", root: kept, want: &code.BucketRoot{Artifact: taken, Bucket: "web"}},
		{name: "a prefix and headers, in the file's order", root: kept + "        prefix: site/${branch}/\n        headers:\n" +
			"          \"**\": {Cache-Control: no-cache}\n" +
			"          \"bundles/**\":\n            Cache-Control: \"public, max-age=31536000, immutable\"\n            Content-Type: application/gzip\n" +
			"          \"*.txt\": {Content-Disposition: attachment, Content-Encoding: gzip, Content-Language: en}\n",
			want: &code.BucketRoot{Artifact: taken, Bucket: "web", Prefix: "site/${branch}/", Headers: []code.HeaderRule{
				{Pattern: "**", Headers: code.ObjectHeaders{CacheControl: "no-cache"}},
				{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: "public, max-age=31536000, immutable", ContentType: "application/gzip"}},
				{Pattern: "*.txt", Headers: code.ObjectHeaders{ContentDisposition: "attachment", ContentEncoding: "gzip", ContentLanguage: "en"}}}}},
		{name: "no source", root: "        prefix: site/\n", wantErr: "line 11: site needs a source"},
		{name: "a source that is a reference", root: "        source: ci.example.com/site:1\n",
			wantErr: "line 11: source must be artifact: the name of an artifact a job keeps"},
		{name: "an artifact no job keeps", root: "        source: {artifact: image}\n        prefix: a/\n", wantErr: "line 11: no job keeps artifact image"},
		{name: "deletion without a prefix", root: source,
			wantErr: `line 11: site deletes the objects under its prefix that its artifact lacks: write its prefix, "" for the whole bucket, or deleteAbsent: false`},
		{name: "deletion under a prefix left empty", root: source + "        prefix:\n",
			wantErr: `line 11: site deletes the objects under its prefix that its artifact lacks: write its prefix, "" for the whole bucket, or deleteAbsent: false`},
		{name: "deleteAbsent that is no flag", root: source + "        deleteAbsent: sometimes\n", wantErr: "line 12: deleteAbsent must be true or false"},
		{name: "a path", root: kept + "        path: dist\n", wantErr: `line 13: site takes no "path"`},
		{name: "the rules it once took", root: kept + "        objects: []\n", wantErr: `line 13: site takes no "objects"`},
		{name: "a prefix that starts with a slash", root: source + "        prefix: /site/\n", wantErr: "line 12: prefix starts an object's key, which starts with no /"},
		{name: "a prefix with an unknown variable", root: source + "        prefix: ${version}/\n", wantErr: "line 12: ${version} is not a variable: use ${environment}, ${target}, ${branch}, ${branch.slug}, ${tag}, ${commit}, ${commit.short}, ${namespace}, ${repository}, ${organization}"},
		{name: "headers that are a list", root: kept + "        headers: []\n",
			wantErr: "line 13: headers must map one to 50 patterns of files' paths, such as bundles/**, to their headers"},
		{name: "a pattern that excludes", root: kept + "        headers:\n          \"!*.md\": {Cache-Control: no-cache}\n",
			wantErr: "line 14: headers is keyed by a pattern of files' paths, such as bundles/**, which excludes none"},
		{name: "a pattern with no headers", root: kept + "        headers:\n          \"**\": {}\n",
			wantErr: "line 14: ** must map headers, such as Cache-Control, to their values"},
		{name: "a header no object carries", root: kept + "        headers:\n          \"**\": {X-Robots-Tag: noindex}\n",
			wantErr: `line 14: ** takes no "X-Robots-Tag"`},
		{name: "a header of two lines", root: kept + "        headers:\n          \"**\": {Cache-Control: \"no-cache\\nX-Evil: 1\"}\n",
			wantErr: "line 14: Cache-Control must be one line"},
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

// TestParseSettingsBucketEnvironment reads where an environment publishes bucket roots, a bucket's URL and the
// credentials that sign in to it, its own over options', and refuses a store it can't publish to, a key written in
// the file, and an environment that names no buckets for the roots the file declares.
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
			wantErr: "line 17: driftInterval must be a duration such as 10m or 1h, from 1m to 24h"},
		{name: "no buckets", wantErr: "line 16: roots declares a bucket root for production, so it needs buckets, each with a url and credentials, its own or options', or the root names its environments"},
		{name: "no credentials", bucket: "{url: gs://example-bucket}", wantErr: "line 17: bucket web needs a url and credentials, its own or options'"},
		{name: "another store", bucket: "{url: s3://example-bucket}",
			wantErr: "line 17: url must be a bucket's, such as gs://example-bucket: Google Cloud Storage is the one store a bucket root publishes to"},
		{name: "a path in the URL", bucket: "{url: gs://example-bucket/site}",
			wantErr: "line 17: url must be a bucket's, such as gs://example-bucket: Google Cloud Storage is the one store a bucket root publishes to"},
		{name: "a key in the file", bucket: "{url: gs://example-bucket, credentials: {key: '{\"type\": \"service_account\"}'}}",
			wantErr: "line 17: credentials's key must be {secret: <a secret's ID>}"},
		{name: "a key and an ID token", bucket: "{url: gs://example-bucket, credentials: {key: {secret: " + bucketSecret + "}, idToken: {}}}",
			wantErr: "line 17: credentials needs a key or an idToken, and not both"},
		{name: "an unknown key", bucket: "{url: gs://example-bucket, prune: true}", wantErr: `line 17: bucket takes no "prune"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := bucketFile("        source: {artifact: dist}\n        deleteAbsent: false\n", tt.bucket)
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
			if got := settings.Delivery.Targets[0].Buckets["web"]; !reflect.DeepEqual(&got, tt.want) {
				t.Errorf("production's bucket web = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestParseSettingsBucketUndeclared refuses an environment's buckets in a file that declares no bucket root.
func TestParseSettingsBucketUndeclared(t *testing.T) {
	file := "delivery:\n  roots:\n    manifests:\n      app: {path: deploy}\n  environments:\n    production:\n      branches: [main]\n" +
		"      kubernetes: {namespace: app}\n      buckets: {web: " + bucketKey + "}\n"
	_, err := code.ParseSettings([]byte(file))
	if want := "/cobranch.yaml: line 9: roots declares no bucket root for production, so it takes no buckets"; err == nil || err.Error() != want {
		t.Errorf("ParseSettings() = %v, want %q", err, want)
	}
}

// TestParseSettingsBucketPrefixes refuses two bucket roots whose prefixes hold each other, so each root's objects
// are its own to write and to delete.
func TestParseSettingsBucketPrefixes(t *testing.T) {
	tests := []struct {
		name, site, docs, wantErr string
	}{
		{name: "prefixes of their own", site: "site/", docs: "docs/"},
		{name: "one prefix", site: "a/", docs: "a/", wantErr: "line 9: bucket roots site and docs publish under one prefix: give each a prefix that holds none of the other's objects"},
		{name: "one under the other", site: "", docs: "docs/", wantErr: "line 9: bucket roots site and docs publish under one prefix: give each a prefix that holds none of the other's objects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := "        source: {artifact: dist}\n        bucket: web\n        prefix: \"" + tt.site + "\"\n      docs:\n        source: {artifact: dist}\n        prefix: \"" + tt.docs + "\"\n"
			_, err := code.ParseSettings([]byte(bucketFile(root, bucketKey)))
			if (tt.wantErr == "") != (err == nil) || err != nil && err.Error() != "/cobranch.yaml: "+tt.wantErr {
				t.Errorf("ParseSettings() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// TestParseSettingsBuckets reads the buckets an environment names under buckets, each over options', and the one
// each bucket root names with its bucket key. It refuses the bucket key an environment once took, with its line, a
// root that names no bucket, or none of an environment that delivers it, and two roots under one prefix of one
// bucket.
func TestParseSettingsBuckets(t *testing.T) {
	credentials := &code.BucketCredentials{KeySecretID: new(uuid.MustParse(bucketSecret))}
	both := "      buckets:\n        web: " + bucketKey + "\n        files: {url: gs://example-files}\n"
	named := func(site, docs string) string {
		return "        source: {artifact: dist}\n        prefix: a/\n" + site + "      docs:\n        source: {artifact: dist}\n        prefix: a/\n" + docs
	}
	tests := []struct {
		name, roots, environment, wantErr string
		wantBuckets                       map[string]code.BucketOptions
	}{
		{name: "two buckets, one prefix in each", roots: named("        bucket: web\n", "        bucket: files\n"), environment: both,
			wantBuckets: map[string]code.BucketOptions{"web": {URL: "gs://example-bucket", Credentials: credentials}, "files": {URL: "gs://example-files", Credentials: credentials}}},
		{name: "one prefix in one bucket", roots: named("        bucket: web\n", "        bucket: web\n"), environment: both,
			wantErr: "line 11: bucket roots site and docs publish under one prefix: give each a prefix that holds none of the other's objects"},
		{name: "a root that names a bucket the environment lacks", roots: named("        bucket: web\n", "        bucket: cdn\n"), environment: both,
			wantErr: "line 24: root docs must name one of production's buckets with its bucket key: files, web"},
		{name: "a root that names none", roots: named("        bucket: web\n", "        deleteAbsent: false\n"), environment: both,
			wantErr: "line 17: docs needs a bucket: the name of one of its environments' buckets"},
		{name: "a root another environment delivers", roots: named("        bucket: web\n        environments: [production]\n", "        bucket: cdn\n        environments: [dev]\n"),
			environment: both + "    dev:\n      branches: [dev]\n      buckets: {cdn: {url: gs://example-dev}}\n",
			wantBuckets: map[string]code.BucketOptions{"web": {URL: "gs://example-bucket", Credentials: credentials}, "files": {URL: "gs://example-files", Credentials: credentials}}},
		{name: "the bucket key it once took", roots: named("        bucket: web\n", "        bucket: files\n"), environment: "      bucket:\n        url: gs://example-bucket\n",
			wantErr: "line 23: production names a bucket under bucket, which is read no more: name it under buckets, and have each bucket root name it with its bucket key"},
		{name: "the bucket key it once took, beside buckets", roots: named("        bucket: web\n", "        bucket: files\n"), environment: both + "      bucket: " + bucketKey + "\n",
			wantErr: "line 26: production names a bucket under bucket, which is read no more: name it under buckets, and have each bucket root name it with its bucket key"},
		{name: "a bucket with no URL", roots: named("        bucket: web\n", "        bucket: files\n"), environment: "      buckets:\n        web: " + bucketKey + "\n        files: {}\n",
			wantErr: "line 25: bucket files needs a url and credentials, its own or options'"},
		{name: "one bucket with an interval beside one without", roots: named("        bucket: web\n", "        bucket: files\n"),
			environment: "      buckets:\n        web: " + strings.Replace(bucketKey, "{url", "{driftInterval: 1h, url", 1) + "\n        files: {url: gs://example-files}\n",
			wantErr:     "line 25: production's buckets are looked at together: give them one driftInterval, or set options.bucket's alone"},
		{name: "one bucket without an interval beside one with", roots: named("        bucket: web\n", "        bucket: files\n"),
			environment: "      buckets:\n        web: " + bucketKey + "\n        files: {url: gs://example-files, driftInterval: 1h}\n",
			wantErr:     "line 25: production's buckets are looked at together: give them one driftInterval, or set options.bucket's alone"},
		{name: "a bucket's name that is none", roots: named("        bucket: web\n", "        bucket: files\n"), environment: "      buckets:\n        Web: " + bucketKey + "\n",
			wantErr: "line 24: a bucket's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"},
		{name: "buckets that are a list", roots: named("        bucket: web\n", "        bucket: files\n"), environment: "      buckets: [web]\n",
			wantErr: "line 23: buckets must map buckets' names to their url and credentials"},
		{name: "a root's bucket that is a URL", roots: named("        bucket: gs://example-bucket\n", ""), environment: both,
			wantErr: "line 15: bucket must be the name of one of the environment's buckets"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := bucketJob + "delivery:\n  options:\n    bucket: {credentials: {key: {secret: " + bucketSecret + "}}}\n  roots:\n    bucket:\n      site:\n" + tt.roots +
				"  environments:\n    production:\n      branches: [main]\n" + tt.environment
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
			production := settings.Delivery.Targets[0]
			if !reflect.DeepEqual(production.Buckets, tt.wantBuckets) || settings.Delivery.Roots[0].Bucket.Bucket != "web" {
				t.Errorf("production's buckets = %+v, root site's %q, want %+v and web", production.Buckets, settings.Delivery.Roots[0].Bucket.Bucket, tt.wantBuckets)
			}
		})
	}
}

// TestBucketsDriftInterval is the interval a target's buckets share.
func TestBucketsDriftInterval(t *testing.T) {
	tests := []struct {
		name   string
		target code.Target
		want   time.Duration
	}{
		{name: "no buckets"},
		{name: "several buckets' one interval", want: 5 * time.Minute,
			target: code.Target{Buckets: map[string]code.BucketOptions{"web": {DriftInterval: 5 * time.Minute}, "files": {DriftInterval: 5 * time.Minute}}}},
		{name: "several buckets that set none", target: code.Target{Buckets: map[string]code.BucketOptions{"web": {}, "files": {}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.target.BucketsDriftInterval(); got != tt.want {
				t.Errorf("BucketsDriftInterval() = %s, want %s", got, tt.want)
			}
		})
	}
}
