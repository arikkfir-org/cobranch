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
var rootKinds = []string{"terraform", "kustomize", "manifests", "helm"}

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

// options are what delivery.options sets for every environment, by kind, and an environment's own kubernetes and
// terraform keys for itself.
type options struct {
	kubernetes kubernetesOptions
	terraform  TerraformOptions
}

// parseEnvironmentsShape reads a delivery key that declares environments: options per kind, roots by kind and name,
// and the environments, each a Target that lists its roots.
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
	if n := valueOf(node, "environments"); n != nil && !isNull(n) {
		if d.Targets, err = parseEnvironments(n, defaults, d.Roots); err != nil {
			return d, err
		}
	}
	return d, nil
}

// parseOptions reads delivery.options, node: each kind's settings for every environment. None without it.
func parseOptions(node *yaml.Node) (options, error) {
	var o options
	if node == nil || isNull(node) {
		return o, nil
	}
	if err := onlyKeys(node, "options", "kubernetes", "terraform"); err != nil {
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
	return o, nil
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
	return roots, nil
}

// parseNamedRoot reads one root of kind, named name: its path, whether its files take variables and, for a chart, its
// release, values files and values.
func parseNamedRoot(kind, name string, node *yaml.Node) (Root, error) {
	r := Root{Name: name}
	keys := []string{"path", "substitute"}
	switch kind {
	case "helm":
		keys = append(keys, "release", "valuesFiles", "values")
	case "terraform":
		keys = []string{"path", "env", "vars"}
	}
	if isNull(node) {
		return r, &SettingsError{Line: node.Line, Message: name + " needs a path"}
	}
	if err := onlyKeys(node, name, keys...); err != nil {
		return r, err
	}
	path := valueOf(node, "path")
	if path == nil || isNull(path) {
		return r, &SettingsError{Line: node.Line, Message: name + " needs a path"}
	}
	var err error
	if r.Path, err = templated(path, "path", nil); err != nil {
		return r, err
	}
	switch kind {
	case "terraform":
		r.Terraform, err = terraformRoot(node)
		return r, err
	case "kustomize":
		r.Kustomize = &KustomizeRoot{}
	case "helm":
		r.Helm = &HelmRoot{}
		if err := helmSettings(node, r.Helm); err != nil {
			return r, err
		}
	}
	r.Substitute, err = substitute(valueOf(node, "substitute"))
	return r, err
}

// parseEnvironments reads delivery.environments: a mapping of each environment's name to its settings, in the file's
// order, each a Target whose cluster and drift interval are defaults' unless it sets its own, and whose roots are
// among roots.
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

// parseEnvironment reads one environment's settings: its branches, the roots it delivers, in order, under kubernetes
// where it delivers its Kubernetes roots, and under terraform how it runs its Terraform ones.
func parseEnvironment(name string, node *yaml.Node, defaults options, roots []Root) (Target, error) {
	t := Target{Name: name}
	if isNull(node) {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches and roots"}
	}
	if err := onlyKeys(node, name, "branches", "roots", "kubernetes", "terraform"); err != nil {
		return t, err
	}
	branches := valueOf(node, "branches")
	if branches == nil {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches"}
	}
	var err error
	if t.Branches, err = distinctList(branches, "branches", "branches must list one or more branch patterns", anyText); err != nil {
		return t, err
	}
	listed := valueOf(node, "roots")
	if listed == nil {
		return t, &SettingsError{Line: node.Line, Message: name + " needs roots: the names of the roots it delivers, in order"}
	}
	if t.Roots, err = distinctList(listed, "roots", "roots must list one or more roots' names", rootName.MatchString); err != nil {
		return t, err
	}
	terraformCount, err := listedKinds(name, listed, t.Roots, roots)
	if err != nil {
		return t, err
	}
	if err := environmentTerraform(name, node, defaults.terraform, terraformCount > 0, &t); err != nil {
		return t, err
	}
	return t, environmentKubernetes(name, node, defaults.kubernetes, terraformCount < len(t.Roots), &t)
}

// listedKinds checks the roots an environment named name lists, at listed, against those the file declares: each must
// be declared, and its Terraform roots come before its Kubernetes ones, which a delivery applies last. It answers how
// many of them are Terraform's.
func listedKinds(name string, listed *yaml.Node, names []string, roots []Root) (int, error) {
	terraformCount := 0
	for i, r := range names {
		at := slices.IndexFunc(roots, func(declared Root) bool { return declared.Name == r })
		switch {
		case at < 0:
			return 0, &SettingsError{Line: listed.Content[i].Line, Message: fmt.Sprintf("%s lists root %q, which roots doesn't declare", name, r)}
		case roots[at].Terraform == nil:
			continue
		case terraformCount < i:
			return 0, &SettingsError{Line: listed.Content[i].Line, Message: fmt.Sprintf(
				"%s lists Terraform root %q after a Kubernetes root: an environment's Terraform roots come first", name, r)}
		}
		terraformCount++
	}
	return terraformCount, nil
}

// environmentTerraform reads how the environment named name runs its Terraform roots, from its terraform key over
// defaults, into t: nothing for one that lists none, which takes no terraform key, and an image for one that does.
func environmentTerraform(name string, node *yaml.Node, defaults TerraformOptions, listsTerraform bool, t *Target) error {
	terraform := valueOf(node, "terraform")
	set := terraform != nil && !isNull(terraform)
	switch {
	case !listsTerraform && set:
		return &SettingsError{Line: terraform.Line, Message: name + " lists no Terraform root, so it takes no terraform"}
	case !listsTerraform:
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
		return &SettingsError{Line: node.Line, Message: name + " lists a Terraform root, so it needs terraform's image, its own or options'"}
	}
	t.Terraform = &o
	return nil
}

// environmentKubernetes reads where the environment named name delivers its Kubernetes roots, from its kubernetes key
// over defaults, into t. One that lists a Kubernetes root needs the key, for its namespace; one that lists none takes
// none, and has no namespace.
func environmentKubernetes(name string, node *yaml.Node, defaults kubernetesOptions, listsKubernetes bool, t *Target) error {
	kubernetes := valueOf(node, "kubernetes")
	set := kubernetes != nil && !isNull(kubernetes)
	switch {
	case !listsKubernetes && set:
		return &SettingsError{Line: kubernetes.Line, Message: name + " lists no Kubernetes root, so it takes no kubernetes"}
	case !listsKubernetes:
		return nil
	case !set:
		return &SettingsError{Line: node.Line, Message: name + " needs kubernetes, with the namespace its roots deliver to"}
	}
	if err := onlyKeys(kubernetes, "kubernetes", "clusterSecretID", "driftInterval", "namespace", "url", "namespaceLabels"); err != nil {
		return err
	}
	o, err := kubernetesSettings(kubernetes, defaults)
	if err != nil {
		return err
	}
	t.ClusterSecretID, t.DriftInterval = o.clusterSecretID, o.driftInterval
	return parsePlace(name, kubernetes, t)
}
