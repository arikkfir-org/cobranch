package delivery_test

import (
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
)

// TestPlanForBucket plans an environment's bucket roots apart from those it renders, each with its artifact where
// its pod unpacks it, the environment's bucket and credentials, its prefix expanded, and its rules as they are.
func TestPlanForBucket(t *testing.T) {
	credentials := &code.BucketCredentials{KeySecretID: &token}
	bucket := &code.BucketOptions{URL: "gs://example-bucket", Credentials: credentials}
	rules := []code.ObjectRule{{Paths: []string{"bundles/**"}, CacheControl: "immutable"}}
	root := func(name, prefix string) code.Root {
		return code.Root{Name: name, Bucket: &code.BucketRoot{Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true}, Prefix: prefix, Objects: rules}}
	}
	planned := func(name, prefix string) delivery.BucketRoot {
		return delivery.BucketRoot{Name: name, URL: "gs://example-bucket", Prefix: prefix, Objects: rules, Credentials: credentials,
			Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true, Target: "/cobranch-bucket/dist"}}
	}
	tests := []struct {
		name        string
		target      code.Target
		roots       []code.Root
		wantBuckets []delivery.BucketRoot
		wantErr     string
	}{
		{name: "a root at the bucket's top", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{root("site", "")},
			wantBuckets: []delivery.BucketRoot{planned("site", "")}},
		{name: "two roots under prefixes of their own, variables expanded", target: code.Target{Name: "prod", Bucket: bucket},
			roots:       []code.Root{root("site", "${environment}/site/"), root("docs", "${environment}/docs/${commit.short}/")},
			wantBuckets: []delivery.BucketRoot{planned("site", "prod/site/"), planned("docs", "prod/docs/3b7d0c4/")}},
		{name: "an environment with no bucket", target: code.Target{Name: "prod"}, roots: []code.Root{root("site", "")},
			wantErr: "root site: it is a bucket root, and environment prod names no bucket to publish it to"},
		{name: "two roots under one prefix", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{root("site", "a/"), root("docs", "a/")},
			wantErr: `root docs: it publishes under "a/", where root site publishes too: give one of them a prefix of its own`},
		{name: "a root under another's prefix", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{root("site", ""), root("docs", "docs/")},
			wantErr: `root docs: it publishes under "docs/", where root site publishes too`},
		{name: "a prefix too long", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{root("site", strings.Repeat("a", 513))},
			wantErr: "starts no object's key: one line of 512 bytes at most, with no / first"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.target.EveryRoot = true
			got, err := delivery.PlanFor(tt.roots, tt.target, delivery.Context{Branch: "feature/login", Commit: "3b7d0c4e9f", Repository: "site"})
			checkPlan(t, got, err, delivery.Plan{Buckets: tt.wantBuckets, Variables: got.Variables}, tt.wantErr)
		})
	}
}

// TestPlanObjects orders a bucket root's files by its rules, then by path, each with the first rule that matches
// it; a file no rule matches is written last, over what is there, with the type its extension names. The files'
// extensions are those Go names a type for by itself, whatever the machine's own tables say.
func TestPlanObjects(t *testing.T) {
	rules := []code.ObjectRule{
		{Paths: []string{"bundles/**"}, CacheControl: "public, max-age=31536000, immutable"},
		{Paths: []string{"setup.sh", "*.json"}, CacheControl: "no-cache", ContentType: "text/plain", Overwrite: true},
		{Paths: []string{"**"}, CacheControl: "max-age=60", Overwrite: true},
	}
	tests := []struct {
		name    string
		paths   []string
		prefix  string
		rules   []code.ObjectRule
		want    []delivery.PlannedObject
		wantErr string
	}{
		{name: "rule by rule, then by path", paths: []string{"setup.sh", "index.html", "bundles/b", "a.json", "bundles/a"}, prefix: "site/",
			rules: rules, want: []delivery.PlannedObject{
				{Path: "bundles/a", Key: "site/bundles/a", CacheControl: "public, max-age=31536000, immutable"},
				{Path: "bundles/b", Key: "site/bundles/b", CacheControl: "public, max-age=31536000, immutable"},
				{Path: "a.json", Key: "site/a.json", CacheControl: "no-cache", ContentType: "text/plain", Overwrite: true},
				{Path: "setup.sh", Key: "site/setup.sh", CacheControl: "no-cache", ContentType: "text/plain", Overwrite: true},
				{Path: "index.html", Key: "site/index.html", CacheControl: "max-age=60", ContentType: "text/html; charset=utf-8", Overwrite: true}}},
		{name: "files no rule matches come last, written over", paths: []string{"a.json", "bundles/a"}, rules: rules[:1],
			want: []delivery.PlannedObject{
				{Path: "bundles/a", Key: "bundles/a", CacheControl: "public, max-age=31536000, immutable"},
				{Path: "a.json", Key: "a.json", ContentType: "application/json", Overwrite: true}}},
		{name: "no rules, by path", paths: []string{"b", "a"},
			want: []delivery.PlannedObject{{Path: "a", Key: "a", Overwrite: true}, {Path: "b", Key: "b", Overwrite: true}}},
		{name: "an exclusion leaves a file to a later rule", paths: []string{"a.css", "a.html"},
			rules: []code.ObjectRule{{Paths: []string{"a.*", "!*.css"}, CacheControl: "first"}, {Paths: []string{"**"}, CacheControl: "second"}},
			want: []delivery.PlannedObject{{Path: "a.html", Key: "a.html", CacheControl: "first", ContentType: "text/html; charset=utf-8"},
				{Path: "a.css", Key: "a.css", CacheControl: "second", ContentType: "text/css; charset=utf-8"}}},
		{name: "no files", want: nil},
		{name: "a key too long", paths: []string{strings.Repeat("a", 1000)}, prefix: strings.Repeat("p", 25), wantErr: "is longer than a key may be, 1024 bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := delivery.PlanObjects(tt.paths, tt.prefix, tt.rules)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("PlanObjects() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("PlanObjects() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}
