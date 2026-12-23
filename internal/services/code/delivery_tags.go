package code

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// environmentRefs reads into t what the environment named name delivers, from node: the branches its patterns match,
// or, under tags, the tags, with the one branch that must reach a tag's commit under reachableFrom. An environment
// delivers one or the other, so what it runs has one source.
func environmentRefs(name string, node *yaml.Node, t *Target) error {
	branches, tags, reachable := valueOf(node, "branches"), valueOf(node, "tags"), valueOf(node, "reachableFrom")
	var err error
	switch {
	case branches != nil && tags != nil:
		return &SettingsError{Line: keyOf(node, "tags").Line, Message: name + " names branches and tags: an environment delivers one or the other"}
	case branches == nil && tags == nil:
		return &SettingsError{Line: node.Line, Message: name + " needs branches, or tags"}
	case tags == nil && reachable != nil:
		return &SettingsError{Line: keyOf(node, "reachableFrom").Line, Message: name + " delivers branches, and reachableFrom is for an environment that delivers tags"}
	case tags == nil:
		t.Branches, err = patternList(branches, "branches", "branches must list one or more branch patterns")
		return err
	}
	if t.Tags, err = patternList(tags, "tags", "tags must list one or more tag patterns"); err != nil || reachable == nil {
		return err
	}
	const message = "reachableFrom names one branch, such as main: a tag is delivered only when that branch reaches its commit"
	if t.ReachableFrom, err = stringOf(reachable, message); err != nil {
		return err
	}
	if t.ReachableFrom == "" || strings.ContainsAny(t.ReachableFrom, "*?!") {
		return &SettingsError{Line: reachable.Line, Message: message}
	}
	return nil
}

// branchVariables are the Variables only a branch's delivery sets.
var branchVariables = []string{"branch", "branch.slug"}

// checkPlaceOfTags refuses a namespace or a URL that names a branch's variable in t, an environment that delivers
// tags, read from node: it has no branch.
func checkPlaceOfTags(name string, node *yaml.Node, t Target) error {
	if len(t.Tags) == 0 {
		return nil
	}
	kubernetes := valueOf(node, "kubernetes")
	if kubernetes == nil || isNull(kubernetes) {
		return nil
	}
	for _, key := range []string{"namespace", "url"} {
		if n := valueOf(kubernetes, key); n != nil {
			if used := usedVariable(n, branchVariables); used != nil {
				return &SettingsError{Line: used.Line, Message: fmt.Sprintf("%s delivers tags, so its %s takes no ${branch} or ${branch.slug}", name, key)}
			}
		}
	}
	return nil
}

// checkRefVariables checks the variables of a ref that d's roots, which node declares by kind and name, use: ${tag}
// only in a root that lists its environments, each one that delivers tags, and ${branch} and ${branch.slug} in none
// that an environment of tags delivers. A delivery would otherwise fail on a variable it has no value for.
func checkRefVariables(node *yaml.Node, d DeliverySettings) error {
	ofTags := func(name string) bool {
		return slices.ContainsFunc(d.Targets, func(t Target) bool { return t.Name == name && len(t.Tags) > 0 })
	}
	for _, r := range d.Roots {
		declared := valueOf(valueOf(node, rootKind(r)), r.Name)
		if used := usedVariable(declared, []string{"tag"}); used != nil && (len(r.Targets) == 0 || !allOf(r.Targets, ofTags)) {
			return &SettingsError{Line: used.Line, Message: r.Name + " uses ${tag}, which only a tag's delivery sets: list, under its environments, the ones that deliver tags"}
		}
		used := usedVariable(declared, branchVariables)
		if used == nil {
			continue
		}
		for _, t := range d.Targets {
			if len(t.Tags) > 0 && r.DeliveredTo(t.Name) {
				return &SettingsError{Line: used.Line, Message: fmt.Sprintf("%s uses ${branch} or ${branch.slug}, which a tag's delivery doesn't set, and %s delivers tags: keep the root from it with its environments", r.Name, t.Name)}
			}
		}
	}
	return nil
}

// allOf reports whether accepts takes every one of names.
func allOf(names []string, accepts func(string) bool) bool {
	return !slices.ContainsFunc(names, func(name string) bool { return !accepts(name) })
}

// rootKind is the key of roots that declares r.
func rootKind(r Root) string {
	switch {
	case r.Terraform != nil:
		return "terraform"
	case r.Image != nil:
		return "image"
	case r.Bucket != nil:
		return "bucket"
	case r.Helm != nil:
		return "helm"
	case r.Kustomize != nil:
		return "kustomize"
	}
	return "manifests"
}

// usedVariable finds the first string under node that names one of names as ${name}; nil when none does.
func usedVariable(node *yaml.Node, names []string) *yaml.Node {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.ScalarNode {
		for _, m := range variablePattern.FindAllStringSubmatch(node.Value, -1) {
			if !strings.HasPrefix(m[0], "$$") && slices.Contains(names, m[1]) {
				return node
			}
		}
		return nil
	}
	for _, child := range node.Content {
		if used := usedVariable(child, names); used != nil {
			return used
		}
	}
	return nil
}

// DeliveryRef is the ref a delivery runs for: the branch's, or the tag's for an environment that delivers tags and
// has no branch; empty with neither. Its pods' subject and its ID token name it.
func DeliveryRef(branch, tag string) string {
	switch {
	case branch != "":
		return "refs/heads/" + branch
	case tag != "":
		return "refs/tags/" + tag
	}
	return ""
}
