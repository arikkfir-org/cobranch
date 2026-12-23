package code

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// DeliverySettings are the delivery key of a SettingsFile: the targets that map branch patterns to a cluster and a namespace,
// which count only at the default branch's tip, and the roots each branch renders for its environments, which count
// at the tip being delivered
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx, "/cobranch.yaml"). The file
// declares them as environments, each a target that delivers every root, with the options they share, or
// as targets and a list of roots, the shape it had before (parseEnvironmentsShape, parseTargetsShape). Its JSON form
// is how a push records it.
type DeliverySettings struct {
	Targets []Target `json:"targets,omitempty"`
	Roots   []Root   `json:"roots,omitempty"`
}

// Target is where the branches its patterns match deliver: a cluster, by the ID of the secret that holds its
// kubeconfig, or the installation's own cluster when Cluster is nil, and a namespace, which may name Variables;
// NamespaceOmitted is whether the file names none for a target that delivers Kubernetes roots, whose environments then
// take one named after their organization, repository, target and branch. ServiceAccount is the account Cobranch makes
// in each environment's namespace of the installation's own cluster and delivers as there; empty for the repository's
// slug. URL, when set, is where its environments answer, which may name Variables too, and which the Console opens.
// NamespaceLabels label each namespace Cobranch makes for its
// environments, beside Cobranch's own labels, so the namespace meets the cluster's conventions (its pod security
// level, the labels its gateway admits routes by). EveryRoot is whether the file declares it as an environment, which
// delivers every root the commit declares, each after the roots it depends on; a target without it delivers every
// root that doesn't name other targets, in the file's order. DriftInterval is how often its environments are compared
// with their clusters; zero leaves it to the installation.
type Target struct {
	Name     string   `json:"name"`
	Branches []string `json:"branches"`
	// Tags, when set, makes it an environment that delivers tags rather than branches: each pushed tag its patterns
	// match delivers the commit it names to the target's one environment. ReachableFrom, when set, is the branch that
	// must reach that commit.
	Tags             []string          `json:"tags,omitempty"`
	ReachableFrom    string            `json:"reachableFrom,omitempty"`
	ClusterSecretID  *uuid.UUID        `json:"cluster,omitempty"`
	Namespace        string            `json:"namespace"`
	NamespaceOmitted bool              `json:"namespaceOmitted,omitempty"`
	ServiceAccount   string            `json:"serviceAccount,omitempty"`
	URL              string            `json:"url,omitempty"`
	NamespaceLabels  map[string]string `json:"namespaceLabels,omitempty"`
	EveryRoot        bool              `json:"everyRoot,omitempty"`
	DriftInterval    time.Duration     `json:"driftInterval,omitempty"`
	Terraform        *TerraformOptions `json:"terraform,omitempty"`
	// Image is where its environments publish the file's image roots; nil in a file that declares none.
	Image *ImageOptions `json:"image,omitempty"`
	// Buckets is where its environments publish the file's bucket roots, by name, of which each root names one;
	// empty in a file that declares none.
	Buckets map[string]BucketOptions `json:"buckets,omitempty"`
	// DryRun is whether the environment is in dry mode: its deliveries observe its roots and apply nothing.
	DryRun bool `json:"dryRun,omitempty"`
}

// UnmarshalJSON reads a target as a push recorded it. One recorded while environments listed the roots they
// delivered is an environment too: it reads as one that delivers every root, until the next push records it again.
func (t *Target) UnmarshalJSON(data []byte) error {
	type recordedTarget Target
	recorded := struct {
		*recordedTarget
		Roots []string `json:"roots"`
	}{recordedTarget: (*recordedTarget)(t)}
	if err := json.Unmarshal(data, &recorded); err != nil {
		return fmt.Errorf("reading a target: %w", err)
	}
	if recorded.Roots != nil {
		t.EveryRoot = true
	}
	return nil
}

// Root is a directory of the commit that a delivery renders: a Helm chart when Helm is set, a kustomization when
// Kustomize is, and otherwise every manifest under it. Name is what the file declares it by, and DependsOn the names
// of the roots a delivery ends before it starts this one, in a file that declares environments; Targets, when set,
// limits it to those targets, which a file that declares environments writes as the root's environments; Substitute replaces Variables in its files too, and
// Adopt lets it take objects that already exist in the cluster and aren't any environment's.
type Root struct {
	Name      string         `json:"name,omitempty"`
	DependsOn []string       `json:"dependsOn,omitempty"`
	Path      string         `json:"path"`
	Helm      *HelmRoot      `json:"helm,omitempty"`
	Kustomize *KustomizeRoot `json:"kustomize,omitempty"`
	Terraform *TerraformRoot `json:"terraform,omitempty"`
	// Image, when set, makes it an image root, which copies an image to its environment's registry and has no path.
	Image *ImageRoot `json:"image,omitempty"`
	// Bucket, when set, makes it a bucket root, which publishes an artifact's files to its environment's bucket and
	// has no path.
	Bucket     *BucketRoot `json:"bucket,omitempty"`
	Targets    []string    `json:"targets,omitempty"`
	Substitute bool        `json:"substitute,omitempty"`
	Adopt      bool        `json:"adopt,omitempty"`
}

// DeliveredTo reports whether the target named name delivers r: any target, unless r names its own.
func (r Root) DeliveredTo(name string) bool {
	return len(r.Targets) == 0 || slices.Contains(r.Targets, name)
}

// HelmRoot installs a chart as a Helm release: its release's name (the root directory's own name when empty), the
// values files it reads in order, relative to the chart, and the values set last. In a file that declares
// environments it also takes the release's namespace (the environment's when empty), which may name Variables but
// the commit's, whether Helm makes that namespace, and how long Helm waits for the release (DefaultHelmTimeout when
// zero).
type HelmRoot struct {
	Release         string         `json:"release,omitempty"`
	ValuesFiles     []string       `json:"valuesFiles,omitempty"`
	Values          map[string]any `json:"values,omitempty"`
	Namespace       string         `json:"namespace,omitempty"`
	CreateNamespace bool           `json:"createNamespace,omitempty"`
	Timeout         time.Duration  `json:"timeout,omitempty"`
	// Chart, when set, is a chart that isn't the commit's, at Version, an exact version or a range of versions as Helm
	// reads one: the chart of that name in the chart repository at Repository, or, when it is an oci:// address, the
	// chart there. Its root then has no path, its
	// release is the root's own name when Release is empty, and its values files are relative to the repository.
	Chart      string `json:"chart,omitempty"`
	Repository string `json:"repository,omitempty"`
	Version    string `json:"version,omitempty"`
}

// OCIScheme starts the address of a chart in an OCI registry, as Helm writes one.
const OCIScheme = "oci://"

// DefaultHelmTimeout is how long Helm waits for a release's objects and hooks when its root sets no timeout, as
// Helm's own --timeout does; MaxHelmTimeout is the longest a root may set.
const (
	DefaultHelmTimeout = 5 * time.Minute
	MaxHelmTimeout     = time.Hour
)

// KustomizeRoot builds a kustomization; it takes no settings yet.
type KustomizeRoot struct{}

// Variables are the names a delivery's strings may use as ${name}, and that a root with Substitute may use in its
// files.
var Variables = []string{"environment", "target", "branch", "branch.slug", "tag", "commit", "commit.short", "namespace", "repository", "organization"}

// ErrUnknownVariable is a ${name} that Variables doesn't list, or that has no value where it is expanded.
var ErrUnknownVariable = errors.New("unknown variable")

// variablePattern is ${name}, or $${name}, which writes ${name} itself.
var variablePattern = regexp.MustCompile(`\$?\$\{([^}]*)\}`)

// Expand replaces each ${name} in s with values[name], and each $${name} with ${name}. A name values lacks is
// ErrUnknownVariable, naming it.
func Expand(s string, values map[string]string) (string, error) {
	var bad error
	out := variablePattern.ReplaceAllStringFunc(s, func(m string) string {
		if strings.HasPrefix(m, "$$") {
			return m[1:]
		}
		name := m[2 : len(m)-1]
		v, ok := values[name]
		if !ok && bad == nil {
			bad = fmt.Errorf("%w ${%s}", ErrUnknownVariable, name)
		}
		return v
	})
	return out, bad
}

// namespaceForbiddenVariables are the Variables a namespace takes none of: itself, and the commit and the tag, since an
// environment keeps one namespace whatever commit or tag it delivers.
var namespaceForbiddenVariables = []string{"namespace", "commit", "commit.short", "tag"}

// urlRefuses are the Variables a target's URL takes none of: the commit and the tag, since an environment keeps one
// URL whatever commit or tag it delivers.
var urlRefuses = []string{"commit", "commit.short", "tag"}

// checkVariables reports a ${name} in s that Variables doesn't list or that refuses lists, for what s is.
func checkVariables(s, what string, refuses []string) error {
	for _, m := range variablePattern.FindAllStringSubmatch(s, -1) {
		if strings.HasPrefix(m[0], "$$") {
			continue
		}
		if !slices.Contains(Variables, m[1]) {
			return fmt.Errorf("${%s} is not a variable: use %s", m[1], "${"+strings.Join(Variables, "}, ${")+"}")
		}
		if slices.Contains(refuses, m[1]) {
			return fmt.Errorf("a %s takes no ${%s}: an environment keeps one %s", what, m[1], what)
		}
	}
	return nil
}

// targetName is a target's name: 1 to 40 lowercase letters, digits and '-', starting with a letter.
var targetName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// parseDelivery reads the delivery key's value, node, which may be nil when the file has none.
func parseDelivery(node *yaml.Node) (DeliverySettings, error) {
	var d DeliverySettings
	if node == nil || isNull(node) {
		return d, nil
	}
	if err := onlyKeys(node, "delivery", "options", "environments", "targets", "roots"); err != nil {
		return d, err
	}
	declaresEnvironments, err := environmentsShape(node)
	if err != nil {
		return d, err
	}
	if declaresEnvironments {
		return parseEnvironmentsShape(node)
	}
	return parseTargetsShape(node)
}

// parseTargetsShape reads a delivery key that declares targets and a list of roots.
func parseTargetsShape(node *yaml.Node) (DeliverySettings, error) {
	var d DeliverySettings
	if n := valueOf(node, "targets"); n != nil && !isNull(n) {
		targets, err := parseTargets(n)
		if err != nil {
			return d, err
		}
		d.Targets = targets
	}
	if n := valueOf(node, "roots"); n != nil && !isNull(n) {
		roots, err := parseRoots(n)
		if err != nil {
			return d, err
		}
		d.Roots = roots
	}
	if used := usedVariable(valueOf(node, "roots"), []string{"tag"}); used != nil {
		return d, &SettingsError{Line: used.Line, Message: "${tag} is set only in a tag's delivery, which only environments make: declare environments rather than targets"}
	}
	return d, nil
}

// parseTargets reads delivery.targets: a mapping of each target's name to its settings, in the file's order.
func parseTargets(node *yaml.Node) ([]Target, error) {
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "targets must map targets' names to their settings"}
	}
	if err := uniqueKeys(node, "targets"); err != nil {
		return nil, err
	}
	targets := make([]Target, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !targetName.MatchString(key.Value) {
			return nil, &SettingsError{Line: key.Line, Message: "a target's name: 1 to 40 lowercase letters, digits and '-', starting with a letter"}
		}
		t, err := parseTarget(key.Value, value)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// parseTarget reads one target's settings: its branches, its cluster, its namespace, its URL and its namespace's
// labels.
func parseTarget(name string, node *yaml.Node) (Target, error) {
	t := Target{Name: name}
	if isNull(node) {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches"}
	}
	if err := onlyKeys(node, name, "branches", "clusterSecretID", "namespace", "serviceAccount", "url", "namespaceLabels"); err != nil {
		return t, err
	}
	branches := valueOf(node, "branches")
	if branches == nil {
		return t, &SettingsError{Line: node.Line, Message: name + " needs branches"}
	}
	patterns, err := patternList(branches, "branches", "branches must list one or more branch patterns")
	if err != nil {
		return t, err
	}
	t.Branches = patterns
	if t.ClusterSecretID, err = clusterSecretID(valueOf(node, "clusterSecretID")); err != nil {
		return t, err
	}
	return t, parsePlace(node, &t)
}

// clusterSecretID reads the ID of the secret that holds a cluster's kubeconfig from node, or none without it.
func clusterSecretID(node *yaml.Node) (*uuid.UUID, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	id, err := uuid.Parse(node.Value)
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || err != nil {
		return nil, &SettingsError{Line: node.Line, Message: "clusterSecretID must be the ID of the secret that holds its kubeconfig"}
	}
	return &id, nil
}

// parsePlace reads where t's environments live from node, the mapping that holds them: its namespace, the
// default without one, the account Cobranch delivers as, its URL and its namespace's labels. t's cluster is read
// already: an account is the installation's own cluster's alone.
func parsePlace(node *yaml.Node, t *Target) error {
	var err error
	if namespace := valueOf(node, "namespace"); namespace == nil || isNull(namespace) {
		t.NamespaceOmitted = true
	} else if t.Namespace, err = templated(namespace, "namespace", namespaceForbiddenVariables); err != nil {
		return err
	}
	if t.ServiceAccount, err = serviceAccount(valueOf(node, "serviceAccount"), t.ClusterSecretID != nil); err != nil {
		return err
	}
	if n := valueOf(node, "url"); n != nil && !isNull(n) {
		if t.URL, err = templated(n, "URL", urlRefuses); err != nil {
			return err
		}
		if !strings.HasPrefix(t.URL, "https://") && !strings.HasPrefix(t.URL, "http://") {
			return &SettingsError{Line: n.Line, Message: "a URL starts with https:// or http://"}
		}
	}
	t.NamespaceLabels, err = namespaceLabels(valueOf(node, "namespaceLabels"))
	return err
}

// accountName is a ServiceAccount's name as a target gives it: a DNS label.
var accountName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// serviceAccount reads a target's serviceAccount, node: a DNS label, literal, since an environment keeps delivering as
// the account its target names now, whatever commit it delivers. None without the key. A target of another cluster
// takes none: Cobranch delivers there as the kubeconfig's identity.
func serviceAccount(node *yaml.Node, otherCluster bool) (string, error) {
	switch {
	case node == nil || isNull(node):
		return "", nil
	case otherCluster:
		return "", &SettingsError{Line: node.Line, Message: "serviceAccount is for this installation's own cluster: a target with a clusterSecretID delivers as its kubeconfig's identity"}
	case node.Kind != yaml.ScalarNode || node.Tag != "!!str" || !accountName.MatchString(node.Value):
		return "", &SettingsError{Line: node.Line, Message: "serviceAccount must be a ServiceAccount's name: 1 to 63 lowercase letters, digits and '-', starting and ending with a letter or digit"}
	}
	return node.Value, nil
}

// labelKey is a Kubernetes label's key: a name of up to 63 characters, after an optional DNS subdomain prefix and '/'.
var labelKey = regexp.MustCompile(`^(([a-z0-9]([-a-z0-9]*[a-z0-9])?)(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*/)?[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)

// labelValue is a Kubernetes label's value: empty, or up to 63 characters that start and end alphanumeric.
var labelValue = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?)?$`)

// reserved reports whether a target may not set label key: Cobranch's own, under cobranch.dev and its subdomains,
// which say whose a namespace is, and those Kubernetes keeps for itself, under kubernetes.io and k8s.io, though their
// subdomains (pod-security.kubernetes.io) stay open.
func reserved(key string) bool {
	prefix, _, ok := strings.Cut(key, "/")
	if !ok {
		return false
	}
	return prefix == "cobranch.dev" || strings.HasSuffix(prefix, ".cobranch.dev") || prefix == "kubernetes.io" || prefix == "k8s.io" ||
		key == "app.kubernetes.io/managed-by"
}

// namespaceLabels reads a target's namespaceLabels, node: a mapping of label keys to their values, each a string, or
// none without the key.
func namespaceLabels(node *yaml.Node) (map[string]string, error) {
	if node == nil || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		return nil, &SettingsError{Line: node.Line, Message: "namespaceLabels must map one or more label keys to their values"}
	}
	if err := uniqueKeys(node, "namespaceLabels"); err != nil {
		return nil, err
	}
	labels := make(map[string]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		prefix, _, hasPrefix := strings.Cut(key.Value, "/")
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !labelKey.MatchString(key.Value) || (hasPrefix && len(prefix) > 253) {
			return nil, &SettingsError{Line: key.Line, Message: fmt.Sprintf("%q is not a label key", key.Value)}
		}
		if reserved(key.Value) {
			return nil, &SettingsError{Line: key.Line, Message: fmt.Sprintf("label %q is Cobranch's or Kubernetes' own", key.Value)}
		}
		if value.Kind != yaml.ScalarNode || value.Tag != "!!str" || !labelValue.MatchString(value.Value) {
			return nil, &SettingsError{Line: value.Line, Message: fmt.Sprintf("label %s's value must be a string of up to 63 letters, digits, '-', '_' and '.', starting and ending with a letter or digit", key.Value)}
		}
		labels[key.Value] = value.Value
	}
	return labels, nil
}

// parseRoots reads delivery.roots: a list of the directories each delivery renders, in order.
func parseRoots(node *yaml.Node) ([]Root, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, &SettingsError{Line: node.Line, Message: "roots must be a list of directories to render"}
	}
	roots := make([]Root, 0, len(node.Content))
	for _, n := range node.Content {
		r, err := parseRoot(n)
		if err != nil {
			return nil, err
		}
		roots = append(roots, r)
	}
	return roots, nil
}

// parseRoot reads one root: its path, how it renders, the targets it serves, whether its files take variables and
// whether it adopts.
func parseRoot(node *yaml.Node) (Root, error) {
	var r Root
	if err := onlyKeys(node, "a root", "path", "helm", "kustomize", "targets", "substitute", "adopt"); err != nil {
		return r, err
	}
	path := valueOf(node, "path")
	if path == nil || isNull(path) {
		return r, &SettingsError{Line: node.Line, Message: "a root needs a path"}
	}
	var err error
	if r.Path, err = templated(path, "path", nil); err != nil {
		return r, err
	}
	if r.Helm, r.Kustomize, err = parseRenderer(node); err != nil {
		return r, err
	}
	if n := valueOf(node, "targets"); n != nil && !isNull(n) {
		if r.Targets, err = targetNames(n); err != nil {
			return r, err
		}
	}
	if r.Substitute, err = flag(valueOf(node, "substitute"), "substitute"); err != nil {
		return r, err
	}
	r.Adopt, err = flag(valueOf(node, "adopt"), "adopt")
	return r, err
}

// flag reads a root's setting key, true or false, from node: false without it.
func flag(node *yaml.Node, key string) (bool, error) {
	var on bool
	if node == nil || isNull(node) {
		return false, nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" || node.Decode(&on) != nil {
		return false, &SettingsError{Line: node.Line, Message: key + " must be true or false"}
	}
	return on, nil
}

// parseRenderer reads how a root renders: with Helm, with Kustomize, or neither, as plain manifests.
func parseRenderer(node *yaml.Node) (*HelmRoot, *KustomizeRoot, error) {
	helm, kustomize := valueOf(node, "helm"), valueOf(node, "kustomize")
	switch {
	case helm != nil && kustomize != nil:
		return nil, nil, &SettingsError{Line: kustomize.Line, Message: "a root renders with helm or kustomize, not both"}
	case helm != nil:
		h, err := parseHelm(helm)
		return h, nil, err
	case kustomize != nil:
		if !isNull(kustomize) {
			if err := onlyKeys(kustomize, "kustomize"); err != nil {
				return nil, nil, err
			}
		}
		return nil, &KustomizeRoot{}, nil
	}
	return nil, nil, nil
}

// parseHelm reads a root's helm settings: its release, values files and values.
func parseHelm(node *yaml.Node) (*HelmRoot, error) {
	h := &HelmRoot{}
	if isNull(node) {
		return h, nil
	}
	if err := onlyKeys(node, "helm", "release", "valuesFiles", "values"); err != nil {
		return nil, err
	}
	return h, helmSettings(node, h)
}

// helmSettings reads a chart's release, values files and values from node, the mapping that holds them, into h, and
// its namespace, whether Helm makes it, and its timeout, which only a file that declares environments takes.
func helmSettings(node *yaml.Node, h *HelmRoot) error {
	if err := releaseSettings(node, h); err != nil {
		return err
	}
	var err error
	if n := valueOf(node, "valuesFiles"); n != nil && !isNull(n) {
		if h.ValuesFiles, err = valuesFiles(n); err != nil {
			return err
		}
	}
	if n := valueOf(node, "values"); n != nil && !isNull(n) {
		if h.Values, err = values(n); err != nil {
			return err
		}
	}
	return nil
}

// releaseSettings reads a chart's release, its namespace, whether Helm makes it, and its timeout from node into h.
func releaseSettings(node *yaml.Node, h *HelmRoot) error {
	var err error
	if n := valueOf(node, "release"); n != nil && !isNull(n) {
		if h.Release, err = templated(n, "release", nil); err != nil {
			return err
		}
	}
	if n := valueOf(node, "namespace"); n != nil && !isNull(n) {
		// A release stays in one namespace whatever commit or tag it delivers.
		if h.Namespace, err = templated(n, "namespace", []string{"commit", "commit.short", "tag"}); err != nil {
			return err
		}
	}
	if h.CreateNamespace, err = flag(valueOf(node, "createNamespace"), "createNamespace"); err != nil {
		return err
	}
	if n := valueOf(node, "timeout"); n != nil && !isNull(n) {
		if h.Timeout, err = helmTimeout(n); err != nil {
			return err
		}
	}
	return nil
}

// helmTimeout reads how long Helm waits for a release: a duration such as 5m, at most MaxHelmTimeout.
func helmTimeout(node *yaml.Node) (time.Duration, error) {
	const message = "timeout must be a duration such as 5m or 10m30s, at most 1h"
	s, err := stringOf(node, message)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 || d > MaxHelmTimeout {
		return 0, &SettingsError{Line: node.Line, Message: message}
	}
	return d, nil
}

// valuesFiles reads a chart's values files: a list of paths, which may name Variables.
func valuesFiles(node *yaml.Node) ([]string, error) {
	files, err := distinctList(node, "valuesFiles", "valuesFiles must list one or more files", anyText)
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		if err := checkVariables(f, "", nil); err != nil {
			return nil, &SettingsError{Line: node.Content[i].Line, Message: err.Error()}
		}
	}
	return files, nil
}

// values reads a chart's values: a mapping whose strings may name Variables.
func values(node *yaml.Node) (map[string]any, error) {
	if node.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: node.Line, Message: "values must be a mapping"}
	}
	if err := checkValues(node); err != nil {
		return nil, err
	}
	var v map[string]any
	if err := node.Decode(&v); err != nil {
		return nil, &SettingsError{Line: node.Line, Message: "values: " + err.Error()}
	}
	return v, nil
}

// checkValues reports a string anywhere under node that names an unknown variable, or a key that names or writes one
// at all: only values are expanded.
func checkValues(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		if err := checkVariables(node.Value, "", nil); err != nil {
			return &SettingsError{Line: node.Line, Message: err.Error()}
		}
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			if key := node.Content[i]; variablePattern.MatchString(key.Value) {
				return &SettingsError{Line: key.Line, Message: fmt.Sprintf("values' keys take no variables: %q", key.Value)}
			}
		}
	}
	for _, n := range node.Content {
		if err := checkValues(n); err != nil {
			return err
		}
	}
	return nil
}

// targetNames reads a root's targets: a list of targets' names, each once.
func targetNames(node *yaml.Node) ([]string, error) {
	return distinctList(node, "targets", "targets must list one or more targets' names", targetName.MatchString)
}

// templated reads a non-empty string, what, that may name Variables but those refuses lists.
func templated(node *yaml.Node, what string, refuses []string) (string, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Value == "" {
		return "", &SettingsError{Line: node.Line, Message: what + " must be a string"}
	}
	if err := checkVariables(node.Value, what, refuses); err != nil {
		return "", &SettingsError{Line: node.Line, Message: err.Error()}
	}
	return node.Value, nil
}

// anyText accepts any string, for a list whose entries are checked after.
func anyText(string) bool { return true }
