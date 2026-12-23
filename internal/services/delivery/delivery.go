// Package delivery is the domain of Cobranch's built-in GitOps: which targets a branch's environments deliver to, and
// what a delivery renders for one of them, from the delivery key of /cobranch.yaml. It knows nothing of Helm,
// Kustomize or Kubernetes: adapters render and apply what it plans
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx).
package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// ErrInvalid is a delivery that can't be planned as its /cobranch.yaml declares it: a namespace or a path that its
// variables make invalid, or a target it doesn't declare.
var ErrInvalid = errors.New("invalid delivery")

// Kind is how a root renders.
type Kind string

// The kinds of root.
const (
	Helm      Kind = "helm"
	Kustomize Kind = "kustomize"
	Manifests Kind = "manifests"
)

// Context is what a delivery's variables name besides its target: the branch it delivers, or the tag for an
// environment that delivers tags, the commit, and the repository's and its organization's slugs, which may be empty
// where nothing names them.
type Context struct {
	Branch       string
	Tag          string
	Commit       string
	Repository   string
	Organization string
}

// Plan is what a delivery does for one environment, with every variable expanded: the Terraform roots it plans and
// applies, in Workspace, which is empty without one, the images it copies, the buckets it publishes to, the roots it renders into its namespace,
// which is empty for an environment that renders none, and the variables' values, which roots with Substitute expand
// in their files. Each root names the roots that end before it starts, of any kind; the roots of each kind are in the
// file's order.
type Plan struct {
	Namespace string
	Roots     []PlannedRoot
	Terraform []TerraformRoot
	Images    []ImageRoot
	Buckets   []BucketRoot
	Workspace string
	Variables map[string]string
}

// TerraformRoot is a Terraform root ready to plan: its name, the names of the roots it depends on, a clean path
// relative to the repository, its input variables and its process's environment variables, each a value or a
// secret's ID.
type TerraformRoot struct {
	Name      string                   `json:"name"`
	DependsOn []string                 `json:"dependsOn,omitempty"`
	Path      string                   `json:"path"`
	Vars      map[string]string        `json:"vars,omitempty"`
	Env       map[string]code.EnvValue `json:"env,omitempty"`
}

// DefaultWorkspace is the Terraform workspace of an environment of the default branch.
const DefaultWorkspace = "default"

// Workspace is the Terraform workspace of an environment of branch: DefaultWorkspace for the default branch's, and
// for a target's one environment of tags, which has no branch, and the branch's slug for any other, so that each
// environment keeps a state of its own. Another branch whose slug is DefaultWorkspace has none: Plan.add refuses its
// Terraform roots.
func Workspace(branch string) string {
	if branch == "" || branch == git.DefaultBranch {
		return DefaultWorkspace
	}
	return Slug(branch)
}

// PlannedRoot is a root ready to deliver: its name, or its place in the file's list for one without, the names of the
// roots it depends on, a clean path relative to the repository, its kind, and, for a chart, its release, the
// release's namespace, its values files relative to the repository, its values, whether Helm makes the namespace and
// how long Helm waits for the release.
type PlannedRoot struct {
	Name             string
	DependsOn        []string
	Path             string
	Kind             Kind
	Release          string
	ReleaseNamespace string
	ValuesFiles      []string
	Values           map[string]any
	CreateNamespace  bool
	Timeout          time.Duration
	Substitute       bool
	// Adopt is whether the root takes objects that already exist in the cluster: for a chart, Helm's take-ownership
	// on the release's first install; otherwise objects that aren't any environment's.
	Adopt bool

	// Chart, Repository and Version are, for a chart that isn't the commit's, the chart (its name in the chart
	// repository at Repository, or its oci:// address) and its version, exact or a range; Path is then empty.
	Chart, Repository, Version string
}

// AdoptAnnotation is the annotation a render sets, "true", on every object of a root that adopts, which the cluster
// reads and removes before it applies: such an object may exist already without being any environment's.
const AdoptAnnotation = "cobranch.dev/adopt"

// TargetsOf is the targets whose patterns match branch, in the order d declares them: those it has an environment in.
func TargetsOf(d code.DeliverySettings, branch string) []code.Target {
	var out []code.Target
	for _, t := range d.Targets {
		if len(t.Tags) == 0 && jobs.MatchList(t.Branches, branch) {
			out = append(out, t)
		}
	}
	return out
}

// TargetsOfTag is the targets that deliver tags and whose patterns match tag, in the order d declares them.
func TargetsOfTag(d code.DeliverySettings, tag string) []code.Target {
	var out []code.Target
	for _, t := range d.Targets {
		if len(t.Tags) > 0 && jobs.MatchList(t.Tags, tag) {
			out = append(out, t)
		}
	}
	return out
}

// Target is the target d names name, or ErrInvalid.
func Target(d code.DeliverySettings, name string) (code.Target, error) {
	for _, t := range d.Targets {
		if t.Name == name {
			return t, nil
		}
	}
	return code.Target{}, fmt.Errorf("%w: no target %s", ErrInvalid, name)
}

// maxSlug is the longest ${branch.slug}, which leaves room in a namespace's 63 characters for a prefix.
const maxSlug = 40

// nonAlphanumeric is a run of characters a slug replaces with one '-'.
var nonAlphanumeric = regexp.MustCompile(`[^a-z0-9]+`)

// slugHashLen is how many characters of the branch name's hash end a slug that was cut.
const slugHashLen = 6

// Slug is ${branch.slug}: branch lowercased, each run of characters other than letters and digits a '-', trimmed of
// '-', and cut to maxSlug characters; "branch" if nothing is left. A slug that was cut ends with '-' and the first
// slugHash characters of the branch name's SHA-256, inside maxSlug: two long branches that start alike would
// otherwise share a slug, and with it a namespace and a URL.
func Slug(branch string) string {
	s := strings.Trim(nonAlphanumeric.ReplaceAllString(strings.ToLower(branch), "-"), "-")
	if len(s) > maxSlug {
		sum := sha256.Sum256([]byte(branch))
		s = strings.TrimRight(s[:maxSlug-slugHashLen-1], "-") + "-" + hex.EncodeToString(sum[:])[:slugHashLen]
	}
	if s == "" {
		return "branch"
	}
	return s
}

// DefaultNamespace is the namespace of the environment of target that branch of repository of organization delivers,
// when the target names none: the four joined with '-', each lowercased with every run of characters other than
// letters and digits a '-', the branch as its slug, left out for a target's one environment of tags, which has none.
// One over 63 characters is cut, and ends with '-' and the first slugHashLen characters of the whole name's SHA-256,
// so that two long names that start alike stay apart.
func DefaultNamespace(organization, repository, target, branch string) string {
	parts := []string{organization, repository, target}
	if branch != "" {
		parts = append(parts, Slug(branch))
	}
	for i, part := range parts {
		parts[i] = strings.Trim(nonAlphanumeric.ReplaceAllString(strings.ToLower(part), "-"), "-")
	}
	name := strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "-")
	if len(name) <= maxNamespace {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return strings.TrimRight(name[:maxNamespace-slugHashLen-1], "-") + "-" + hex.EncodeToString(sum[:])[:slugHashLen]
}

// maxNamespace is the longest namespace's name, a DNS label's.
const maxNamespace = 63

// ServiceAccountOf is the account target's environments of repository deliver as in this installation's own cluster:
// the one target names, or the repository's slug as ${branch.slug} makes a branch's.
func ServiceAccountOf(target code.Target, repository string) string {
	if target.ServiceAccount != "" {
		return target.ServiceAccount
	}
	return Slug(repository)
}

// dnsLabelPattern is a Kubernetes namespace's name.
var dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// releaseName is a Helm release's name, at most 53 characters.
var releaseName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)

// PlanFor plans what a delivery of c does for target from roots: the roots target delivers (rootsOf), with their
// variables expanded, its Terraform roots apart from those it renders. A namespace that isn't a DNS label, a root to
// render without one, a path that leaves the repository, or a release Helm wouldn't take is ErrInvalid; with a root
// it can't plan, the plan still names the namespace, where the environment lives whatever its roots.
func PlanFor(roots []code.Root, target code.Target, c Context) (Plan, error) {
	return planFor(rootsOf(roots, target), target, c)
}

// PlanRoot plans, as PlanFor does, the one root named name of those target delivers, for the pod that runs that
// root alone: the target needn't say how to run the others. A root target doesn't deliver is ErrInvalid.
func PlanRoot(roots []code.Root, target code.Target, c Context, name string) (Plan, error) {
	served := slices.DeleteFunc(rootsOf(roots, target), func(r servedRoot) bool { return r.label != name })
	if len(served) == 0 {
		return Plan{}, fmt.Errorf("%w: target %s delivers no root %s in this commit's /cobranch.yaml", ErrInvalid, target.Name, name)
	}
	return planFor(served, target, c)
}

// planFor plans what a delivery of c does for target with the roots served.
func planFor(served []servedRoot, target code.Target, c Context) (Plan, error) {
	vars := variables(target, c)
	namespace, err := namespaceOf(target, vars)
	if err != nil {
		return Plan{}, err
	}
	vars["namespace"] = namespace
	plan := Plan{Namespace: namespace, Variables: vars}
	for _, r := range served {
		if err := plan.add(r, target, c.Branch, vars); err != nil {
			return Plan{Namespace: namespace, Variables: vars}, fmt.Errorf("%w: root %s: %w", ErrInvalid, r.label, err)
		}
	}
	return plan, nil
}

// namespaceOf is target's namespace with vars expanded: a DNS label, the default for a target that delivers
// Kubernetes roots and names none, or empty for one that delivers none.
func namespaceOf(target code.Target, vars map[string]string) (string, error) {
	if target.NamespaceOmitted {
		if vars["organization"] == "" || vars["repository"] == "" {
			return "", fmt.Errorf("%w: target %s's default namespace needs the organization's and the repository's slugs", ErrInvalid, target.Name)
		}
		return DefaultNamespace(vars["organization"], vars["repository"], target.Name, vars["branch"]), nil
	}
	if target.Namespace == "" {
		return "", nil
	}
	namespace, err := code.Expand(target.Namespace, vars)
	if err != nil {
		return "", fmt.Errorf("%w: target %s's namespace: %w", ErrInvalid, target.Name, err)
	}
	if !dnsLabelPattern.MatchString(namespace) {
		return "", fmt.Errorf("%w: target %s's namespace %q is not a DNS label: 1 to 63 lowercase letters, digits and '-'", ErrInvalid, target.Name, namespace)
	}
	return namespace, nil
}

// addImage adds image root r to what p copies for target, refusing one whose environment names no registry, or that
// publishes a destination another of p's image roots does.
func (p *Plan) addImage(r code.Root, target code.Target, vars map[string]string) error {
	if target.Image == nil {
		return fmt.Errorf("it is an image root, and environment %s names no registry to publish it to: name one there, or the root's environments", target.Name)
	}
	planned, err := planImage(r, target, vars)
	if err != nil {
		return err
	}
	for _, other := range p.Images {
		for _, destination := range planned.Destinations {
			if slices.Contains(other.Destinations, destination) {
				return fmt.Errorf("it publishes %s, which is root %s's too: give one of them a repository or tags of its own", destination, other.Name)
			}
		}
	}
	p.Images = append(p.Images, planned)
	return nil
}

// add plans one root target delivers of branch into p: a Terraform root, which target must say how to run, and which
// gives p its workspace, an image root, which target must name a registry for, a bucket root, which it must name a bucket for, or a root to render, which needs p's
// namespace.
func (p *Plan) add(r servedRoot, target code.Target, branch string, vars map[string]string) error {
	if r.Terraform != nil {
		if target.Terraform == nil {
			return fmt.Errorf("it is a Terraform root, and environment %s doesn't say how to run one", target.Name)
		}
		if branch != "" && branch != git.DefaultBranch && Slug(branch) == DefaultWorkspace {
			return fmt.Errorf("it is a Terraform root, and branch %s's workspace would be %s, the default branch's: rename the branch", branch, DefaultWorkspace)
		}
		planned, err := planTerraform(r.Root, vars)
		if err != nil {
			return err
		}
		p.Terraform, p.Workspace = append(p.Terraform, planned), Workspace(branch)
		return nil
	}
	if r.Image != nil {
		return p.addImage(r.Root, target, vars)
	}
	if r.Bucket != nil {
		return p.addBucket(r.Root, target, vars)
	}
	if p.Namespace == "" {
		return fmt.Errorf("environment %s has no namespace to deliver it to", target.Name)
	}
	planned, err := planRoot(r.Root, vars)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(p.Roots, planned.sameRelease); i >= 0 {
		return fmt.Errorf("its release %s in namespace %s is root %s's too: give one of them a release of its own",
			planned.Release, planned.ReleaseNamespace, p.Roots[i].Name)
	}
	planned.Name, planned.DependsOn = r.label, r.DependsOn
	p.Roots = append(p.Roots, planned)
	return nil
}

// sameRelease reports whether r and other are Helm roots of one release: the same name in the same namespace, which
// Helm holds one revision history for.
func (r PlannedRoot) sameRelease(other PlannedRoot) bool {
	return r.Kind == Helm && other.Kind == Helm && r.Release == other.Release && r.ReleaseNamespace == other.ReleaseNamespace
}

// planTerraform expands one Terraform root's variables, in its path, its vars and the values of its env, and checks
// its path.
func planTerraform(r code.Root, vars map[string]string) (TerraformRoot, error) {
	dir, err := repoPath(r.Path, vars)
	if err != nil {
		return TerraformRoot{}, err
	}
	p := TerraformRoot{Name: r.Name, DependsOn: r.DependsOn, Path: dir}
	for name, value := range r.Terraform.Vars {
		expanded, err := code.Expand(value, vars)
		if err != nil {
			return TerraformRoot{}, fmt.Errorf("var %s: %w", name, err)
		}
		if p.Vars == nil {
			p.Vars = map[string]string{}
		}
		p.Vars[name] = expanded
	}
	for name, value := range r.Terraform.Env {
		if value.SecretID == nil {
			if value.Value, err = code.Expand(value.Value, vars); err != nil {
				return TerraformRoot{}, fmt.Errorf("env %s: %w", name, err)
			}
		}
		if p.Env == nil {
			p.Env = map[string]code.EnvValue{}
		}
		p.Env[name] = value
	}
	return p, nil
}

// servedRoot is a root a target delivers, and what an error names it by: its name, or its place in the file's list.
type servedRoot struct {
	code.Root
	label string
}

// rootsOf is the roots target delivers: every root that doesn't name other targets, in roots' order, each labelled by
// its name, or by its place in a file that names none. None of them waits for a root target doesn't deliver.
func rootsOf(roots []code.Root, target code.Target) []servedRoot {
	var out []servedRoot
	left := map[string]bool{}
	for i, r := range roots {
		switch {
		case !r.DeliveredTo(target.Name) && (r.Name != "" || !target.EveryRoot):
			left[r.Name] = true
		case target.EveryRoot && r.Name != "":
			out = append(out, servedRoot{Root: r, label: r.Name})
		default:
			out = append(out, servedRoot{Root: r, label: strconv.Itoa(i + 1)})
		}
	}
	for i := range out {
		out[i].DependsOn = slices.DeleteFunc(slices.Clone(out[i].DependsOn), func(name string) bool { return left[name] })
	}
	return out
}

// variables are the values of the Variables a delivery of c to target expands, but ${namespace}: a tag's delivery
// has ${tag} and no branch's, and a branch's the reverse.
func variables(target code.Target, c Context) map[string]string {
	vars := map[string]string{"environment": target.Name, "target": target.Name}
	if c.Tag != "" {
		vars["tag"] = c.Tag
	}
	if c.Branch != "" {
		vars["branch"], vars["branch.slug"] = c.Branch, Slug(c.Branch)
	}
	if c.Commit != "" {
		vars["commit"], vars["commit.short"] = c.Commit, c.Commit[:min(7, len(c.Commit))]
	}
	if c.Repository != "" {
		vars["repository"] = c.Repository
	}
	if c.Organization != "" {
		vars["organization"] = c.Organization
	}
	return vars
}

// URLFor is where target's environment of c's branch, in namespace, answers: target's URL with its variables
// expanded, or empty when target has none. One that names a variable c lacks, or that isn't an http or https address
// with a host once expanded, is ErrInvalid.
func URLFor(target code.Target, c Context, namespace string) (string, error) {
	if target.URL == "" {
		return "", nil
	}
	vars := variables(target, c)
	vars["namespace"] = namespace
	s, err := code.Expand(target.URL, vars)
	if err != nil {
		return "", fmt.Errorf("%w: target %s's URL: %w", ErrInvalid, target.Name, err)
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("%w: target %s's URL %q is not an http or https address", ErrInvalid, target.Name, s)
	}
	return s, nil
}

// planRoot expands one root's variables and checks its path and, for a chart, its release (planHelm). A chart that
// isn't the commit's has no path.
func planRoot(r code.Root, vars map[string]string) (PlannedRoot, error) {
	p := PlannedRoot{Kind: Manifests, Substitute: r.Substitute, Adopt: r.Adopt}
	var err error
	if r.Helm == nil || r.Helm.Chart == "" {
		if p.Path, err = repoPath(r.Path, vars); err != nil {
			return PlannedRoot{}, err
		}
	}
	switch {
	case r.Kustomize != nil:
		p.Kind = Kustomize
	case r.Helm != nil:
		return planHelm(r, p, vars)
	}
	return p, nil
}

// planHelm plans p, Helm root r with its path planned: its chart, its release, the root's own name for a chart that
// isn't the commit's unless it names one, the release's namespace, values files and values, with vars expanded.
func planHelm(r code.Root, p PlannedRoot, vars map[string]string) (PlannedRoot, error) {
	p.Kind, p.CreateNamespace, p.Timeout = Helm, r.Helm.CreateNamespace, r.Helm.Timeout
	p.Chart, p.Repository, p.Version = r.Helm.Chart, r.Helm.Repository, r.Helm.Version
	if p.Timeout == 0 {
		p.Timeout = code.DefaultHelmTimeout
	}
	unnamed := path.Base(p.Path)
	if p.Chart != "" {
		unnamed = r.Name
	}
	var err error
	if p.Release, err = release(r.Helm.Release, unnamed, vars); err != nil {
		return PlannedRoot{}, err
	}
	if p.ReleaseNamespace, err = releaseNamespace(r.Helm.Namespace, vars); err != nil {
		return PlannedRoot{}, err
	}
	for _, f := range r.Helm.ValuesFiles {
		file, err := repoPath(path.Join(r.Path, f), vars)
		if err != nil {
			return PlannedRoot{}, fmt.Errorf("values file %s: %w", f, err)
		}
		p.ValuesFiles = append(p.ValuesFiles, file)
	}
	if len(r.Helm.Values) == 0 {
		return p, nil
	}
	values, err := expandValues(r.Helm.Values, vars, "values")
	if err != nil {
		return PlannedRoot{}, err
	}
	p.Values, _ = values.(map[string]any) // expandValues keeps a map a map
	return p, nil
}

// repoPath expands p's variables and cleans it, refusing a path that leaves the repository or is its root.
func repoPath(p string, vars map[string]string) (string, error) {
	expanded, err := code.Expand(p, vars)
	if err != nil {
		return "", fmt.Errorf("path %s: %w", p, err)
	}
	clean := path.Clean(expanded)
	if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q must name a directory inside the repository", expanded)
	}
	return clean, nil
}

// release is a chart's release: name with its variables expanded, or unnamed without one.
func release(name, unnamed string, vars map[string]string) (string, error) {
	if name == "" {
		name = unnamed
	} else {
		var err error
		if name, err = code.Expand(name, vars); err != nil {
			return "", fmt.Errorf("release: %w", err)
		}
	}
	if len(name) > 53 || !releaseName.MatchString(name) {
		return "", fmt.Errorf("release %q: at most 53 lowercase letters, digits, '-' and '.'", name)
	}
	return name, nil
}

// releaseNamespace is a chart's release's namespace: name with its variables expanded, or the environment's without
// one.
func releaseNamespace(name string, vars map[string]string) (string, error) {
	if name == "" {
		return vars["namespace"], nil
	}
	namespace, err := code.Expand(name, vars)
	if err != nil {
		return "", fmt.Errorf("namespace: %w", err)
	}
	if !dnsLabelPattern.MatchString(namespace) {
		return "", fmt.Errorf("namespace %q is not a DNS label: 1 to 63 lowercase letters, digits and '-'", namespace)
	}
	return namespace, nil
}

// expandValues expands the variables in every string under v, a value a YAML mapping decoded to; at names v in an
// error, as a path of keys and indexes.
func expandValues(v any, vars map[string]string, at string) (any, error) {
	switch v := v.(type) {
	case string:
		s, err := code.Expand(v, vars)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		return s, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			x, err := expandValues(e, vars, at+"."+k)
			if err != nil {
				return nil, err
			}
			out[k] = x
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			x, err := expandValues(e, vars, fmt.Sprintf("%s[%d]", at, i))
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		return out, nil
	default:
		return v, nil
	}
}
