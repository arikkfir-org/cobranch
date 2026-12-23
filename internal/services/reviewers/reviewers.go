// Package reviewers holds the reviewers an organization and its repositories define: each an agent of theirs, the
// pushes it reviews, picked by repository, branch and path patterns and anti-patterns, and instructions of its own for
// those reviews (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "Defining
// reviewers"). Cobranch ships no reviewer: an organization keeps its own in its settings, and a repository declares its
// own under reviewers in main's /cobranch.yaml.
package reviewers

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/jobs"
)

// Limits of what a reviewer holds.
const (
	// MaxInstructions is the most characters of instructions a reviewer adds to its agent's own.
	MaxInstructions = 20000
	// MaxIncludes is the most paths, or patterns of paths, of main's files a reviewer reads as instructions.
	MaxIncludes = 20
	// MaxIncludeBytes is the most bytes of main's files a review task reads as instructions, all its reviewers' together.
	MaxIncludeBytes = 256 << 10
	// MaxPatterns is the most patterns each of a reviewer's lists holds.
	MaxPatterns = 100
	// MaxPathPattern is the most bytes a path, or a pattern of paths, holds.
	MaxPathPattern = 4096
	// MaxDiffLines is the largest maxDiffLines a reviewer names: the most changed lines a review reads.
	MaxDiffLines = 20000
	// DefaultMaxDiffLines is the most changed lines a review reads when its reviewer names none.
	DefaultMaxDiffLines = 5000
)

// Level is where a reviewer is defined.
type Level string

// The levels.
const (
	// LevelOrganization is a reviewer of the organization's settings, which reviews in every repository its
	// repositories take.
	LevelOrganization Level = "organization"
	// LevelRepository is a reviewer main's /cobranch.yaml declares, which reviews in its repository alone.
	LevelRepository Level = "repository"
)

// everything is a pattern list that takes every name, a list's default.
var everything = []string{"**"}

// Rules are which pushes a reviewer reviews and what it adds to its agent's instructions for them. Repositories, Branches
// and Paths are pattern lists read as jobs' branches are (jobs.MatchList): a pattern that starts with ! excludes what the
// rest of it matches, and a list of exclusions alone starts from every name. Repositories are an organization
// reviewer's alone.
type Rules struct {
	Repositories []string `json:"repositories,omitempty"`
	Branches     []string `json:"branches"`
	// Paths pick the files of a change the reviewer reads: a push is reviewed when its branch's change against main
	// touches one of them, and its diff holds those alone.
	Paths        []string `json:"paths"`
	Instructions string   `json:"instructions"`
	// Include are the paths, or their patterns, of main's files the reviewer reads as instructions.
	Include      []string `json:"include"`
	MaxDiffLines int      `json:"maxDiffLines"`
}

// TakesRepository reports whether the rules take the repository of slug: an organization reviewer reviews only in the
// repositories its repositories take.
func (r Rules) TakesRepository(slug string) bool {
	return jobs.MatchList(r.Repositories, slug)
}

// TakesBranch reports whether the rules take pushes of the branch of name.
func (r Rules) TakesBranch(name string) bool {
	return jobs.MatchList(r.Branches, name)
}

// Reads reports whether the rules have their reviewer read the file at path of a change.
func (r Rules) Reads(path string) bool {
	return jobs.MatchList(r.Paths, path)
}

// TakesChange reports whether a change that touches paths has a file the rules read; nil paths, a change whose files
// aren't known, has.
func (r Rules) TakesChange(paths []string) bool {
	return paths == nil || slices.ContainsFunc(paths, r.Reads)
}

// Reviewer is one of an organization's reviewers: an agent of the organization's own, whether its approval is required
// wherever it reviews, and its rules. Takes are the slugs of the organization's live repositories its repositories take,
// which List and Get answer.
type Reviewer struct {
	ID       uuid.UUID
	OrgID    uuid.UUID
	Agent    agents.Principal
	Required bool
	Rules
	Takes []string
	// Version counts the reviewer's changes: its ETag.
	Version   int64
	CreatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedBy uuid.UUID
	UpdatedAt time.Time
}

// Declared is a reviewer main's /cobranch.yaml declares under reviewers: the agent it names, the repository's own of
// that name or else the organization's, its rules, and the line its entry starts on. The settings' JSON keeps it.
type Declared struct {
	Agent string `json:"agent"`
	Rules
	Line int `json:"line"`
}

// RepositoryReviewer is a reviewer of a repository's pushes, of either level: the organization's whose repositories
// take it, by ReviewerID, and those its main /cobranch.yaml declares, by Line. Agent is the agent AgentName names,
// nil when none has that name.
type RepositoryReviewer struct {
	Level      Level
	AgentName  string
	Agent      *agents.Principal
	Required   bool
	ReviewerID uuid.UUID
	Line       int
	Rules
}

// Input is what a manager sets of an organization's reviewer: the agent by name, one of the organization's own, whether
// it is required, and its rules. A list left out (nil) takes everything, maxDiffLines left out (0) is
// DefaultMaxDiffLines.
type Input struct {
	Agent    string
	Required bool
	Rules
}

// Patch is what a change of an organization's reviewer names; a field left out (nil) keeps its value.
type Patch struct {
	Agent        *string
	Required     *bool
	Repositories *[]string
	Branches     *[]string
	Paths        *[]string
	Instructions *string
	Include      *[]string
	MaxDiffLines *int
}

// Apply is r's input once p changes it.
func (p Patch) Apply(r Reviewer) Input {
	in := Input{Agent: cmp.Or(r.Agent.Username, r.Agent.DisplayName), Required: r.Required, Rules: r.Rules}
	set := func(to *[]string, from *[]string) {
		if from != nil {
			*to = *from
		}
	}
	set(&in.Repositories, p.Repositories)
	set(&in.Branches, p.Branches)
	set(&in.Paths, p.Paths)
	set(&in.Include, p.Include)
	if p.Agent != nil {
		in.Agent = *p.Agent
	}
	if p.Required != nil {
		in.Required = *p.Required
	}
	if p.Instructions != nil {
		in.Instructions = *p.Instructions
	}
	if p.MaxDiffLines != nil {
		in.MaxDiffLines = *p.MaxDiffLines
	}
	return in
}

// The domain's errors.
var (
	// ErrNotFound is a reviewer, an organization or a repository that isn't there, or that the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrChanged is a change that names a version of the reviewer it no longer is.
	ErrChanged = errors.New("the reviewer changed since it was read")
	// ErrNoSuchAgent is a reviewer naming no agent of the organization's own by its username.
	ErrNoSuchAgent = errors.New("no agent of the organization's own has this username")
)

// AnyVersion changes or deletes whichever version of a reviewer is there (If-Match: *).
const AnyVersion int64 = -1

// invalid is a validation error of field.
func invalid(field, message string) error {
	return &auth.ValidationError{Field: field, Code: "reviewer." + field + "_invalid", Message: message}
}

// Validate normalizes in for a reviewer of level, or refuses it, naming the field at fault: an agent's name of 1 to
// agents.MaxName characters; a repository reviewer neither required nor naming repositories; pattern lists of 1 to
// MaxPatterns distinct patterns, each a path of at most MaxPathPattern bytes from the root for paths and include, and
// at most MaxIncludes of those; instructions of at most MaxInstructions characters; and maxDiffLines from 1 to
// MaxDiffLines. A pattern list left out takes everything, include left out is empty, and maxDiffLines left out is
// DefaultMaxDiffLines.
func Validate(level Level, in Input) (Input, error) {
	in.Agent = strings.TrimSpace(in.Agent)
	if in.Agent == "" || utf8.RuneCountInString(in.Agent) > agents.MaxName || !utf8.ValidString(in.Agent) {
		return in, invalid("agent", fmt.Sprintf("a reviewer names its agent, 1 to %d characters", agents.MaxName))
	}
	if level == LevelRepository && (in.Required || in.Repositories != nil) {
		return in, invalid("repositories", "a repository's reviewer reviews its own repository alone, and only an organization's reviewer is required")
	}
	var err error
	lists := []struct {
		field string
		into  *[]string
		valid func(string) bool
	}{{"repositories", &in.Repositories, validName}, {"branches", &in.Branches, validName}, {"paths", &in.Paths, validPath}}
	for _, l := range lists {
		if l.field == "repositories" && level == LevelRepository {
			continue
		}
		if *l.into, err = patternList(*l.into, l.field, l.valid); err != nil {
			return in, err
		}
	}
	if in.Include, err = includeList(in.Include); err != nil {
		return in, err
	}
	if utf8.RuneCountInString(in.Instructions) > MaxInstructions || !utf8.ValidString(in.Instructions) {
		return in, invalid("instructions", fmt.Sprintf("a reviewer's instructions are at most %d characters", MaxInstructions))
	}
	switch {
	case in.MaxDiffLines == 0:
		in.MaxDiffLines = DefaultMaxDiffLines
	case in.MaxDiffLines < 1 || in.MaxDiffLines > MaxDiffLines:
		return in, invalid("maxDiffLines", fmt.Sprintf("maxDiffLines is a whole number from 1 to %d", MaxDiffLines))
	}
	return in, nil
}

// patternList checks a pattern list of field, of 1 to MaxPatterns patterns, each valid once its leading ! is cut:
// everything when it is left out.
func patternList(list []string, field string, valid func(string) bool) ([]string, error) {
	switch {
	case list == nil:
		return slices.Clone(everything), nil
	case len(list) == 0:
		return nil, invalid(field, field+" lists at least one pattern: leave it out to take everything")
	case len(list) > MaxPatterns:
		return nil, invalid(field, fmt.Sprintf("%s lists at most %d patterns", field, MaxPatterns))
	}
	for i, p := range list {
		rest, excludes := strings.CutPrefix(p, "!")
		switch {
		case excludes && rest == "":
			return nil, invalid(field, field+" lists a bare !, which excludes nothing: write the pattern it excludes after it, such as \"!main\"")
		case rest == "" || !valid(rest):
			return nil, invalid(field, fmt.Sprintf("%s lists %q, which is no pattern of %s", field, p, noun(field)))
		case slices.Contains(list[:i], p):
			return nil, invalid(field, fmt.Sprintf("%s names %q twice", field, p))
		}
	}
	return slices.Clone(list), nil
}

// includeList checks include: at most MaxIncludes distinct paths, or patterns of paths, none excluding; empty when it
// is left out.
func includeList(list []string) ([]string, error) {
	if len(list) > MaxIncludes {
		return nil, invalid("include", fmt.Sprintf("include names at most %d paths or patterns", MaxIncludes))
	}
	for i, p := range list {
		switch {
		case p == "" || strings.HasPrefix(p, "!") || !validPath(p):
			return nil, invalid("include", fmt.Sprintf("include lists %q: it names main's files by their path from the root, or their patterns such as docs/**/*.md", p))
		case slices.Contains(list[:i], p):
			return nil, invalid("include", fmt.Sprintf("include names %q twice", p))
		}
	}
	return append([]string{}, list...), nil
}

// noun is what the patterns of field match.
func noun(field string) string {
	switch field {
	case "repositories":
		return "repositories' slugs"
	case "branches":
		return "branches' names"
	}
	return "paths from the root, such as docs/**/*.md"
}

// validName reports whether p is a pattern of repositories' slugs or branches' names: valid UTF-8, without spaces.
func validName(p string) bool {
	return utf8.ValidString(p) && !strings.ContainsFunc(p, func(r rune) bool { return r == ' ' || r < ' ' })
}

// validPath reports whether p names files by their path from the root: UTF-8, at most MaxPathPattern bytes, not
// starting with /.
func validPath(p string) bool {
	return utf8.ValidString(p) && len(p) <= MaxPathPattern && !strings.HasPrefix(p, "/")
}

// Joined is what one review task of an agent reads: the rules of every reviewer naming the agent that takes the push,
// the organization's first: their instructions and include in turn, and the files any of them reads. It reads the
// largest change any of them lets it.
type Joined struct {
	Instructions []string
	Include      []string
	Paths        []RulesPaths
	MaxDiffLines int
}

// RulesPaths are one reviewer's paths, which Joined reads a file by when any of them takes it.
type RulesPaths []string

// Join joins rules for one task: rules in the order they apply, the organization's reviewers first.
func Join(rules []Rules) Joined {
	var out Joined
	for _, r := range rules {
		if r.Instructions != "" {
			out.Instructions = append(out.Instructions, r.Instructions)
		}
		for _, p := range r.Include {
			if !slices.Contains(out.Include, p) {
				out.Include = append(out.Include, p)
			}
		}
		out.Paths = append(out.Paths, RulesPaths(r.Paths))
		out.MaxDiffLines = max(out.MaxDiffLines, r.MaxDiffLines)
	}
	return out
}

// Reads reports whether any of the joined reviewers reads the file at path.
func (j Joined) Reads(path string) bool {
	return slices.ContainsFunc(j.Paths, func(p RulesPaths) bool { return jobs.MatchList(p, path) })
}

// Assemble lists every reviewer of the pushes of the repository of slug: of orgList, the organization's reviewers in
// their order, those whose repositories take it, each named by its agent's username; then declared, those its main
// /cobranch.yaml declares, in the file's order, each with the agent of its username in found, by lower-case username,
// and none when found lacks it.
func Assemble(slug string, orgList []Reviewer, declared []Declared, found map[string]agents.Principal) []RepositoryReviewer {
	out := make([]RepositoryReviewer, 0, len(orgList)+len(declared))
	for _, r := range orgList {
		if r.TakesRepository(slug) {
			agent := r.Agent
			out = append(out, RepositoryReviewer{Level: LevelOrganization, AgentName: cmp.Or(agent.Username, agent.DisplayName), Agent: &agent, Required: r.Required,
				ReviewerID: r.ID, Rules: r.Rules})
		}
	}
	for _, d := range declared {
		entry := RepositoryReviewer{Level: LevelRepository, AgentName: d.Agent, Line: d.Line, Rules: d.Rules}
		if agent, ok := found[strings.ToLower(d.Agent)]; ok {
			entry.Agent = &agent
		}
		out = append(out, entry)
	}
	return out
}

// Names lists names in lower case, sorted and distinct: the keys under which people and agents are found by username.
func Names(names ...string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, strings.ToLower(n))
	}
	return slices.Compact(slices.Sorted(slices.Values(out)))
}

// DeclaredNames lists the names of the agents declared names, as Names does.
func DeclaredNames(declared []Declared) []string {
	names := make([]string, 0, len(declared))
	for _, d := range declared {
		names = append(names, d.Agent)
	}
	return Names(names...)
}

// Reviewing is an agent that reviews a branch's head: the agent, whether a required reviewer of the organization's that
// names it takes the head, and the rules of each reviewer naming it that takes the head, in the order they apply.
type Reviewing struct {
	Agent    agents.Principal
	Required bool
	Rules    []Rules
}

// Taking lists the agents that review the head of a repository's branch whose change touches paths, nil when they
// aren't known: one for each agent that a reviewer of list (as Assemble lists them) taking the branch and the change
// names, joining every such reviewer of the agent, ordered by the agents' names. A reviewer without an agent takes
// nothing.
func Taking(list []RepositoryReviewer, branch string, paths []string) []Reviewing {
	var out []Reviewing
	for _, r := range list {
		if r.Agent == nil || !r.TakesBranch(branch) || !r.TakesChange(paths) {
			continue
		}
		at := slices.IndexFunc(out, func(g Reviewing) bool { return g.Agent.ID == r.Agent.ID })
		if at < 0 {
			out = append(out, Reviewing{Agent: *r.Agent})
			at = len(out) - 1
		}
		out[at].Required = out[at].Required || (r.Level == LevelOrganization && r.Required)
		out[at].Rules = append(out[at].Rules, r.Rules)
	}
	slices.SortStableFunc(out, func(a, b Reviewing) int {
		return strings.Compare(strings.ToLower(a.Agent.DisplayName), strings.ToLower(b.Agent.DisplayName))
	})
	return out
}
