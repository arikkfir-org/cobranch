package delivery

import (
	"fmt"
	pathpkg "path"
	"slices"
	"strings"
	"unicode/utf8"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// BucketFilesDir is where a bucket root's pod holds the artifact it takes, in a directory of the artifact's name.
const BucketFilesDir = "/cobranch-bucket"

// maxObjectKey is the longest key an object takes, in bytes, as the stores take it.
const maxObjectKey = 1024

// BucketRoot is a bucket root ready to publish, with every variable expanded: its name, the names of the roots it
// depends on, the artifact its files come from, which its pod unpacks at the artifact's Target, with the run that
// kept it once the root starts, when Source says which, for people; the bucket's name among its environment's,
// empty where the environment names one, and its URL, the Prefix every object's key starts with, whether the objects under it that the artifact lacks are deleted, the headers its objects carry, and
// the credentials that sign in to the bucket.
type BucketRoot struct {
	Name         string                  `json:"name"`
	DependsOn    []string                `json:"dependsOn,omitempty"`
	Source       string                  `json:"source"`
	Artifact     *jobs.TakenArtifact     `json:"artifact"`
	Bucket       string                  `json:"bucket,omitempty"`
	URL          string                  `json:"url"`
	Prefix       string                  `json:"prefix,omitempty"`
	DeleteAbsent bool                    `json:"deleteAbsent"`
	Headers      []code.HeaderRule       `json:"headers,omitempty"`
	Credentials  *code.BucketCredentials `json:"credentials"`
}

// BucketAction is what a delivery's pod does with its bucket root.
type BucketAction string

// What a pod does with its bucket root: a delivery of a commit writes each file whose object is missing or differs
// and deletes the objects the artifact lacks, where the root says so, and one in dry mode only looks at which are.
const (
	BucketPublish BucketAction = "publish"
	BucketLook    BucketAction = "look"
)

// BucketRun is what a delivery's pod does with one bucket root, as the controller hands it over: what to do, the
// artifact it downloads from RunsURL, the repository's runs in the REST API, and unpacks at the artifact's Target,
// the bucket, by its name where the environment names several and by its URL, and the prefix its files go to, whether it deletes what the artifact lacks, the headers its objects
// carry, and how it signs in, the secret read.
type BucketRun struct {
	Action       BucketAction       `json:"action"`
	Name         string             `json:"name"`
	Source       string             `json:"source"`
	Artifact     jobs.TakenArtifact `json:"artifact"`
	RunsURL      string             `json:"runsURL"`
	Bucket       string             `json:"bucket,omitempty"`
	URL          string             `json:"url"`
	Prefix       string             `json:"prefix,omitempty"`
	DeleteAbsent bool               `json:"deleteAbsent"`
	Headers      []code.HeaderRule  `json:"headers,omitempty"`
	Credentials  BucketLogin        `json:"credentials"`
}

// BucketLogin signs in to a bucket: Key, a service account's key, as its secret holds it, or IDToken in its place,
// which says how the pod gets an access token.
type BucketLogin struct {
	Key     string                `json:"key,omitempty"`
	IDToken *code.RegistryIDToken `json:"idToken,omitempty"`
}

// bucketOf is the bucket of target that a root naming name publishes to: the one target names, for a root that
// names none, or the one of that name among those it names.
func bucketOf(target code.Target, name string) (code.BucketOptions, error) {
	switch o, named := target.Buckets[name]; {
	case named:
		return o, nil
	case len(target.Buckets) > 0 && name == "":
		return o, fmt.Errorf("it is a bucket root, and environment %s names several buckets: name one with the root's bucket key", target.Name)
	case len(target.Buckets) > 0:
		return o, fmt.Errorf("its bucket key names %s, which environment %s doesn't name under buckets", name, target.Name)
	case target.Bucket == nil:
		return o, fmt.Errorf("it is a bucket root, and environment %s names no bucket to publish it to: name one there, or the root's environments", target.Name)
	case name != "":
		return o, fmt.Errorf("its bucket key names %s, and environment %s names one bucket, not buckets", name, target.Name)
	}
	return *target.Bucket, nil
}

// addBucket adds bucket root r to what p publishes for target, refusing one whose environment names no bucket for
// it, or whose prefix, its variables expanded, holds that of another of p's roots in the same bucket or is held by it.
func (p *Plan) addBucket(r code.Root, target code.Target, vars map[string]string) error {
	bucket, err := bucketOf(target, r.Bucket.Bucket)
	if err != nil {
		return err
	}
	prefix, err := code.Expand(r.Bucket.Prefix, vars)
	switch {
	case err != nil:
		return fmt.Errorf("prefix: %w", err)
	case strings.HasPrefix(prefix, "/") || len(prefix) > maxObjectKey/2 || !utf8.ValidString(prefix) || strings.ContainsAny(prefix, "\r\n"):
		return fmt.Errorf("prefix %q starts no object's key: one line of %d bytes at most, with no / first", prefix, maxObjectKey/2)
	}
	for _, other := range p.Buckets {
		if other.URL == bucket.URL && (strings.HasPrefix(prefix, other.Prefix) || strings.HasPrefix(other.Prefix, prefix)) {
			return fmt.Errorf("it publishes under %q of %s, where root %s publishes too: give one of them a prefix of its own", prefix, bucket.URL, other.Name)
		}
	}
	artifact := *r.Bucket.Artifact
	artifact.Target = BucketFilesDir + "/" + artifact.Name
	p.Buckets = append(p.Buckets, BucketRoot{Name: r.Name, DependsOn: r.DependsOn, Artifact: &artifact, Bucket: r.Bucket.Bucket, URL: bucket.URL, Prefix: prefix,
		DeleteAbsent: r.Bucket.DeleteAbsent, Headers: r.Bucket.Headers, Credentials: bucket.Credentials})
	return nil
}

// PlannedObject is one file of a bucket root's artifact as its pod writes it: the file's path in the artifact, with
// slashes, the object's key, and the headers it carries. Its Content-Type is empty for a file whose type neither a
// rule nor its extension names: the store then reads it from the content.
type PlannedObject struct {
	Path    string
	Key     string
	Headers code.ObjectHeaders
}

// contentTypes are the types Cobranch names for a file by its extension, lower-cased: a table of its own, since
// Go's reads the image's system files and so answers by image, and a store that reads the type from the content
// calls an SVG XML and Markdown plain text. A compressed archive is its own type, with no Content-Encoding, so it is
// stored and served byte for byte.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".json": "application/json",
	".map": "application/json", ".webmanifest": "application/manifest+json", ".xml": "application/xml",
	".txt": "text/plain; charset=utf-8", ".md": "text/markdown; charset=utf-8", ".sh": "text/x-shellscript; charset=utf-8",
	".yaml": "application/yaml", ".yml": "application/yaml", ".csv": "text/csv; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".pdf": "application/pdf", ".wasm": "application/wasm",
	".gz": "application/gzip", ".tgz": "application/gzip", ".tar": "application/x-tar", ".zip": "application/zip",
}

// PlanObjects says how a bucket root writes the files at paths, in the order it writes them, by path: each with
// the headers of every rule that matches it, a later rule's over an earlier one's, and the Content-Type its
// extension names in contentTypes where none sets one. A key longer than a store takes refuses the lot.
func PlanObjects(paths []string, prefix string, rules []code.HeaderRule) ([]PlannedObject, error) {
	planned := make([]PlannedObject, 0, len(paths))
	for _, path := range slices.Sorted(slices.Values(paths)) {
		o := PlannedObject{Path: path, Key: prefix + path, Headers: code.ObjectHeaders{ContentType: contentTypes[strings.ToLower(pathpkg.Ext(path))]}}
		if len(o.Key) > maxObjectKey {
			return nil, fmt.Errorf("%s's key, %s, is longer than a key may be, %d bytes", path, o.Key, maxObjectKey)
		}
		for _, rule := range rules {
			if jobs.MatchList([]string{rule.Pattern}, path) {
				o.Headers = o.Headers.Over(rule.Headers)
			}
		}
		planned = append(planned, o)
	}
	return planned, nil
}
