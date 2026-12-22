package code

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// The shortest and the longest an environment's driftInterval may be: comparing an environment with its cluster reads
// every object it holds, and one never compared never shows its drift.
const (
	MinDriftInterval = time.Minute
	MaxDriftInterval = 24 * time.Hour
)

// rootKinds are the kinds roots are declared by, in the order their roots are read.
var rootKinds = []string{"terraform", "image", "bucket", "kustomize", "manifests", "helm"}

// rootName is a root's name, as an environment's too: 1 to 40 lowercase letters, digits and '-', starting with a
// letter.
var rootName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// environmentsShape reports whether the delivery key's value, node, declares environments (options, environments, or
// roots by kind and name) rather than targets and a list of roots. One that does both is refused: a file has one
// shape.
func environmentsShape(node *yaml.Node) (bool, error) {
	roots, targets := valueOf(node, "roots"), valueOf(node, "targets")
	byName := roots != nil && roots.Kind == yaml.MappingNode
	listed := roots != nil && roots.Kind == yaml.SequenceNode
	for _, key := range []string{"options", "environments"} {
		n := valueOf(node, key)
		switch {
		case n == nil:
			continue
		case targets != nil:
			return false, &SettingsError{Line: n.Line, Message: "delivery declares environments or targets, not both"}
		case listed:
			return false, &SettingsError{Line: roots.Line, Message: "with environments, roots map each kind (" + strings.Join(rootKinds, ", ") + ") to its roots by name"}
		}
		return true, nil
	}
	if byName && targets != nil {
		return false, &SettingsError{Line: targets.Line, Message: "delivery declares environments or targets, not both"}
	}
	return byName, nil
}

// kubernetesOptions are what delivery.options.kubernetes sets for every environment, and an environment's own
// kubernetes key for itself.
type kubernetesOptions struct {
	clusterSecretID *uuid.UUID
	driftInterval   time.Duration
}

// options are what delivery.options sets for every environment, by kind, and an environment's own kubernetes,
// terraform, image and bucket keys for itself.
type options struct {
	kubernetes kubernetesOptions
	terraform  TerraformOptions
	image      ImageOptions
	bucket     BucketOptions
}

// parseEnvironmentsShape reads a delivery key that declares environments: options per kind, roots by kind and name,
// and the environments, each a Target that delivers every root.
func parseEnvironmentsShape(node *yaml.Node) (DeliverySettings, error) {
	var d DeliverySettings
	defaults, err := parseOptions(valueOf(node, "options"))
	if err != nil {
		return d, err
	}
	if n := valueOf(node, "roots"); n != nil && !isNull(n) {
		if d.Roots, err = parseNamedRoots(n); err != nil {
			return d, err
		}
	}
	n := valueOf(node, "environments")
	if err := checkRootEnvironments(valueOf(node, "roots"), n, d.Roots); err != nil {
		return d, err
	}
	if n != nil && !isNull(n) {
		if d.Targets, err = parseEnvironments(n, defaults, d.Roots); err != nil {
			return d, err
		}
	}
	return d, nil
}

// checkRootEnvironments checks that each environment one of roots, which node declares, names is one environments
// declares, none when it is nil: a misspelt name would otherwise deliver the root nowhere, silently.
func checkRootEnvironments(node, environments *yaml.Node, roots []Root) error {
	for _, r := range roots {
		for _, name := range r.Targets {
			if environments == nil || valueOf(environments, name) == nil {
				return &SettingsError{Line: node.Line, Message: fmt.Sprintf("%s names environment %q, which environments doesn't declare", r.Name, name)}
			}
		}
	}
	return nil
}

// parseOptions reads delivery.options, node: each kind's settings for every environment. None without it.
func parseOptions(node *yaml.Node) (options, error) {
	var o options
	if node == nil || isNull(node) {
		return o, nil
	}
	if err := onlyKeys(node, "options", "kubernetes", "terraform", "image", "bucket"); err != nil {
		return o, err
	}
	var err error
	if n := valueOf(node, "kubernetes"); n != nil && !isNull(n) {
		if err := onlyKeys(n, "kubernetes", "clusterSecretID", "driftInterval"); err != nil {
			return o, err
		}
		if o.kubernetes, err = kubernetesSettings(n, o.kubernetes); err != nil {
			return o, err
		}
	}
	if n := valueOf(node, "terraform"); n != nil && !isNull(n) {
		if o.terraform, err = terraformSettings(n, o.terraform); err != nil {
			return o, err
		}
	}
	return o, publishingOptions(node, &o)
}

// publishingOptions reads into o what options, node, sets for the roots that publish: image's and bucket's.
func publishingOptions(node *yaml.Node, o *options) error {
	var err error
	if n := valueOf(node, "image"); n != nil && !isNull(n) {
		if o.image, err = imageSettings(n, o.image); err != nil {
			return err
		}
	}
	if n := valueOf(node, "bucket"); n != nil && !isNull(n) {
		if o.bucket, err = bucketSettings(n, o.bucket); err != nil {
			return err
		}
	}
	return nil
}

// kubernetesSettings reads the cluster and the drift interval node, a kubernetes key's mapping, sets, over defaults.
func kubernetesSettings(node *yaml.Node, defaults kubernetesOptions) (kubernetesOptions, error) {
	o := defaults
	id, err := clusterSecretID(valueOf(node, "clusterSecretID"))
	if err != nil {
		return o, err
	}
	if id != nil {
		o.clusterSecretID = id
	}
	if n := valueOf(node, "driftInterval"); n != nil && !isNull(n) {
		if o.driftInterval, err = driftInterval(n); err != nil {
			return o, err
		}
	}
	return o, nil
}

// driftInterval reads how often an environment is compared with its cluster: a duration such as 10m or 1h, between
// MinDriftInterval and MaxDriftInterval.
func driftInterval(node *yaml.Node) (time.Duration, error) {
	const message = "driftInterval must be a duration such as 10m or 1h, from 1m to 24h"
	s, err := stringOf(node, message)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < MinDriftInterval || d > MaxDriftInterval {
		return 0, &SettingsError{Line: node.Line, Message: message}
	}
	return d, nil
}

// parseNamedRoots reads delivery.roots as environments list them: a mapping of each kind to its roots by name, every
// name once whatever its kind. The roots come by kind, in rootKinds' order, and then in the file's.
func parseNamedRoots(node *yaml.Node) ([]Root, error) {
	if err := onlyKeys(node, "roots", rootKinds...); err != nil {
		return nil, err
	}
	var roots []Root
	for _, kind := range rootKinds {
		byName := valueOf(node, kind)
		if byName == nil || isNull(byName) {
			continue
		}
		if byName.Kind != yaml.MappingNode {
			return nil, &SettingsError{Line: byName.Line, Message: kind + " must map roots' names to their settings"}
		}
		for i := 0; i+1 < len(byName.Content); i += 2 {
			key, value := byName.Content[i], byName.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !rootName.MatchString(key.Value) {
				return nil, &SettingsError{Line: key.Line, Message: "a root's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"}
			}
			if slices.ContainsFunc(roots, func(r Root) bool { return r.Name == key.Value }) {
				return nil, &SettingsError{Line: key.Line, Message: fmt.Sprintf("roots names %q twice: a name is one root's, whatever its kind", key.Value)}
			}
			r, err := parseNamedRoot(kind, key.Value, value)
			if err != nil {
				return nil, err
			}
			roots = append(roots, r)
		}
	}
	return roots, checkDependencies(node, roots)
}

// dependsOn reads a root's dependsOn, node: the names of the roots a delivery ends before it starts this one, named
// name. None without it.
func dependsOn(name string, node *yaml.Node) ([]string, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	names, err := distinctList(node, "dependsOn", "dependsOn must list one or more roots' names", rootName.MatchString)
	if err != nil {
		return nil, err
	}
	if slices.Contains(names, name) {
		return nil, &SettingsError{Line: node.Line, Message: name + " depends on itself"}
	}
	return names, nil
}

// checkDependencies checks what roots, which node declares, depend on: each a root the file declares, and none, by
// way of the others, on itself, since a delivery could start none of a circle.
func checkDependencies(node *yaml.Node, roots []Root) error {
	byName := make(map[string]Root, len(roots))
	for _, r := range roots {
		byName[r.Name] = r
	}
	for _, r := range roots {
		for _, name := range r.DependsOn {
			if _, declared := byName[name]; !declared {
				return &SettingsError{Line: node.Line, Message: fmt.Sprintf("%s depends on root %q, which roots doesn't declare", r.Name, name)}
			}
		}
	}
	// ended holds the roots whose dependencies are known to end, and path those the walk is in the middle of.
	ended, path := map[string]bool{}, []string{}
	var walk func(name string) error
	walk = func(name string) error {
		if at := slices.Index(path, name); at >= 0 {
			return &SettingsError{Line: node.Line, Message: "roots depend on each other in a circle: " + strings.Join(append(path[at:], name), ", then ")}
		}
		if ended[name] {
			return nil
		}
		path = append(path, name)
		for _, dependency := range byName[name].DependsOn {
			if err := walk(dependency); err != nil {
				return err
			}
		}
		path, ended[name] = path[:len(path)-1], true
		return nil
	}
	for _, r := range roots {
		if err := walk(r.Name); err != nil {
			return err
		}
	}
	return nil
}

// rootKeys are the keys a root of kind takes, and what a root named name lacks when it sets none of them.
func rootKeys(kind, name string) (keys []string, needs string) {
	every := []string{"dependsOn", "environments"}
	switch kind {
	case "helm":
		return append(every, "path", "substitute", "adopt", "chart", "repository", "version", "release", "namespace", "createNamespace",
			"valuesFiles", "values", "timeout"), name + " needs a path, or a chart"
	case "terraform":
		return append(every, "path", "env", "vars"), name + " needs a path"
	case "image":
		return append(every, "source", "repository", "tags"), name + " needs a source, a repository and tags"
	case "bucket":
		return append(every, "source", "bucket", "prefix", "deleteAbsent", "headers"), name + " needs a source"
	}
	return append(every, "path", "substitute", "adopt"), name + " needs a path"
}

// parseNamedRoot reads one root of kind, named name: its path, or for a chart that isn't the commit's its chart,
// the roots it depends on, whether its files take variables and, for a chart, its release, namespace, values files,
// values and timeout.
func parseNamedRoot(kind, name string, node *yaml.Node) (Root, error) {
	r := Root{Name: name}
	keys, needs := rootKeys(kind, name)
	if isNull(node) {
		return r, &SettingsError{Line: node.Line, Message: needs}
	}
	if err := onlyKeys(node, name, keys...); err != nil {
		return r, err
	}
	var err error
	if kind == "helm" {
		r.Helm = &HelmRoot{}
		if err := chartSource(name, node, r.Helm); err != nil {
			return r, err
		}
	}
	if path := valueOf(node, "path"); path != nil && !isNull(path) {
		if r.Path, err = templated(path, "path", nil); err != nil {
			return r, err
		}
	} else if kind != "image" && kind != "bucket" && (r.Helm == nil || r.Helm.Chart == "") {
		return r, &SettingsError{Line: node.Line, Message: needs}
	}
	if r.DependsOn, err = dependsOn(name, valueOf(node, "dependsOn")); err != nil {
		return r, err
	}
	if n := valueOf(node, "environments"); n != nil {
		if r.Targets, err = distinctList(n, "environments", "environments must list one or more environments' names", targetName.MatchString); err != nil {
			return r, err
		}
	}
	switch kind {
	case "terraform":
		r.Terraform, err = terraformRoot(node)
		return r, err
	case "image":
		r.Image, err = imageRoot(name, node)
		return r, err
	case "bucket":
		r.Bucket, err = bucketRoot(name, node)
		return r, err
	case "kustomize":
		r.Kustomize = &KustomizeRoot{}
	case "helm":
		if err := helmSettings(node, r.Helm); err != nil {
			return r, err
		}
	}
	if r.Substitute, err = flag(valueOf(node, "substitute"), "substitute"); err != nil {
		return r, err
	}
	r.Adopt, err = flag(valueOf(node, "adopt"), "adopt")
	return r, err
}

// parseEnvironments reads delivery.environments: a mapping of each environment's name to its settings, in the file's
// order, each a Target whose cluster and drift interval are defaults' unless it sets its own, and which delivers
// every one of roots.
func parseEnvironments(node *yaml.Node, defaults options, roots []Root) ([]Target, error) {
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "environments must map environments' names to their settings"}
	}
	if err := uniqueKeys(node, "environments"); err != nil {
		return nil, err
	}
	targets := make([]Target, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !targetName.MatchString(key.Value) {
			return nil, &SettingsError{Line: key.Line, Message: "an environment's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"}
		}
		t, err := parseEnvironment(key.Value, value, defaults, roots)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// parseEnvironment reads one environment's settings: its branches, under kubernetes where it delivers the Kubernetes
// roots among roots, under terraform how it runs the Terraform ones, and under image and bucket where it publishes the image
// and the bucket ones. It delivers every root that doesn't name other environments, so it lists none, and needs those
// settings only for the roots it delivers; all but kubernetes, which it keeps while the file declares a Kubernetes
// root at all, so that one held away from it is pruned where it was delivered.
func parseEnvironment(name string, node *yaml.Node, defaults options, every []Root) (Target, error) {
	t := Target{Name: name, EveryRoot: true}
	roots := slices.DeleteFunc(slices.Clone(every), func(r Root) bool { return !r.DeliveredTo(name) })
	if isNull(node) {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches"}
	}
	if listed := valueOf(node, "roots"); listed != nil {
		return t, &SettingsError{Line: listed.Line, Message: name + " lists roots, and an environment delivers every root: order them with their dependsOn"}
	}
	// The key that named one bucket for every root, before buckets: say what took its place.
	if key := keyOf(node, "bucket"); key != nil {
		return t, &SettingsError{Line: key.Line, Message: name + " names a bucket under bucket, which is read no more: name it under buckets, and have each bucket root name it with its bucket key"}
	}
	if err := onlyKeys(node, name, "branches", "dryRun", "kubernetes", "terraform", "image", "buckets"); err != nil {
		return t, err
	}
	if dry := valueOf(node, "dryRun"); dry != nil {
		if dry.Kind != yaml.ScalarNode || dry.Tag != "!!bool" {
			return t, &SettingsError{Line: dry.Line, Message: name + "'s dryRun must be true or false"}
		}
		if err := dry.Decode(&t.DryRun); err != nil {
			return t, &SettingsError{Line: dry.Line, Message: name + "'s dryRun must be true or false"}
		}
	}
	branches := valueOf(node, "branches")
	if branches == nil {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches"}
	}
	var err error
	if t.Branches, err = patternList(branches, "branches", "branches must list one or more branch patterns"); err != nil {
		return t, err
	}
	declaresTerraform := slices.ContainsFunc(roots, func(r Root) bool { return r.Terraform != nil })
	if err := environmentTerraform(name, node, defaults.terraform, declaresTerraform, &t); err != nil {
		return t, err
	}
	declaresImage := slices.ContainsFunc(roots, func(r Root) bool { return r.Image != nil })
	if err := environmentImage(name, node, defaults.image, declaresImage, &t); err != nil {
		return t, err
	}
	if err := environmentBucket(name, node, defaults.bucket, roots, &t); err != nil {
		return t, err
	}
	return t, environmentKubernetes(name, node, defaults.kubernetes, kubernetesRootCount(every) > 0, &t)
}

// environmentTerraform reads how the environment named name runs the file's Terraform roots, from its terraform key
// over defaults, into t: nothing in a file that declares none, where it takes no terraform key, and an image in one
// that does.
func environmentTerraform(name string, node *yaml.Node, defaults TerraformOptions, declaresTerraform bool, t *Target) error {
	terraform := valueOf(node, "terraform")
	set := terraform != nil && !isNull(terraform)
	switch {
	case !declaresTerraform && set:
		return &SettingsError{Line: terraform.Line, Message: "roots declares no Terraform root for " + name + ", so it takes no terraform"}
	case !declaresTerraform:
		return nil
	}
	o := defaults
	if set {
		var err error
		if o, err = terraformSettings(terraform, defaults); err != nil {
			return err
		}
	}
	if o.Image == "" {
		return &SettingsError{Line: node.Line, Message: "roots declares a Terraform root for " + name + ", so it needs terraform's image, its own or options'"}
	}
	t.Terraform = &o
	return nil
}

// environmentKubernetes reads where the environment named name delivers the file's Kubernetes roots, from its
// kubernetes key over defaults, into t. In a file that declares a Kubernetes root, an environment without the key, or
// without a namespace in it, takes the default namespace; in one that declares none it takes none, and has no
// namespace.
func environmentKubernetes(name string, node *yaml.Node, defaults kubernetesOptions, declaresKubernetes bool, t *Target) error {
	kubernetes := valueOf(node, "kubernetes")
	set := kubernetes != nil && !isNull(kubernetes)
	switch {
	case !declaresKubernetes && set:
		return &SettingsError{Line: kubernetes.Line, Message: "roots declares no Kubernetes root, so " + name + " takes no kubernetes"}
	case !declaresKubernetes:
		return nil
	case !set:
		t.ClusterSecretID, t.DriftInterval, t.NamespaceOmitted = defaults.clusterSecretID, defaults.driftInterval, true
		return nil
	}
	if err := onlyKeys(kubernetes, "kubernetes", "clusterSecretID", "driftInterval", "namespace", "serviceAccount", "url", "namespaceLabels"); err != nil {
		return err
	}
	o, err := kubernetesSettings(kubernetes, defaults)
	if err != nil {
		return err
	}
	t.ClusterSecretID, t.DriftInterval = o.clusterSecretID, o.driftInterval
	return parsePlace(kubernetes, t)
}
