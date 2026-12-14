package reviewers_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/reviewers"
)

// distinct is count distinct patterns.
func distinct(count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = "p" + strings.Repeat("x", i)
	}
	return out
}

func TestValidate(t *testing.T) {
	tooMany := distinct(reviewers.MaxPatterns + 1)
	tests := []struct {
		name      string
		level     reviewers.Level
		in        reviewers.Input
		want      reviewers.Input
		wantField string
	}{
		{name: "defaults", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: " security "},
			want: reviewers.Input{Agent: "security", Rules: reviewers.Rules{Repositories: []string{"**"}, Branches: []string{"**"}, Paths: []string{"**"},
				Include: []string{}, MaxDiffLines: reviewers.DefaultMaxDiffLines}}},
		{name: "a repository's has no repositories", level: reviewers.LevelRepository, in: reviewers.Input{Agent: "style", Rules: reviewers.Rules{
			Branches: []string{"!main"}, Paths: []string{"**/*.ts"}, Include: []string{"CONTRIBUTING.md"}, Instructions: "Be kind.", MaxDiffLines: 300}},
			want: reviewers.Input{Agent: "style", Rules: reviewers.Rules{Branches: []string{"!main"}, Paths: []string{"**/*.ts"},
				Include: []string{"CONTRIBUTING.md"}, Instructions: "Be kind.", MaxDiffLines: 300}}},
		{name: "no agent", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "  "}, wantField: "agent"},
		{name: "an agent's name too long", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: strings.Repeat("a", agents.MaxName+1)}, wantField: "agent"},
		{name: "a repository's required", level: reviewers.LevelRepository, in: reviewers.Input{Agent: "a", Required: true}, wantField: "repositories"},
		{name: "a repository's naming repositories", level: reviewers.LevelRepository, in: reviewers.Input{Agent: "a",
			Rules: reviewers.Rules{Repositories: []string{"**"}}}, wantField: "repositories"},
		{name: "an empty list", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Branches: []string{}}},
			wantField: "branches"},
		{name: "a bare !", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Repositories: []string{"!"}}},
			wantField: "repositories"},
		{name: "a pattern twice", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Paths: []string{"a", "a"}}},
			wantField: "paths"},
		{name: "a branch with a space", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Branches: []string{"a b"}}},
			wantField: "branches"},
		{name: "a path from /", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Paths: []string{"/etc"}}},
			wantField: "paths"},
		{name: "too many patterns", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Branches: tooMany}},
			wantField: "branches"},
		{name: "include excluding", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Include: []string{"!x"}}},
			wantField: "include"},
		{name: "include too many", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{Include: tooMany[:21]}},
			wantField: "include"},
		{name: "instructions too long", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a",
			Rules: reviewers.Rules{Instructions: strings.Repeat("é", reviewers.MaxInstructions+1)}}, wantField: "instructions"},
		{name: "maxDiffLines too large", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a",
			Rules: reviewers.Rules{MaxDiffLines: reviewers.MaxDiffLines + 1}}, wantField: "maxDiffLines"},
		{name: "maxDiffLines below 1", level: reviewers.LevelOrganization, in: reviewers.Input{Agent: "a", Rules: reviewers.Rules{MaxDiffLines: -1}},
			wantField: "maxDiffLines"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := reviewers.Validate(tt.level, tt.in)
			var verr *auth.ValidationError
			switch {
			case tt.wantField != "":
				if !errors.As(err, &verr) || verr.Field != tt.wantField || verr.Code != "reviewer."+tt.wantField+"_invalid" {
					t.Errorf("Validate() = %v, want a validation error of %s", err, tt.wantField)
				}
			case err != nil:
				t.Fatalf("Validate() = %v", err)
			case !reflect.DeepEqual(got, tt.want):
				t.Errorf("Validate() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRules(t *testing.T) {
	rules := reviewers.Rules{Repositories: []string{"web-*", "!web-legacy"}, Branches: []string{"!main"}, Paths: []string{"**/*.ts", "**/*.css"}}
	tests := []struct {
		name string
		got  bool
		want bool
	}{
		{"a repository a pattern takes", rules.TakesRepository("web-app"), true},
		{"a repository it excludes", rules.TakesRepository("web-legacy"), false},
		{"a repository no pattern takes", rules.TakesRepository("api"), false},
		{"a branch of exclusions alone", rules.TakesBranch("fix/typo"), true},
		{"the branch it excludes", rules.TakesBranch("main"), false},
		{"a path it reads", rules.Reads("src/app.ts"), true},
		{"a path it doesn't read", rules.Reads("README.md"), false},
		{"a change touching a path it reads", rules.TakesChange([]string{"README.md", "web/a.css"}), true},
		{"a change touching none", rules.TakesChange([]string{"README.md"}), false},
		{"a change of unknown files", rules.TakesChange(nil), true},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, tt.got, tt.want)
		}
	}
}

func TestJoin(t *testing.T) {
	org := reviewers.Rules{Paths: []string{"**"}, Instructions: "Flag wide grants.", Include: []string{"SECURITY.md"}, MaxDiffLines: 5000}
	repo := reviewers.Rules{Paths: []string{"terraform/**"}, Instructions: "Check the plan.", Include: []string{"SECURITY.md", "CONTRIBUTING.md"},
		MaxDiffLines: 8000}
	quiet := reviewers.Rules{Paths: []string{"docs/**"}, MaxDiffLines: 100}
	got := reviewers.Join([]reviewers.Rules{org, repo, quiet})
	want := reviewers.Joined{Instructions: []string{"Flag wide grants.", "Check the plan."}, Include: []string{"SECURITY.md", "CONTRIBUTING.md"},
		Paths: []reviewers.RulesPaths{{"**"}, {"terraform/**"}, {"docs/**"}}, MaxDiffLines: 8000}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Join() = %+v, want %+v", got, want)
	}
	narrow := reviewers.Join([]reviewers.Rules{repo, quiet})
	for path, reads := range map[string]bool{"terraform/main.tf": true, "docs/a.md": true, "src/main.go": false} {
		if narrow.Reads(path) != reads {
			t.Errorf("Reads(%q) = %v, want %v", path, !reads, reads)
		}
	}
}

func TestPatchApply(t *testing.T) {
	r := reviewers.Reviewer{Agent: agents.Principal{DisplayName: "security"}, Required: true, Rules: reviewers.Rules{Repositories: []string{"**"},
		Branches: []string{"main"}, Paths: []string{"**"}, Instructions: "Old.", Include: []string{"A.md"}, MaxDiffLines: 10}}
	branches, none := []string{"!main"}, []string(nil)
	tests := []struct {
		name  string
		patch reviewers.Patch
		want  reviewers.Input
	}{
		{"nothing", reviewers.Patch{}, reviewers.Input{Agent: "security", Required: true, Rules: r.Rules}},
		{"every field", reviewers.Patch{Agent: new("style"), Required: new(false), Branches: &branches, Include: &none, Instructions: new("New."),
			MaxDiffLines: new(20)}, reviewers.Input{Agent: "style", Rules: reviewers.Rules{Repositories: []string{"**"}, Branches: branches,
			Paths: []string{"**"}, Instructions: "New.", MaxDiffLines: 20}}},
	}
	for _, tt := range tests {
		if got := tt.patch.Apply(r); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: Apply() = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
