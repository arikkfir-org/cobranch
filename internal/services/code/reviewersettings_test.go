package code_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/reviewers"
)

func TestParseSettingsReviewers(t *testing.T) {
	design := `reviewers:
  - agent: staging-check
    branches: ["staging-*"]
    instructions: |
      Check the change is safe to deploy to staging.
  - agent: security
    branches: ["release/**", "!release/legacy-*"]
    paths: ["terraform/**"]
    include: [CONTRIBUTING.md]
    maxDiffLines: 5000
`
	everything := []string{"**"}
	tests := []struct {
		name     string
		settings string
		want     []reviewers.Declared
	}{
		{name: "no reviewers", settings: "jobs:\n", want: []reviewers.Declared{}},
		{name: "reviewers of none", settings: "reviewers:\n", want: []reviewers.Declared{}},
		{name: "the design's example", settings: design, want: []reviewers.Declared{
			{Agent: "staging-check", Line: 2, Rules: reviewers.Rules{Branches: []string{"staging-*"}, Paths: everything,
				Instructions: "Check the change is safe to deploy to staging.\n", Include: []string{}, MaxDiffLines: reviewers.DefaultMaxDiffLines}},
			{Agent: "security", Line: 6, Rules: reviewers.Rules{Branches: []string{"release/**", "!release/legacy-*"}, Paths: []string{"terraform/**"},
				Include: []string{"CONTRIBUTING.md"}, MaxDiffLines: 5000}},
		}},
		{name: "one agent twice, in the file's order", settings: "reviewers:\n  - agent: b\n  - agent: a\n  - agent: b\n    include: []\n",
			want: []reviewers.Declared{
				{Agent: "b", Line: 2, Rules: reviewers.Rules{Branches: everything, Paths: everything, Include: []string{}, MaxDiffLines: 5000}},
				{Agent: "a", Line: 3, Rules: reviewers.Rules{Branches: everything, Paths: everything, Include: []string{}, MaxDiffLines: 5000}},
				{Agent: "b", Line: 4, Rules: reviewers.Rules{Branches: everything, Paths: everything, Include: []string{}, MaxDiffLines: 5000}},
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := code.ParseSettings([]byte(tt.settings))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Reviewers, tt.want) {
				t.Errorf("ParseSettings().Reviewers = %+v, want %+v", got.Reviewers, tt.want)
			}
		})
	}
}

func TestParseSettingsReviewersRefused(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		wantLine int
		wantErr  string
	}{
		{name: "a mapping", settings: "reviewers:\n  security: {}\n", wantLine: 2, wantErr: "reviewers must be a list"},
		{name: "a name alone", settings: "reviewers:\n  - security\n", wantLine: 2, wantErr: "a reviewer must be a mapping"},
		{name: "no agent", settings: "reviewers:\n  - branches: [main]\n", wantLine: 2, wantErr: "a reviewer names its agent"},
		{name: "an unknown key", settings: "reviewers:\n  - agent: a\n    branch: [main]\n", wantLine: 3, wantErr: `takes no "branch"`},
		{name: "required", settings: "reviewers:\n  - agent: a\n    required: true\n", wantLine: 3, wantErr: `takes no "required"`},
		{name: "repositories", settings: "reviewers:\n  - agent: a\n    repositories: [web]\n", wantLine: 3, wantErr: `takes no "repositories"`},
		{name: "an empty list of branches", settings: "reviewers:\n  - agent: a\n    branches: []\n", wantLine: 3, wantErr: "branches must be a list"},
		{name: "an unquoted exclusion", settings: "reviewers:\n  - agent: a\n    branches:\n      - !main\n", wantLine: 4, wantErr: "quote a pattern"},
		{name: "a path from /", settings: "reviewers:\n  - agent: a\n    paths: [/etc]\n", wantLine: 3, wantErr: "reviewer a: paths lists"},
		{name: "instructions of a list", settings: "reviewers:\n  - agent: a\n    instructions: [x]\n", wantLine: 3, wantErr: "instructions must be text"},
		{name: "instructions too long", settings: "reviewers:\n  - agent: a\n    instructions: " + strings.Repeat("x", reviewers.MaxInstructions+1) + "\n",
			wantLine: 3, wantErr: "at most 20000 characters"},
		{name: "maxDiffLines of zero", settings: "reviewers:\n  - agent: a\n    maxDiffLines: 0\n", wantLine: 3, wantErr: "maxDiffLines must be"},
		{name: "maxDiffLines too large", settings: "reviewers:\n  - agent: a\n    maxDiffLines: 20001\n", wantLine: 3, wantErr: "maxDiffLines is a whole number"},
		{name: "include excluding", settings: "reviewers:\n  - agent: a\n    include: [\"!x\"]\n", wantLine: 3, wantErr: "include lists"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := code.ParseSettings([]byte(tt.settings))
			var serr *code.SettingsError
			if !errors.As(err, &serr) || serr.Line != tt.wantLine || !strings.Contains(serr.Message, tt.wantErr) {
				t.Errorf("ParseSettings() = %v, want line %d: ...%s...", err, tt.wantLine, tt.wantErr)
			}
		})
	}
}
