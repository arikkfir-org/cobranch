package code_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

func TestParseSettings(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		want     []git.Requirements
		wantErr  string
	}{
		{name: "an empty file", settings: ""},
		{name: "only comments", settings: "# nothing yet\n"},
		{name: "no branches", settings: "repository:\n"},
		{name: "branches of none", settings: "branches:\n"},
		{name: "the design's example", settings: "branches:\n  main:\n    requires:\n      annotations: [ci/build, ci/test]\n  release:\n    requires:\n      linearHistory: true\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Annotations: []string{"ci/build", "ci/test"}}, {Branch: "release", ResolvedThreads: true, LinearHistory: true}}},
		{name: "a branch named with nothing required", settings: "branches:\n  release:\n  main:\n    requires: {}\n",
			want: []git.Requirements{{Branch: "release", ResolvedThreads: true}, {Branch: "main", ResolvedThreads: true}}},
		{name: "linear history alone", settings: "branches:\n  release:\n    requires:\n      linearHistory: false\n",
			want: []git.Requirements{{Branch: "release", ResolvedThreads: true}}},
		{name: "linear history on main", settings: "branches:\n  main:\n    requires:\n      linearHistory: true\n",
			wantErr: "/cobranch.yaml: line 4: main takes no linearHistory: every merge into it goes through its merge queue, which lands merge commits"},
		{name: "no linear history on main", settings: "branches:\n  main:\n    requires:\n      linearHistory: false\n",
			wantErr: "/cobranch.yaml: line 4: main takes no linearHistory: every merge into it goes through its merge queue, which lands merge commits"},
		{name: "beside a key another reader owns", settings: "delivery:\n  targets: {}\nbranches:\n  main:\n    requires:\n      annotations: [ci/build]\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Annotations: []string{"ci/build"}}}},
		{name: "an unknown key", settings: "branches:\nprotect: [main]\n", wantErr: `/cobranch.yaml: line 2: the settings takes no "protect"`},
		{name: "a misspelt jobs key", settings: "job:\n  build:\n", wantErr: `/cobranch.yaml: line 1: the settings takes no "job"`},
		{name: "a top-level key named twice", settings: "branches:\nbranches:\n", wantErr: `/cobranch.yaml: line 2: the settings names "branches" twice`},
		{name: "beside jobs", settings: "jobs:\nbranches:\n  main:\n    requires:\n      annotations: [ai-review]\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Annotations: []string{"ai-review"}}}},
		{name: "not a mapping", settings: "- main\n", wantErr: "/cobranch.yaml: line 1: the settings must be a mapping"},
		{name: "branches as a list", settings: "branches: [main]\n", wantErr: "/cobranch.yaml: line 1: branches must map branch names to their settings"},
		{name: "a branch's settings as a list", settings: "branches:\n  main: [ci/build]\n", wantErr: "/cobranch.yaml: line 2: main's settings must be a mapping"},
		{name: "an unknown setting", settings: "branches:\n  main:\n    protected: true\n", wantErr: `/cobranch.yaml: line 3: main's settings takes no "protected"`},
		{name: "a misspelt requirement", settings: "branches:\n  main:\n    requires:\n      annotation: [ci/build]\n", wantErr: `/cobranch.yaml: line 4: requires takes no "annotation"`},
		{name: "annotations as a name", settings: "branches:\n  main:\n    requires:\n      annotations: ci/build\n", wantErr: "/cobranch.yaml: line 4: annotations must be a list of names"},
		{name: "an annotation's bad name", settings: "branches:\n  main:\n    requires:\n      annotations: [CI/Build]\n",
			wantErr: "/cobranch.yaml: line 4: annotations must be a list of names: 1 to 100 lowercase letters, digits, '-', '_', '.' and '/', starting with a letter or digit"},
		{name: "a number for a name", settings: "branches:\n  main:\n    requires:\n      annotations: [42]\n",
			wantErr: "/cobranch.yaml: line 4: annotations must be a list of names: 1 to 100 lowercase letters, digits, '-', '_', '.' and '/', starting with a letter or digit"},
		{name: "an annotation twice", settings: "branches:\n  main:\n    requires:\n      annotations:\n        - ci/build\n        - ci/build\n",
			wantErr: "/cobranch.yaml: line 6: annotation ci/build is required twice"},
		{name: "open review comments let through", settings: "branches:\n  main:\n    requires:\n      resolvedThreads: false\n",
			want: []git.Requirements{{Branch: "main"}}},
		{name: "resolved threads said", settings: "branches:\n  release:\n    requires:\n      resolvedThreads: true\n",
			want: []git.Requirements{{Branch: "release", ResolvedThreads: true}}},
		{name: "a linked issue", settings: "branches:\n  main:\n    requires:\n      linkedIssue: true\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, LinkedIssue: true}}},
		{name: "a linked issue turned off", settings: "branches:\n  main:\n    requires:\n      linkedIssue: false\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true}}},
		{name: "a linked issue as a string", settings: "branches:\n  main:\n    requires:\n      linkedIssue: \"yes\"\n",
			wantErr: "/cobranch.yaml: line 4: linkedIssue must be true or false"},
		{name: "resolved threads as a string", settings: "branches:\n  main:\n    requires:\n      resolvedThreads: \"no\"\n", wantErr: "/cobranch.yaml: line 4: resolvedThreads must be true or false"},
		{name: "linear history as a string", settings: "branches:\n  release:\n    requires:\n      linearHistory: \"yes\"\n", wantErr: "/cobranch.yaml: line 4: linearHistory must be true or false"},
		{name: "a branch twice", settings: "branches:\n  main:\n  main:\n", wantErr: `/cobranch.yaml: line 3: branches names "main" twice`},
		{name: "branches twice", settings: "branches:\nbranches:\n", wantErr: `/cobranch.yaml: line 2: the settings names "branches" twice`},
		{name: "not YAML", settings: "branches: [\n", wantErr: "/cobranch.yaml: line 1: did not find expected node content"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkSettings(t, tt.settings, tt.want, tt.wantErr) })
	}
}

func TestParseMergeQueue(t *testing.T) {
	requires := func(lines string) string { return "branches:\n  main:\n    requires:\n" + lines }
	tests := []struct {
		name     string
		settings string
		want     []git.Requirements
		wantErr  string
	}{
		{name: "true, from before every repository had one", settings: requires("      mergeQueue: true\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, MergeQueue: &git.MergeQueue{Timeout: git.DefaultQueueTimeout}}}},
		{name: "false", settings: requires("      mergeQueue: false\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue can't be false: every merge into main goes through its merge queue"},
		{name: "null", settings: requires("      mergeQueue:\n"), want: []git.Requirements{{Branch: "main", ResolvedThreads: true}}},
		{name: "a timeout", settings: requires("      mergeQueue: {timeout: 2h}\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, MergeQueue: &git.MergeQueue{Timeout: 2 * time.Hour}}}},
		{name: "an empty mapping", settings: requires("      mergeQueue: {}\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, MergeQueue: &git.MergeQueue{Timeout: git.DefaultQueueTimeout}}}},
		{name: "the shortest timeout", settings: requires("      mergeQueue: {timeout: 1m}\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, MergeQueue: &git.MergeQueue{Timeout: time.Minute}}}},
		{name: "the longest timeout", settings: requires("      mergeQueue: {timeout: 24h}\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, MergeQueue: &git.MergeQueue{Timeout: 24 * time.Hour}}}},
		{name: "beside annotations and reviews", settings: requires("      annotations: [ci/build]\n      reviews: {approvals: 1}\n      mergeQueue: true\n"),
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Annotations: []string{"ci/build"}, Reviews: &git.ReviewRequirements{Approvals: 1},
				MergeQueue: &git.MergeQueue{Timeout: git.DefaultQueueTimeout}}}},
		{name: "on another branch", settings: "branches:\n  release:\n    requires:\n      mergeQueue: true\n",
			wantErr: "/cobranch.yaml: line 4: only main takes mergeQueue: it is the branch every other merges into"},
		{name: "as a string", settings: requires("      mergeQueue: \"yes\"\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue must be a mapping such as {timeout: 2h}"},
		{name: "as a list", settings: requires("      mergeQueue: [main]\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue must be a mapping such as {timeout: 2h}"},
		{name: "a misspelt key", settings: requires("      mergeQueue: {timout: 2h}\n"), wantErr: `/cobranch.yaml: line 4: mergeQueue takes no "timout"`},
		{name: "a timeout too short", settings: requires("      mergeQueue: {timeout: 30s}\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue's timeout must be a duration such as 30m or 2h, from 1m to 24h"},
		{name: "a timeout too long", settings: requires("      mergeQueue: {timeout: 25h}\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue's timeout must be a duration such as 30m or 2h, from 1m to 24h"},
		{name: "a timeout without a unit", settings: requires("      mergeQueue: {timeout: 60}\n"),
			wantErr: "/cobranch.yaml: line 4: mergeQueue's timeout must be a duration such as 30m or 2h, from 1m to 24h"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkSettings(t, tt.settings, tt.want, tt.wantErr) })
	}
}

func TestParseReviewRequirements(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		want     []git.Requirements
		wantErr  string
	}{
		{name: "two approvals", settings: "branches:\n  main:\n    requires:\n      reviews:\n        approvals: 2\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 2}}}},
		{name: "no approvals", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: 0}\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{}}}},
		{name: "reviews of nothing named", settings: "branches:\n  main:\n    requires:\n      reviews: {}\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 1}}}},
		{name: "reviews of null", settings: "branches:\n  main:\n    requires:\n      reviews:\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true}}},
		{name: "reviews as a number", settings: "branches:\n  main:\n    requires:\n      reviews: 2\n", wantErr: "/cobranch.yaml: line 4: reviews must be a mapping"},
		{name: "a misspelt review requirement", settings: "branches:\n  main:\n    requires:\n      reviews: {approval: 1}\n",
			wantErr: `/cobranch.yaml: line 4: reviews takes no "approval"`},
		{name: "too many approvals", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: 11}\n",
			wantErr: "/cobranch.yaml: line 4: approvals must be a whole number from 0 to 10"},
		{name: "negative approvals", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: -1}\n",
			wantErr: "/cobranch.yaml: line 4: approvals must be a whole number from 0 to 10"},
		{name: "approvals as a string", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: \"2\"}\n",
			wantErr: "/cobranch.yaml: line 4: approvals must be a whole number from 0 to 10"},
		{name: "reviewers alone", settings: "branches:\n  main:\n    requires:\n      reviews:\n        reviewers: [Security, docs critic]\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Reviewers: []string{"Security", "docs critic"}}}}},
		{name: "reviewers and approvals", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: 2, reviewers: [Security]}\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 2, Reviewers: []string{"Security"}}}}},
		{name: "reviewers of null", settings: "branches:\n  main:\n    requires:\n      reviews: {reviewers: null}\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 1}}}},
		{name: "reviewers of none", settings: "branches:\n  main:\n    requires:\n      reviews: {reviewers: []}\n",
			wantErr: "/cobranch.yaml: line 4: reviewers must be a list of usernames, of people or agents"},
		{name: "a reviewer as a name", settings: "branches:\n  main:\n    requires:\n      reviews: {reviewers: Security}\n",
			wantErr: "/cobranch.yaml: line 4: reviewers must be a list of usernames, of people or agents"},
		{name: "a reviewer of spaces", settings: "branches:\n  main:\n    requires:\n      reviews:\n        reviewers: [\"  \"]\n",
			wantErr: "/cobranch.yaml: line 5: reviewers must be a list of usernames, of people or agents"},
		{name: "a reviewer's name too long", settings: "branches:\n  main:\n    requires:\n      reviews:\n        reviewers: [" + strings.Repeat("x", agents.MaxName+1) + "]\n",
			wantErr: "/cobranch.yaml: line 5: reviewers must be a list of usernames, of people or agents"},
		{name: "a reviewer twice", settings: "branches:\n  main:\n    requires:\n      reviews:\n        reviewers:\n          - Security\n          - Security\n",
			wantErr: `/cobranch.yaml: line 7: reviewers names "Security" twice`},
		{name: "too many reviewers", settings: "branches:\n  main:\n    requires:\n      reviews:\n        reviewers: [" + manyNames(git.MaxRequiredReviewers+1) + "]\n",
			wantErr: "/cobranch.yaml: line 5: reviewers names at most 20 people and agents"},
		{name: "the retired ai, taken and ignored", settings: "branches:\n  main:\n    requires:\n      reviews: {approvals: 1, ai: true}\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 1}}}},
		{name: "the retired ai of any value", settings: "branches:\n  main:\n    requires:\n      reviews:\n        ai: [true]\n",
			want: []git.Requirements{{Branch: "main", ResolvedThreads: true, Reviews: &git.ReviewRequirements{Approvals: 1}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkSettings(t, tt.settings, tt.want, tt.wantErr) })
	}
}

func TestSettingsMainRefusal(t *testing.T) {
	tests := []struct {
		name     string
		settings string
		want     string
	}{
		{name: "no reviews", settings: "branches:\n  main:\n"},
		{name: "reviewers", settings: "branches:\n  main:\n    requires:\n      reviews: {reviewers: [Security]}\n"},
		{name: "ai", settings: "branches:\n  feature:\n  main:\n    requires:\n      reviews:\n        approvals: 1\n        ai: false\n",
			want: "/cobranch.yaml: line 7: reviews takes no ai any more: Cobranch has no built-in reviewer. Name the people and agents whose approval a merge needs under reviews.reviewers, by their usernames"},
		{name: "ai on the second branch", settings: "branches:\n  main:\n    requires: {reviews: {}}\n  release:\n    requires: {reviews: {ai: true}}\n",
			want: "/cobranch.yaml: line 5: reviews takes no ai any more: Cobranch has no built-in reviewer. Name the people and agents whose approval a merge needs under reviews.reviewers, by their usernames"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := code.ParseSettings([]byte(tt.settings))
			if err != nil {
				t.Fatal(err)
			}
			refusal := settings.MainRefusal()
			got := ""
			if refusal != nil {
				got = refusal.Error()
			}
			if got != tt.want {
				t.Errorf("MainRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}

// manyNames is count distinct usernames, a YAML flow list's items.
func manyNames(count int) string {
	names := make([]string, count)
	for i := range names {
		names[i] = fmt.Sprintf("agent-%d", i)
	}
	return strings.Join(names, ", ")
}

// checkSettings checks that ParseSettings reads settings as want, or refuses them with a *SettingsError saying wantErr.
func checkSettings(t *testing.T, settings string, want []git.Requirements, wantErr string) {
	t.Helper()
	got, err := code.ParseSettings([]byte(settings))
	if wantErr != "" {
		var bad *code.SettingsError
		if !errors.As(err, &bad) || err.Error() != wantErr {
			t.Fatalf("ParseSettings() = %v, want *SettingsError %q", err, wantErr)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Branches, want) {
		t.Errorf("ParseSettings() = %+v, want %+v", got.Branches, want)
	}
}
