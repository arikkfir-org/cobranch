package code

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/reviewers"
)

// SettingsError is a SettingsFile that doesn't parse, naming the line at fault, as a push into the default branch that
// brings it is refused; File names another file, when one does.
type SettingsError struct {
	File    string
	Line    int
	Message string
}

func (e *SettingsError) Error() string {
	file := cmp.Or(e.File, git.SettingsFile)
	if e.Line == 0 {
		return fmt.Sprintf("/%s: %s", file, e.Message)
	}
	return fmt.Sprintf("/%s: line %d: %s", file, e.Line, e.Message)
}

// Settings are what a SettingsFile says: of the repository, read from the default branch's only; the branches' merge
// requirements, read from the default branch's only; the jobs, read from the file at the tip an event happened on; the
// delivery, whose targets are read from the default branch's and roots from the tip being delivered; the repository's
// agents and reviewers, read from the default branch's only; and its archive policy, read from the default branch's
// only. The JSON a store keeps of them leaves the merge requirements out, which it keeps on their own.
type Settings struct {
	Repository jobs.RepositorySettings `json:"repository"`
	Branches   []git.Requirements      `json:"-"`
	// Jobs are by name.
	Jobs     []jobs.Job       `json:"jobs"`
	Delivery DeliverySettings `json:"delivery"`
	// Agents are by name.
	Agents []agents.Declared `json:"agents"`
	// Reviewers are in the file's order; absent from the JSON of a file a store kept before Cobranch read them, which
	// the store reads as none.
	Reviewers []reviewers.Declared `json:"reviewers"`
	// Archive is absent from the JSON of a file a store kept before Cobranch read it, which the store reads as the
	// default.
	Archive ArchivePolicy `json:"archive"`
	// retiredAI is the line of the first ai a branch's requirements state, 0 without one: MainRefusal.
	retiredAI int
}

// MainRefusal is why the settings refuse the push that brings them into the default branch though they parse: a
// branch's requirements that state ai, the built-in reviewer's approval, which Cobranch no longer has. nil otherwise.
func (s Settings) MainRefusal() *SettingsError {
	if s.retiredAI == 0 {
		return nil
	}
	return &SettingsError{Line: s.retiredAI, Message: "reviews takes no ai any more: Cobranch has no built-in reviewer. Name the people and agents whose approval a merge needs under reviews.reviewers, by their usernames"}
}

// SettingsKeys are the top-level keys a SettingsFile may have, each read by ParseSettings. A key that configures
// something new joins them.
var SettingsKeys = []string{"repository", "branches", "jobs", "delivery", "agents", "reviewers", "archive"}

// ParseSettings reads a SettingsFile, or answers a *SettingsError naming the line at fault: its top-level keys are
// SettingsKeys, and every key under them is checked, so a misspelt key, requirement or trigger refuses the file rather
// than requiring or running nothing. An empty file says nothing: the repository's defaults, no requirements, no jobs,
// no delivery, no agents, no reviewers and the default archive policy. Its aliases and merge keys (<<) read as the
// blocks they name, written out.
func ParseSettings(content []byte) (Settings, error) {
	return ParseSettingsWithin(content, 0)
}

// ParseSettingsWithin is ParseSettings in an installation that keeps no artifact longer than maxArtifactRetention: a
// job that asks for longer refuses the file. 0 keeps them as long as a job asks.
func ParseSettingsWithin(content []byte, maxArtifactRetention time.Duration) (Settings, error) {
	out := Settings{Repository: jobs.DefaultRepositorySettings, Jobs: []jobs.Job{}, Agents: []agents.Declared{}, Reviewers: []reviewers.Declared{},
		Archive: DefaultArchivePolicy()}
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(content))
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return out, nil
	} else if err != nil {
		return Settings{}, yamlError(err)
	}
	if len(doc.Content) == 0 || isNull(doc.Content[0]) {
		return out, nil
	}
	root, err := (&aliases{inside: map[*yaml.Node]bool{}}).expand(doc.Content[0])
	if err != nil {
		return Settings{}, err
	}
	if root.Kind != yaml.MappingNode {
		return Settings{}, &SettingsError{Line: root.Line, Message: "the settings must be a mapping"}
	}
	if err := onlyKeys(root, "the settings", SettingsKeys...); err != nil {
		return Settings{}, err
	}
	if out.Repository, err = repositorySettings(valueOf(root, "repository")); err != nil {
		return Settings{}, err
	}
	if out.Branches, err = branchesRequirements(valueOf(root, "branches")); err != nil {
		return Settings{}, err
	}
	if out.Jobs, err = parseJobs(valueOf(root, "jobs")); err != nil {
		return Settings{}, err
	}
	if err := retentionsWithin(valueOf(root, "jobs"), out.Jobs, maxArtifactRetention); err != nil {
		return Settings{}, err
	}
	if out.Delivery, err = parseDelivery(valueOf(root, "delivery")); err != nil {
		return Settings{}, err
	}
	if err := resolveArtifacts(valueOf(root, "delivery"), out.Delivery.Roots, out.Jobs); err != nil {
		return Settings{}, err
	}
	if err := distinctPrefixes(valueOf(root, "delivery"), out.Delivery.Roots); err != nil {
		return Settings{}, err
	}
	if out.Agents, err = parseAgents(valueOf(root, "agents")); err != nil {
		return Settings{}, err
	}
	if out.Reviewers, err = parseReviewers(valueOf(root, "reviewers")); err != nil {
		return Settings{}, err
	}
	if out.Archive, err = parseArchive(valueOf(root, "archive")); err != nil {
		return Settings{}, err
	}
	out.retiredAI = retiredAILine(root)
	return out, nil
}

// branchesRequirements reads the merge requirements under branches, one per branch it names, in the order it names
// them.
func branchesRequirements(branches *yaml.Node) ([]git.Requirements, error) {
	if branches == nil || isNull(branches) {
		return nil, nil
	}
	if branches.Kind != yaml.MappingNode {
		return nil, &SettingsError{Line: branches.Line, Message: "branches must map branch names to their settings"}
	}
	if err := uniqueKeys(branches, "branches"); err != nil {
		return nil, err
	}
	var out []git.Requirements
	for i := 0; i+1 < len(branches.Content); i += 2 {
		key, value := branches.Content[i], branches.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Value == "" {
			return nil, &SettingsError{Line: key.Line, Message: "a branch's name must be a string"}
		}
		r, err := branchRequirements(key.Value, value)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// branchRequirements reads one branch's settings under branches: requires, with its annotations, reviews,
// linearHistory, which the default branch doesn't take, mergeQueue, which only it does, resolvedThreads, true unless
// it says false, and linkedIssue, false unless it says true.
func branchRequirements(branch string, node *yaml.Node) (git.Requirements, error) {
	r := git.Requirements{Branch: branch, ResolvedThreads: true}
	if isNull(node) {
		return r, nil
	}
	if err := onlyKeys(node, branch+"'s settings", "requires"); err != nil {
		return r, err
	}
	requires := valueOf(node, "requires")
	if requires == nil || isNull(requires) {
		return r, nil
	}
	if err := onlyKeys(requires, "requires", "annotations", "linearHistory", "reviews", "mergeQueue", "resolvedThreads", "linkedIssue"); err != nil {
		return r, err
	}
	if n := valueOf(requires, "annotations"); n != nil && !isNull(n) {
		names, err := annotationNames(n)
		if err != nil {
			return r, err
		}
		r.Annotations = names
	}
	if n := valueOf(requires, "reviews"); n != nil && !isNull(n) {
		reviews, err := reviewRequirements(n)
		if err != nil {
			return r, err
		}
		r.Reviews = &reviews
	}
	if err := decodeBool(requires, "resolvedThreads", &r.ResolvedThreads); err != nil {
		return r, err
	}
	if err := decodeBool(requires, "linkedIssue", &r.LinkedIssue); err != nil {
		return r, err
	}
	return r, mergeWays(&r, requires)
}

// decodeBool reads the true or false that node has under key into value, which stays as it is when the key is missing
// or null.
func decodeBool(node *yaml.Node, key string, value *bool) error {
	n := valueOf(node, key)
	if n == nil || isNull(n) {
		return nil
	}
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || n.Decode(value) != nil {
		return &SettingsError{Line: n.Line, Message: key + " must be true or false"}
	}
	return nil
}

// mergeWays reads into r how merges into its branch must come, as requires says: linearHistory, for any branch but
// the default one, whose merge queue lands merge commits, and mergeQueue, the timeout of the default branch's queue.
func mergeWays(r *git.Requirements, requires *yaml.Node) error {
	if n := valueOf(requires, "linearHistory"); n != nil && !isNull(n) {
		if r.Branch == git.DefaultBranch {
			return &SettingsError{Line: n.Line, Message: r.Branch + " takes no linearHistory: every merge into it goes through its merge queue, which lands merge commits"}
		}
		if err := decodeBool(requires, "linearHistory", &r.LinearHistory); err != nil {
			return err
		}
	}
	if n := valueOf(requires, "mergeQueue"); n != nil && !isNull(n) {
		timeout, err := queueTimeoutOf(r.Branch, n)
		if err != nil {
			return err
		}
		r.MergeQueue = &git.MergeQueue{Timeout: timeout}
	}
	return nil
}

// queueTimeoutOf reads how long a candidate of the default branch's merge queue may take: a mapping that may set
// timeout, from git.MinQueueTimeout to git.MaxQueueTimeout. true, which turned the queue on before every repository
// had one, still parses, so that a file written then keeps working; false is refused, since nothing turns it off.
func queueTimeoutOf(branch string, node *yaml.Node) (time.Duration, error) {
	const message = "mergeQueue must be a mapping such as {timeout: 2h}"
	var on bool
	switch {
	case branch != git.DefaultBranch:
		return 0, &SettingsError{Line: node.Line, Message: "only " + git.DefaultBranch + " takes mergeQueue: it is the branch every other merges into"}
	case node.Kind == yaml.ScalarNode && node.Tag == "!!bool" && node.Decode(&on) == nil && on:
		return git.DefaultQueueTimeout, nil
	case node.Kind == yaml.ScalarNode && node.Tag == "!!bool":
		return 0, &SettingsError{Line: node.Line, Message: "mergeQueue can't be false: every merge into " + branch + " goes through its merge queue"}
	case node.Kind != yaml.MappingNode:
		return 0, &SettingsError{Line: node.Line, Message: message}
	}
	if err := onlyKeys(node, "mergeQueue", "timeout"); err != nil {
		return 0, err
	}
	n := valueOf(node, "timeout")
	if n == nil || isNull(n) {
		return git.DefaultQueueTimeout, nil
	}
	const timeoutMessage = "mergeQueue's timeout must be a duration such as 30m or 2h, from 1m to 24h"
	s, err := stringOf(n, timeoutMessage)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < git.MinQueueTimeout || d > git.MaxQueueTimeout {
		return 0, &SettingsError{Line: n.Line, Message: timeoutMessage}
	}
	return d, nil
}

// reviewRequirements reads the reviews a branch requires: approvals, from 0 to git.MaxApprovals, and reviewers, the
// people and agents whose own approval is required, by username, each once. A name that isn't a username parses, since
// a file named agents by their names before they had usernames, and blocks the branches it guards, saying nobody holds
// it. A block that states neither requires one approval, and
// one that states reviewers alone none beyond theirs. ai, which named the built-in reviewer Cobranch no longer has,
// is taken and ignored, so that a branch made before keeps its jobs; main's file that states it refuses the push that
// brings it (Settings.MainRefusal).
func reviewRequirements(node *yaml.Node) (git.ReviewRequirements, error) {
	out := git.ReviewRequirements{Approvals: 1}
	if err := onlyKeys(node, "reviews", "approvals", "reviewers", "ai"); err != nil {
		return out, err
	}
	if n := valueOf(node, "reviewers"); n != nil && !isNull(n) {
		names, err := distinctList(n, "reviewers", "reviewers must be a list of usernames, of people or agents", validReviewerName)
		if err != nil {
			return out, err
		}
		if len(names) > git.MaxRequiredReviewers {
			return out, &SettingsError{Line: n.Line, Message: fmt.Sprintf("reviewers names at most %d people and agents", git.MaxRequiredReviewers)}
		}
		out.Reviewers, out.Approvals = names, 0
	}
	if n := valueOf(node, "approvals"); n != nil && !isNull(n) {
		var approvals int
		if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || n.Decode(&approvals) != nil || approvals < 0 || approvals > git.MaxApprovals {
			return out, &SettingsError{Line: n.Line, Message: fmt.Sprintf("approvals must be a whole number from 0 to %d", git.MaxApprovals)}
		}
		out.Approvals = approvals
	}
	return out, nil
}

// validReviewerName reports whether name may name a required reviewer: 1 to agents.MaxName characters, not only spaces.
func validReviewerName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= agents.MaxName
}

// retiredAILine is the line of the first ai under a branch's requires.reviews in the settings' root, 0 without one.
func retiredAILine(root *yaml.Node) int {
	branches := valueOf(root, "branches")
	if branches == nil || branches.Kind != yaml.MappingNode {
		return 0
	}
	for i := 1; i < len(branches.Content); i += 2 {
		reviews := pathOf(branches.Content[i], "requires", "reviews")
		if reviews == nil || reviews.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(reviews.Content); j += 2 {
			if reviews.Content[j].Value == "ai" {
				return reviews.Content[j].Line
			}
		}
	}
	return 0
}

// pathOf is the value under keys in turn below node, nil where a mapping lacks one.
func pathOf(node *yaml.Node, keys ...string) *yaml.Node {
	for _, key := range keys {
		if node == nil || node.Kind != yaml.MappingNode {
			return nil
		}
		node = valueOf(node, key)
	}
	return node
}

// annotationNames reads a list of annotations' names, each once.
func annotationNames(node *yaml.Node) ([]string, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, &SettingsError{Line: node.Line, Message: "annotations must be a list of names"}
	}
	names := make([]string, 0, len(node.Content))
	for _, n := range node.Content {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || ValidateAnnotationName(n.Value) != nil {
			return nil, &SettingsError{Line: n.Line, Message: "annotations must be a list of names: 1 to 100 lowercase letters, digits, '-', '_', '.' and '/', starting with a letter or digit"}
		}
		if slices.Contains(names, n.Value) {
			return nil, &SettingsError{Line: n.Line, Message: "annotation " + n.Value + " is required twice"}
		}
		names = append(names, n.Value)
	}
	return names, nil
}

// onlyKeys checks that node is a mapping of no other keys than allowed, each once; what names it in the message.
func onlyKeys(node *yaml.Node, what string, allowedKeys ...string) error {
	if node.Kind != yaml.MappingNode {
		return &SettingsError{Line: node.Line, Message: what + " must be a mapping"}
	}
	for i := 0; i < len(node.Content); i += 2 {
		if key := node.Content[i]; !slices.Contains(allowedKeys, key.Value) {
			return &SettingsError{Line: key.Line, Message: fmt.Sprintf("%s takes no %q", what, key.Value)}
		}
	}
	return uniqueKeys(node, what)
}

// uniqueKeys checks that mapping node names each key once, as YAML requires; what names it in the message.
func uniqueKeys(node *yaml.Node, what string) error {
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if seen[key.Value] {
			return &SettingsError{Line: key.Line, Message: fmt.Sprintf("%s names %q twice", what, key.Value)}
		}
		seen[key.Value] = true
	}
	return nil
}

// valueOf is the value of key in mapping node, or nil without one.
func valueOf(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// keyOf is the node of key in mapping node, where its line is; nil when node has none.
func keyOf(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i]
		}
	}
	return nil
}

// isNull reports whether node is YAML's null: empty, ~ or null.
func isNull(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.Tag == "!!null"
}

// maxAliasedNodes is the most nodes a SettingsFile's aliases may copy in, so that aliases of aliases can't make a
// small file a huge one.
const maxAliasedNodes = 100_000

// aliases expands the aliases of one SettingsFile, since the checks of its keys walk its nodes and YAML's parser leaves
// an alias as a node that points at the block it names: copiedCount counts the nodes copied in so far, inside holds
// the blocks being copied, and aliasLine is the outermost alias's line.
type aliases struct {
	copiedCount int
	inside      map[*yaml.Node]bool
	aliasLine   int
}

// expand is node with each alias replaced by a copy of the block it names, which stands at the alias's line while what
// it holds keeps the lines it is written on, and each mapping's merge keys (<<) read as YAML reads them (merged). It
// refuses an alias inside the block it names, and aliases that copy in more than maxAliasedNodes nodes.
func (a *aliases) expand(node *yaml.Node) (*yaml.Node, error) {
	if len(a.inside) > 0 {
		if a.copiedCount++; a.copiedCount > maxAliasedNodes {
			return nil, &SettingsError{Line: a.aliasLine, Message: fmt.Sprintf("aliases expand to more than %d nodes", maxAliasedNodes)}
		}
	}
	if node.Kind == yaml.AliasNode {
		if a.inside[node.Alias] {
			return nil, &SettingsError{Line: node.Line, Message: "alias *" + node.Value + " is inside the block it names"}
		}
		if len(a.inside) == 0 {
			a.aliasLine = node.Line
		}
		a.inside[node.Alias] = true
		out, err := a.expand(node.Alias)
		delete(a.inside, node.Alias)
		if err != nil {
			return nil, err
		}
		out.Line, out.Column = node.Line, node.Column
		return out, nil
	}
	out := *node
	out.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		var err error
		if out.Content[i], err = a.expand(child); err != nil {
			return nil, err
		}
	}
	if out.Kind == yaml.MappingNode {
		return merged(&out)
	}
	return &out, nil
}

// merged is mapping node with its merge keys (<<) read as YAML reads them: each stands for the keys of the mapping, or
// of each mapping of the list, it names that node doesn't name itself, an earlier mapping's over a later one's.
func merged(node *yaml.Node) (*yaml.Node, error) {
	named := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Tag != "!!merge" {
			named[node.Content[i].Value] = true
		}
	}
	content := make([]*yaml.Node, 0, len(node.Content))
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Tag != "!!merge" {
			content = append(content, key, value)
			continue
		}
		sources := []*yaml.Node{value}
		if value.Kind == yaml.SequenceNode {
			sources = value.Content
		}
		for _, source := range sources {
			if source.Kind != yaml.MappingNode {
				return nil, &SettingsError{Line: source.Line, Message: "<< merges a mapping, or a list of mappings"}
			}
			for j := 0; j+1 < len(source.Content); j += 2 {
				if k := source.Content[j]; !named[k.Value] {
					named[k.Value] = true
					content = append(content, k, source.Content[j+1])
				}
			}
		}
	}
	node.Content = content
	return node, nil
}

// yamlLine is how the YAML parser names the line of a syntax error.
var yamlLine = regexp.MustCompile(`^yaml: line (\d+): (.*)$`)

// yamlError is a YAML syntax error as a *SettingsError, with the line the parser names.
func yamlError(err error) error {
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		line, _ := strconv.Atoi(m[1]) // the pattern matched digits
		return &SettingsError{Line: line, Message: m[2]}
	}
	return &SettingsError{Message: strings.TrimPrefix(err.Error(), "yaml: ")}
}
