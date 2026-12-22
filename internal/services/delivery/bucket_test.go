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
	several := map[string]code.BucketOptions{"web": *bucket, "files": {URL: "gs://example-files", Credentials: credentials}}
	in := func(r code.Root, bucket string) code.Root {
		named := *r.Bucket
		named.Bucket, r.Bucket = bucket, &named
		return r
	}
	at := func(r delivery.BucketRoot, bucket, url string) delivery.BucketRoot {
		r.Bucket, r.URL = bucket, url
		return r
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
			wantErr: `root docs: it publishes under "a/" of gs://example-bucket, where root site publishes too: give one of them a prefix of its own`},
		{name: "a root under another's prefix", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{root("site", ""), root("docs", "docs/")},
			wantErr: `root docs: it publishes under "docs/" of gs://example-bucket, where root site publishes too`},
		{name: "one prefix in two buckets, each root to the one it names", target: code.Target{Name: "prod", Buckets: several},
			roots:       []code.Root{in(root("site", "a/"), "web"), in(root("docs", "a/"), "files")},
			wantBuckets: []delivery.BucketRoot{at(planned("site", "a/"), "web", "gs://example-bucket"), at(planned("docs", "a/"), "files", "gs://example-files")}},
		{name: "one prefix in two names of one bucket", target: code.Target{Name: "prod", Buckets: map[string]code.BucketOptions{"web": *bucket, "site": *bucket}},
			roots:   []code.Root{in(root("site", "a/"), "web"), in(root("docs", "a/"), "site")},
			wantErr: `root docs: it publishes under "a/" of gs://example-bucket, where root site publishes too`},
		{name: "a bucket the environment doesn't name", target: code.Target{Name: "prod", Buckets: several}, roots: []code.Root{in(root("site", ""), "cdn")},
			wantErr: "root site: its bucket key names cdn, which environment prod doesn't name under buckets"},
		{name: "no bucket named among several", target: code.Target{Name: "prod", Buckets: several}, roots: []code.Root{root("site", "")},
			wantErr: "root site: it is a bucket root, and environment prod names several buckets: name one with the root's bucket key"},
		{name: "a bucket named where the environment names one", target: code.Target{Name: "prod", Bucket: bucket}, roots: []code.Root{in(root("site", ""), "web")},
			wantErr: "root site: its bucket key names web, and environment prod names one bucket, not buckets"},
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
// later one's over an earlier one's, and the type its extension names where none sets one.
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

// TestPlanObjectsContentTypes names each file's type by its extension, from Cobranch's own table, whatever the case
// and whatever the machine's tables say, leaves an unknown extension to the store, and gives a compressed archive
// its own type and no Content-Encoding, so it is stored byte for byte.
func TestPlanObjectsContentTypes(t *testing.T) {
	want := map[string]string{
		"index.html": "text/html; charset=utf-8", "a.htm": "text/html; charset=utf-8", "site.css": "text/css; charset=utf-8",
		"app.js": "text/javascript; charset=utf-8", "app.mjs": "text/javascript; charset=utf-8", "data.json": "application/json",
		"logo.svg": "image/svg+xml", "a.png": "image/png", "a.jpg": "image/jpeg", "a.jpeg": "image/jpeg", "a.gif": "image/gif",
		"a.webp": "image/webp", "favicon.ico": "image/x-icon", "font.woff2": "font/woff2", "notes.txt": "text/plain; charset=utf-8",
		"README.md": "text/markdown; charset=utf-8", "feed.xml": "application/xml", "paper.pdf": "application/pdf", "app.wasm": "application/wasm",
		"setup.sh": "text/x-shellscript; charset=utf-8", "bundles/3b7d.tar.gz": "application/gzip", "a.tgz": "application/gzip",
		"LOGO.SVG": "image/svg+xml", "Makefile": "", "a.unknown": "",
	}
	paths := make([]string, 0, len(want))
	for path := range want {
		paths = append(paths, path)
	}
	planned, err := delivery.PlanObjects(paths, "", nil)
	if err != nil || len(planned) != len(want) {
		t.Fatalf("PlanObjects() = %d objects, %v, want %d", len(planned), err, len(want))
	}
	for _, o := range planned {
		if o.Headers != (code.ObjectHeaders{ContentType: want[o.Path]}) {
			t.Errorf("%s carries %+v, want Content-Type %q alone", o.Path, o.Headers, want[o.Path])
		}
	}
}
