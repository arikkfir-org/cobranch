package code

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/jobs"
)

// BucketRoot is what a bucket root sets: Artifact, the artifact a job of the file keeps its files in; Prefix, what
// each object's key starts with before the file's path, which may name Variables; DeleteAbsent, whether the objects
// under Prefix that the artifact holds no file for are deleted; Headers, the headers its objects carry, by their
// files' paths; and Bucket, which of its environment's buckets it publishes to, by name, empty for an environment
// that names one alone. It holds neither a bucket's URL nor credentials: a branch declares it, and a branch must not
// say where files go or which secret goes there. A delivery syncs the files, it builds nothing
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.md).
type BucketRoot struct {
	Artifact     *jobs.TakenArtifact `json:"artifact"`
	Bucket       string              `json:"bucket,omitempty"`
	Prefix       string              `json:"prefix,omitempty"`
	DeleteAbsent bool                `json:"deleteAbsent"`
	Headers      []HeaderRule        `json:"headers,omitempty"`
}

// HeaderRule gives Headers to the objects of the files whose paths in the artifact match Pattern (jobs.MatchList).
// A file takes every rule that matches it, in the file's order: a later rule's header replaces an earlier one's.
type HeaderRule struct {
	Pattern string        `json:"pattern"`
	Headers ObjectHeaders `json:"headers"`
}

// ObjectHeaders are the headers an object carries, those a store takes through Go Cloud; each empty for none.
type ObjectHeaders struct {
	CacheControl       string `json:"cacheControl,omitempty"`
	ContentType        string `json:"contentType,omitempty"`
	ContentDisposition string `json:"contentDisposition,omitempty"`
	ContentEncoding    string `json:"contentEncoding,omitempty"`
	ContentLanguage    string `json:"contentLanguage,omitempty"`
}

// Over is h with each header that over sets in its place.
func (h ObjectHeaders) Over(over ObjectHeaders) ObjectHeaders {
	for _, field := range []struct{ from, into *string }{{&over.CacheControl, &h.CacheControl}, {&over.ContentType, &h.ContentType},
		{&over.ContentDisposition, &h.ContentDisposition}, {&over.ContentEncoding, &h.ContentEncoding}, {&over.ContentLanguage, &h.ContentLanguage}} {
		if *field.from != "" {
			*field.into = *field.from
		}
	}
	return h
}

// BucketOptions are where an environment publishes its bucket roots: URL, the bucket's, as Go Cloud names one, and
// the Credentials that sign in to it, and DriftInterval, how often the objects its environments published are
// looked at again; zero leaves it to the installation. They count at the default branch's tip only, as the target that holds them
// does, so a branch can neither publish to another environment's bucket nor send its credentials elsewhere.
type BucketOptions struct {
	URL           string             `json:"url"`
	Credentials   *BucketCredentials `json:"credentials,omitempty"`
	DriftInterval time.Duration      `json:"driftInterval,omitempty"`
}

// BucketCredentials sign in to a bucket: KeySecretID, the secret that holds a service account's key, which the
// environment's principal must be able to read, or in its place IDToken, which says how the root's pod gets an
// access token without Cobranch storing a key.
type BucketCredentials struct {
	KeySecretID *uuid.UUID       `json:"keySecretID,omitempty"`
	IDToken     *RegistryIDToken `json:"idToken,omitempty"`
}

// MaxHeaderRules is the most patterns a bucket root's headers name.
const MaxHeaderRules = 50

// bucketSchemes are the stores a bucket root publishes to, by their URL's scheme.
var bucketSchemes = []string{"gs"}

// bucketSettings reads the bucket's URL, its credentials and the drift interval node, a bucket key's mapping, sets, over defaults.
func bucketSettings(node *yaml.Node, defaults BucketOptions) (BucketOptions, error) {
	o := defaults
	if err := onlyKeys(node, "bucket", "url", "credentials", "driftInterval"); err != nil {
		return o, err
	}
	if n := valueOf(node, "driftInterval"); n != nil && !isNull(n) {
		var err error
		if o.DriftInterval, err = driftInterval(n); err != nil {
			return o, err
		}
	}
	if n := valueOf(node, "url"); n != nil && !isNull(n) {
		message := "url must be a bucket's, such as gs://example-bucket: Google Cloud Storage is the one store a bucket root publishes to"
		raw, err := stringOf(n, message)
		if err != nil {
			return o, err
		}
		u, err := url.Parse(raw)
		if err != nil || !slices.Contains(bucketSchemes, u.Scheme) || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
			return o, &SettingsError{Line: n.Line, Message: message}
		}
		o.URL = raw
	}
	if n := valueOf(node, "credentials"); n != nil && !isNull(n) {
		credentials, err := bucketCredentials(n)
		if err != nil {
			return o, err
		}
		o.Credentials = credentials
	}
	return o, nil
}

// bucketCredentials reads a bucket's credentials from node: key, {secret: <ID>}, or idToken in its place.
func bucketCredentials(node *yaml.Node) (*BucketCredentials, error) {
	if err := onlyKeys(node, "credentials", "key", "idToken"); err != nil {
		return nil, err
	}
	key, idToken := valueOf(node, "key"), valueOf(node, "idToken")
	hasKey, hasIDToken := key != nil && !isNull(key), idToken != nil && !isNull(idToken)
	c := &BucketCredentials{}
	var err error
	switch {
	case hasKey == hasIDToken:
		return nil, &SettingsError{Line: node.Line, Message: "credentials needs a key or an idToken, and not both"}
	case hasIDToken:
		c.IDToken, err = registryIDToken("credentials", idToken)
		return c, err
	}
	// A key is a secret alone: a file is no place for one.
	value, err := registryValue("credentials's key", key)
	if err != nil {
		return nil, err
	}
	if value.SecretID == nil {
		return nil, &SettingsError{Line: key.Line, Message: "credentials's key must be {secret: <a secret's ID>}"}
	}
	c.KeySecretID = value.SecretID
	return c, nil
}

// bucketRoot reads what a bucket root named name sets in its mapping, node: its source, its bucket, its prefix,
// whether it deletes what its artifact lacks and its headers. One that deletes says under which prefix, since without one the
// whole bucket is its own.
func bucketRoot(name string, node *yaml.Node) (*BucketRoot, error) {
	source := valueOf(node, "source")
	if source == nil || isNull(source) {
		return nil, &SettingsError{Line: node.Line, Message: name + " needs a source"}
	}
	r := &BucketRoot{DeleteAbsent: true}
	var err error
	if r.Artifact, err = artifactSource(source, "source must be artifact: the name of an artifact a job keeps"); err != nil {
		return nil, err
	}
	if n := valueOf(node, "deleteAbsent"); n != nil && !isNull(n) {
		if r.DeleteAbsent, err = flag(n, "deleteAbsent"); err != nil {
			return nil, err
		}
	}
	if r.Bucket, err = bucketName(valueOf(node, "bucket")); err != nil {
		return nil, err
	}
	prefix := valueOf(node, "prefix")
	switch {
	case (prefix == nil || isNull(prefix)) && r.DeleteAbsent:
		return nil, &SettingsError{Line: node.Line, Message: name + ` deletes the objects under its prefix that its artifact lacks: write its prefix, "" for the whole bucket, or deleteAbsent: false`}
	case prefix != nil && prefix.Kind == yaml.ScalarNode && prefix.Tag == "!!str" && prefix.Value == "":
		// The whole bucket, written so.
	case prefix != nil && !isNull(prefix):
		if r.Prefix, err = templated(prefix, "prefix", nil); err != nil {
			return nil, err
		}
		if strings.HasPrefix(r.Prefix, "/") {
			return nil, &SettingsError{Line: prefix.Line, Message: "prefix starts an object's key, which starts with no /"}
		}
	}
	r.Headers, err = headerRules(valueOf(node, "headers"))
	return r, err
}

// bucketName reads which of its environment's buckets a bucket root names, from its bucket key, node; none without it.
func bucketName(node *yaml.Node) (string, error) {
	if node == nil || isNull(node) {
		return "", nil
	}
	message := "bucket must be the name of one of the environment's buckets"
	name, err := stringOf(node, message)
	if err == nil && !rootName.MatchString(name) {
		err = &SettingsError{Line: node.Line, Message: message}
	}
	return name, err
}

// headerNames are the headers a bucket root sets, as its file writes them, each with its field of into.
func headerNames(into *ObjectHeaders) map[string]*string {
	return map[string]*string{"Cache-Control": &into.CacheControl, "Content-Type": &into.ContentType, "Content-Disposition": &into.ContentDisposition,
		"Content-Encoding": &into.ContentEncoding, "Content-Language": &into.ContentLanguage}
}

// headerRules reads a bucket root's headers from node, a mapping of files' patterns to their headers, in the
// file's order; none without it.
func headerRules(node *yaml.Node) ([]HeaderRule, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 || len(node.Content)/2 > MaxHeaderRules {
		return nil, &SettingsError{Line: node.Line, Message: fmt.Sprintf("headers must map one to %d patterns of files' paths, such as bundles/**, to their headers", MaxHeaderRules)}
	}
	var rules []HeaderRule
	for i := 0; i+1 < len(node.Content); i += 2 {
		rule, err := headerRule(node.Content[i], node.Content[i+1])
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// headerRule reads one entry of a bucket root's headers: key, a pattern of files' paths, and value, its headers.
func headerRule(key, value *yaml.Node) (HeaderRule, error) {
	if key.Kind != yaml.ScalarNode || key.Value == "" || strings.HasPrefix(key.Value, "!") || strings.HasPrefix(key.Tag, "!") && !strings.HasPrefix(key.Tag, "!!") {
		return HeaderRule{}, &SettingsError{Line: key.Line, Message: "headers is keyed by a pattern of files' paths, such as bundles/**, which excludes none"}
	}
	rule := HeaderRule{Pattern: key.Value}
	names := headerNames(&rule.Headers)
	if value.Kind != yaml.MappingNode || len(value.Content) == 0 {
		return rule, &SettingsError{Line: value.Line, Message: key.Value + " must map headers, such as Cache-Control, to their values"}
	}
	if err := onlyKeys(value, key.Value, slices.Sorted(maps.Keys(names))...); err != nil {
		return rule, err
	}
	for name, into := range names {
		n := valueOf(value, name)
		if n == nil || isNull(n) {
			continue
		}
		// A header's value: one line of it.
		text, err := stringOf(n, name+" must be a string")
		if err != nil {
			return rule, err
		}
		if text == "" || strings.ContainsAny(text, "\r\n") {
			return rule, &SettingsError{Line: n.Line, Message: name + " must be one line"}
		}
		*into = text
	}
	return rule, nil
}

// distinctPrefixes refuses two bucket roots of roots that name one bucket and whose prefixes, as written, hold each
// other: each root's objects are its own, to write and to delete. Two names of one URL are caught as a delivery is
// planned. node is the file's delivery key.
func distinctPrefixes(node *yaml.Node, roots []Root) error {
	var seen []Root
	for _, r := range roots {
		if r.Bucket == nil {
			continue
		}
		for _, other := range seen {
			if r.Bucket.Bucket != other.Bucket.Bucket {
				continue
			}
			if strings.HasPrefix(r.Bucket.Prefix, other.Bucket.Prefix) || strings.HasPrefix(other.Bucket.Prefix, r.Bucket.Prefix) {
				return &SettingsError{Line: valueOf(node, "roots").Line, Message: fmt.Sprintf("bucket roots %s and %s publish under one prefix: give each a prefix that holds none of the other's objects",
					other.Name, r.Name)}
			}
		}
		seen = append(seen, r)
	}
	return nil
}

// environmentBucket reads where the environment named name publishes roots, the bucket roots it delivers, into t:
// from its bucket key, one bucket for them all, or from buckets, several by name, of which each root names one. Each
// is read over defaults. It takes neither key where it delivers no bucket root, and not both.
func environmentBucket(name string, node *yaml.Node, defaults BucketOptions, roots []Root, t *Target) error {
	bucket, buckets := valueOf(node, "bucket"), valueOf(node, "buckets")
	one, several := bucket != nil && !isNull(bucket), buckets != nil && !isNull(buckets)
	roots = slices.DeleteFunc(slices.Clone(roots), func(r Root) bool { return r.Bucket == nil })
	switch {
	case one && several:
		return &SettingsError{Line: buckets.Line, Message: name + " names bucket and buckets: name its buckets under buckets alone"}
	case len(roots) == 0 && (one || several):
		return &SettingsError{Line: cmp.Or(bucket, buckets).Line, Message: "roots declares no bucket root for " + name + ", so it takes no bucket"}
	case len(roots) == 0:
		return nil
	case several:
		return environmentBuckets(name, buckets, defaults, roots, t)
	}
	o := defaults
	if one {
		var err error
		if o, err = bucketSettings(bucket, defaults); err != nil {
			return err
		}
	}
	if o.URL == "" || o.Credentials == nil {
		return &SettingsError{Line: node.Line, Message: "roots declares a bucket root for " + name + ", so it needs bucket's url and credentials, its own or options', or the root names its environments"}
	}
	if i := slices.IndexFunc(roots, func(r Root) bool { return r.Bucket.Bucket != "" }); i >= 0 {
		return &SettingsError{Line: node.Line, Message: fmt.Sprintf("root %s names bucket %s, and %s names one bucket: name its buckets under buckets", roots[i].Name, roots[i].Bucket.Bucket, name)}
	}
	t.Bucket = &o
	return nil
}

// environmentBuckets reads the buckets the environment named name names under buckets, node, each over defaults,
// into t, and refuses buckets whose drift intervals differ and a root of roots that names none of them.
func environmentBuckets(name string, node *yaml.Node, defaults BucketOptions, roots []Root, t *Target) error {
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		return &SettingsError{Line: node.Line, Message: "buckets must map buckets' names to their url and credentials"}
	}
	if err := uniqueKeys(node, "buckets"); err != nil {
		return err
	}
	t.Buckets = map[string]BucketOptions{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !rootName.MatchString(key.Value) {
			return &SettingsError{Line: key.Line, Message: "a bucket's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"}
		}
		o, err := bucketSettings(value, defaults)
		if err != nil {
			return err
		}
		if o.URL == "" || o.Credentials == nil {
			return &SettingsError{Line: value.Line, Message: "bucket " + key.Value + " needs a url and credentials, its own or options'"}
		}
		// One look syncs every bucket of the environment, so they share one interval.
		if len(t.Buckets) > 0 && o.DriftInterval != t.BucketsDriftInterval() {
			return &SettingsError{Line: value.Line, Message: name + "'s buckets are looked at together: give them one driftInterval, or set options.bucket's alone"}
		}
		t.Buckets[key.Value] = o
	}
	return namedBuckets(name, node, roots, t.Buckets)
}

// namedBuckets refuses a root of roots that names none of buckets, those the environment named name names at node.
func namedBuckets(name string, node *yaml.Node, roots []Root, buckets map[string]BucketOptions) error {
	for _, r := range roots {
		if _, ok := buckets[r.Bucket.Bucket]; !ok {
			return &SettingsError{Line: node.Line, Message: fmt.Sprintf("root %s must name one of %s's buckets with its bucket key: %s", r.Name, name, strings.Join(slices.Sorted(maps.Keys(buckets)), ", "))}
		}
	}
	return nil
}

// BucketsDriftInterval is how often t's environments look at the objects they published: its bucket's interval, or
// the one its buckets share; zero leaves it to the installation.
func (t Target) BucketsDriftInterval() time.Duration {
	if t.Bucket != nil {
		return t.Bucket.DriftInterval
	}
	for _, o := range t.Buckets {
		return o.DriftInterval
	}
	return 0
}
