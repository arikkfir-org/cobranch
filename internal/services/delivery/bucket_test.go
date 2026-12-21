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
// its pod unpacks it, the environment's bucket and credentials, its prefix expanded, and whether it deletes and its headers as they are.
func TestPlanForBucket(t *testing.T) {
	credentials := &code.BucketCredentials{KeySecretID: &token}
	bucket := &code.BucketOptions{URL: "gs://example-bucket", Credentials: credentials}
	rules := []code.HeaderRule{{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: "immutable"}}}
	root := func(name, prefix string) code.Root {
		return code.Root{Name: name, Bucket: &code.BucketRoot{Artifact: &jobs.TakenArtifact{Name: "dist", Job: "ci/site", Required: true}, Prefix: prefix, DeleteAbsent: true, Headers: rules}}
	}
	planned := func(name, prefix string) delivery.BucketRoot {
		return delivery.BucketRoot{Name: name, URL: "gs://example-bucket", Prefix: prefix, DeleteAbsent: true, Headers: rules, Credentials: credentials,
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

// TestPlanObjects orders a bucket root's files by path, each with the headers of every pattern that matches it, a
// later one's over an earlier one's, and the type its extension names where none sets one. The files' extensions
// are those Go names a type for by itself, whatever the machine's own tables say.
func TestPlanObjects(t *testing.T) {
	rules := []code.HeaderRule{
		{Pattern: "**", Headers: code.ObjectHeaders{CacheControl: "max-age=60", ContentLanguage: "en"}},
		{Pattern: "bundles/**", Headers: code.ObjectHeaders{CacheControl: "public, max-age=31536000, immutable"}},
		{Pattern: "*.json", Headers: code.ObjectHeaders{ContentType: "text/plain", ContentDisposition: "attachment", ContentEncoding: "gzip"}},
	}
	tests := []struct {
		name    string
		paths   []string
		prefix  string
		rules   []code.HeaderRule
		want    []delivery.PlannedObject
		wantErr string
	}{
		{name: "by path, every matching pattern's headers, the later over the earlier", paths: []string{"index.html", "bundles/b", "a.json", "bundles/a"},
			prefix: "site/", rules: rules, want: []delivery.PlannedObject{
				{Path: "a.json", Key: "site/a.json", Headers: code.ObjectHeaders{CacheControl: "max-age=60", ContentLanguage: "en", ContentType: "text/plain",
					ContentDisposition: "attachment", ContentEncoding: "gzip"}},
				{Path: "bundles/a", Key: "site/bundles/a", Headers: code.ObjectHeaders{CacheControl: "public, max-age=31536000, immutable", ContentLanguage: "en"}},
				{Path: "bundles/b", Key: "site/bundles/b", Headers: code.ObjectHeaders{CacheControl: "public, max-age=31536000, immutable", ContentLanguage: "en"}},
				{Path: "index.html", Key: "site/index.html", Headers: code.ObjectHeaders{CacheControl: "max-age=60", ContentLanguage: "en",
					ContentType: "text/html; charset=utf-8"}}}},
		{name: "a file no pattern matches carries its type alone", paths: []string{"a.css", "bundles/a"}, rules: rules[1:2],
			want: []delivery.PlannedObject{{Path: "a.css", Key: "a.css", Headers: code.ObjectHeaders{ContentType: "text/css; charset=utf-8"}},
				{Path: "bundles/a", Key: "bundles/a", Headers: code.ObjectHeaders{CacheControl: "public, max-age=31536000, immutable"}}}},
		{name: "no headers, by path", paths: []string{"b", "a"}, want: []delivery.PlannedObject{{Path: "a", Key: "a"}, {Path: "b", Key: "b"}}},
		{name: "no files", want: []delivery.PlannedObject{}},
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
