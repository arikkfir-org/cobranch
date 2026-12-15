package code

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/reviewers"
)

// parseReviewers reads the reviewers key of a SettingsFile: the repository's reviewers, in the file's order, each naming
// an agent by its username, the repository's own or the organization's, and the pushes it reviews. Only the default branch's file
// defines them, but every branch's must parse, so a branch that breaks the key can't merge it.
func parseReviewers(node *yaml.Node) ([]reviewers.Declared, error) {
	out := []reviewers.Declared{}
	if node == nil || isNull(node) {
		return out, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, &SettingsError{Line: node.Line, Message: "reviewers must be a list of reviewers, each naming its agent, such as - agent: security"}
	}
	for _, n := range node.Content {
		d, err := parseReviewer(n)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// reviewerKeys are the keys of one reviewer under reviewers.
var reviewerKeys = []string{"agent", "branches", "paths", "instructions", "include", "maxDiffLines"}

// parseReviewer reads one reviewer under reviewers and checks it as reviewers.Validate does, naming the line of the
// field at fault.
func parseReviewer(node *yaml.Node) (reviewers.Declared, error) {
	if node.Kind != yaml.MappingNode {
		return reviewers.Declared{}, &SettingsError{Line: node.Line, Message: "a reviewer must be a mapping that names its agent, such as agent: security"}
	}
	if err := onlyKeys(node, "a reviewer", reviewerKeys...); err != nil {
		return reviewers.Declared{}, err
	}
	agent := valueOf(node, "agent")
	if agent == nil || isNull(agent) {
		return reviewers.Declared{}, &SettingsError{Line: node.Line, Message: "a reviewer names its agent, such as agent: security"}
	}
	in, err := reviewerFields(node)
	if err != nil {
		return reviewers.Declared{}, err
	}
	if in.Agent, err = stringOf(agent, "agent must be the username of an agent of the repository or the organization"); err != nil {
		return reviewers.Declared{}, err
	}
	in, err = reviewers.Validate(reviewers.LevelRepository, in)
	var verr *orgs.ValidationError
	if errors.As(err, &verr) {
		at := node.Line
		if n := valueOf(node, verr.Field); n != nil {
			at = n.Line
		}
		return reviewers.Declared{}, &SettingsError{Line: at, Message: "reviewer " + in.Agent + ": " + verr.Message}
	}
	if err != nil {
		return reviewers.Declared{}, fmt.Errorf("checking reviewer %s: %w", in.Agent, err)
	}
	return reviewers.Declared{Agent: in.Agent, Rules: in.Rules, Line: node.Line}, nil
}

// reviewerFields reads the fields of one reviewer under reviewers but its agent, as written, for the domain to check.
func reviewerFields(node *yaml.Node) (reviewers.Input, error) {
	var in reviewers.Input
	if err := reviewerLists(node, &in); err != nil {
		return in, err
	}
	if n := valueOf(node, "instructions"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
			return in, &SettingsError{Line: n.Line, Message: "instructions must be text"}
		}
		in.Instructions = n.Value
	}
	if n := valueOf(node, "maxDiffLines"); n != nil && !isNull(n) {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&in.MaxDiffLines) != nil || in.MaxDiffLines < 1 {
			return in, &SettingsError{Line: n.Line, Message: fmt.Sprintf("maxDiffLines must be a whole number from 1 to %d", reviewers.MaxDiffLines)}
		}
	}
	return in, nil
}

// reviewerLists reads one reviewer's lists into in: its branches' and paths' patterns, and the files it includes.
func reviewerLists(node *yaml.Node, in *reviewers.Input) error {
	var err error
	for _, f := range []struct {
		key, message string
		into         *[]string
	}{
		{"branches", "branches must be a list of branches' names or patterns such as release/*", &in.Branches},
		{"paths", "paths must be a list of paths from the root, or their patterns such as docs/**/*.md", &in.Paths},
	} {
		if n := valueOf(node, f.key); n != nil && !isNull(n) {
			if *f.into, err = patternList(n, f.key, f.message); err != nil {
				return err
			}
		}
	}
	if n := valueOf(node, "include"); n != nil && !isNull(n) && (n.Kind != yaml.SequenceNode || len(n.Content) != 0) {
		if in.Include, err = distinctList(n, "include", "include must be a list of paths from the root, or their patterns such as docs/**/*.md", anyText); err != nil {
			return err
		}
	}
	return nil
}
