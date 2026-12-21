package code

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/jobs"
)

// BucketRoot is what a bucket root sets: Artifact, the artifact a job of the file keeps its files in; Prefix, what
// each object's key starts with before the file's path, which may name Variables; and Objects, the rules that say
// how each file is written. It names neither a bucket nor credentials: a branch declares it, and a branch must not
// say where files go or which secret goes there. A delivery publishes the files, it builds nothing
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/bucket-delivery.md).
type BucketRoot struct {
	Artifact *jobs.TakenArtifact `json:"artifact"`
	Prefix   string              `json:"prefix,omitempty"`
	Objects  []ObjectRule        `json:"objects,omitempty"`
}

// ObjectRule is how a bucket root writes the files whose paths in the artifact match Paths (jobs.MatchList): the
// Cache-Control and the Content-Type their objects carry, each empty for none and the type its extension names, and
// Overwrite, whether an object that exists is written again when it differs. A file takes the first rule that
// matches it, and the rules' order is the order their files are written in.
type ObjectRule struct {
	Paths        []string `json:"paths"`
	CacheControl string   `json:"cacheControl,omitempty"`
	ContentType  string   `json:"contentType,omitempty"`
	Overwrite    bool     `json:"overwrite"`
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

// MaxObjectRules is the most rules a bucket root lists.
const MaxObjectRules = 50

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

// bucketRoot reads what a bucket root named name sets in its mapping, node: its source, its prefix and its rules.
func bucketRoot(name string, node *yaml.Node) (*BucketRoot, error) {
	source := valueOf(node, "source")
	if source == nil || isNull(source) {
		return nil, &SettingsError{Line: node.Line, Message: name + " needs a source"}
	}
	r := &BucketRoot{}
	var err error
	if r.Artifact, err = artifactSource(source, "source must be artifact: the name of an artifact a job keeps"); err != nil {
		return nil, err
	}
	if n := valueOf(node, "prefix"); n != nil && !isNull(n) {
		if r.Prefix, err = templated(n, "prefix", nil); err != nil {
			return nil, err
		}
		if strings.HasPrefix(r.Prefix, "/") {
			return nil, &SettingsError{Line: n.Line, Message: "prefix starts an object's key, which starts with no /"}
		}
	}
	objects := valueOf(node, "objects")
	if objects == nil || isNull(objects) {
		return r, nil
	}
	if objects.Kind != yaml.SequenceNode || len(objects.Content) == 0 || len(objects.Content) > MaxObjectRules {
		return nil, &SettingsError{Line: objects.Line, Message: fmt.Sprintf("objects must list one to %d rules", MaxObjectRules)}
	}
	for _, n := range objects.Content {
		rule, err := objectRule(n)
		if err != nil {
			return nil, err
		}
		r.Objects = append(r.Objects, rule)
	}
	return r, nil
}

// objectRule reads one of a bucket root's rules from node: the paths it takes, and how their objects are written.
func objectRule(node *yaml.Node) (ObjectRule, error) {
	rule := ObjectRule{Overwrite: true}
	if err := onlyKeys(node, "a rule of objects", "paths", "cacheControl", "contentType", "overwrite"); err != nil {
		return rule, err
	}
	paths := valueOf(node, "paths")
	if paths == nil || isNull(paths) {
		return rule, &SettingsError{Line: node.Line, Message: "a rule of objects needs paths"}
	}
	var err error
	if rule.Paths, err = patternList(paths, "paths", "paths must be a list of files' paths or patterns such as bundles/**"); err != nil {
		return rule, err
	}
	for _, field := range []struct {
		key  string
		into *string
	}{{"cacheControl", &rule.CacheControl}, {"contentType", &rule.ContentType}} {
		n := valueOf(node, field.key)
		if n == nil || isNull(n) {
			continue
		}
		// A header's value: one line of it.
		if *field.into, err = stringOf(n, field.key+" must be a string"); err != nil {
			return rule, err
		}
		if strings.ContainsAny(*field.into, "\r\n") {
			return rule, &SettingsError{Line: n.Line, Message: field.key + " must be one line"}
		}
	}
	if n := valueOf(node, "overwrite"); n != nil && !isNull(n) {
		if rule.Overwrite, err = flag(n, "overwrite"); err != nil {
			return rule, err
		}
	}
	return rule, nil
}

// environmentBucket reads where the environment named name publishes the file's bucket roots, from its bucket key
// over defaults, into t: nothing in a file that declares none, where it takes no bucket key, and a bucket with its
// credentials in one that does.
func environmentBucket(name string, node *yaml.Node, defaults BucketOptions, declaresBucket bool, t *Target) error {
	bucket := valueOf(node, "bucket")
	set := bucket != nil && !isNull(bucket)
	switch {
	case !declaresBucket && set:
		return &SettingsError{Line: bucket.Line, Message: "roots declares no bucket root, so " + name + " takes no bucket"}
	case !declaresBucket:
		return nil
	}
	o := defaults
	if set {
		var err error
		if o, err = bucketSettings(bucket, defaults); err != nil {
			return err
		}
	}
	if o.URL == "" || o.Credentials == nil {
		return &SettingsError{Line: node.Line, Message: "roots declares a bucket root, so " + name + " needs bucket's url and credentials, its own or options'"}
	}
	t.Bucket = &o
	return nil
}
