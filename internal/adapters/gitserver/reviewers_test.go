package gitserver_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// changedPaths reads the paths the website's live branch name changes against main, as the push that last moved it
// stored them: nil while unknown.
func changedPaths(t *testing.T, s *stack, name string) []string {
	t.Helper()
	return query[[]string](t, s.pool, "SELECT changed_paths FROM branches WHERE repo_id = $1 AND name = $2 AND archived_at IS NULL", website, name)
}

func TestChangedPaths(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// files are what the branch's one commit writes, each with its own text, on main or, when orphan, on nothing.
		files  []string
		orphan bool
		want   []string
	}{
		{name: "the paths its change touches, in Git's order", files: []string{"docs/b.md", "a.txt"}, want: []string{"a.txt", "docs/b.md"}},
		{name: "every path of a branch that shares no history with main", files: []string{"docs/b.md", "a.txt"}, orphan: true,
			want: []string{"a.txt", "docs/b.md"}},
		{name: "none past the most it keeps", files: manyFiles(git.MaxChangedPaths + 1), want: nil},
		{name: "as many as it keeps", files: manyFiles(git.MaxChangedPaths), want: manyFiles(git.MaxChangedPaths)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newStack(t)
			dir := clone(t, s.websiteURL(s.base, olivia))
			commit(t, dir, "README.md", "# Website\n")
			mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
			commitFeature(t, dir, tt.files, tt.orphan)
			mustGit(t, dir, "push", "-q", "origin", "feature")
			if got := changedPaths(t, s, "feature"); !slices.Equal(got, tt.want) {
				t.Errorf("feature's changed paths = %d paths %.80v, want %d paths %.80v", len(got), got, len(tt.want), tt.want)
			}
			if got := changedPaths(t, s, "main"); got != nil {
				t.Errorf("main's changed paths = %v, want none", got)
			}
		})
	}
}

// commitFeature commits files on branch feature of the clone at dir, each with its own path as its text, on what dir
// has checked out or, when orphan, on nothing.
func commitFeature(t *testing.T, dir string, files []string, orphan bool) {
	t.Helper()
	if orphan {
		mustGit(t, dir, "checkout", "-q", "--orphan", "feature")
		mustGit(t, dir, "rm", "-rfq", ".")
	} else {
		mustGit(t, dir, "checkout", "-q", "-b", "feature")
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "-m", "the feature")
}

// manyFiles names count files, sorted as Git lists them; as names, a file of reviewers takes them too.
func manyFiles(count int) []string {
	files := make([]string, count)
	for i := range files {
		files[i] = fmt.Sprintf("f/%05d.txt", i)
	}
	return files
}

func TestMainRequiresReviewers(t *testing.T) {
	t.Parallel()
	const retired = "/cobranch.yaml: line 5: reviews takes no ai any more"
	tests := []struct {
		name    string
		reviews string
		want    []string
		refusal string
	}{
		{name: "the people and agents it names", reviews: "reviewers: [Security, dana]\n", want: []string{"Security", "dana"}},
		{name: "none without reviewers", reviews: "approvals: 2\n", want: []string{}},
		{name: "ai, which Cobranch no longer has", reviews: "ai: true\n", refusal: retired},
		{name: "ai beside reviewers", reviews: "reviewers: [security]\n        ai: false\n", refusal: "/cobranch.yaml: line 6: reviews takes no ai any more"},
		{name: "too many reviewers", reviews: "reviewers: [" + strings.Join(manyFiles(git.MaxRequiredReviewers+1), ", ") + "]\n",
			refusal: fmt.Sprintf("/cobranch.yaml: line 5: reviewers names at most %d people and agents", git.MaxRequiredReviewers)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newStack(t)
			dir := clone(t, s.websiteURL(s.base, olivia))
			commit(t, dir, "cobranch.yaml", "branches:\n  main:\n    requires:\n      reviews:\n        "+tt.reviews)
			out, err := gitCmd(t, dir, "push", "origin", "HEAD:refs/heads/main")
			if tt.refusal != "" {
				if err == nil || !strings.Contains(out, "remote: "+tt.refusal) {
					t.Fatalf("git push = %v:\n%s\nwant it refused with %q", err, out, tt.refusal)
				}
				// Elsewhere than main, the file only says what its jobs are.
				mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/feature")
				return
			}
			if err != nil {
				t.Fatalf("git push = %v:\n%s", err, out)
			}
			got := query[[]string](t, s.pool, "SELECT reviewers FROM merge_requirements WHERE repo_id = $1 AND branch = 'main'", website)
			if !slices.Equal(got, tt.want) {
				t.Errorf("main's required reviewers = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMergeByAPIRefusesTheRetiredAI(t *testing.T) {
	t.Parallel()
	s, client, feature, before := apiMergeRepo(t, apiMergeCase{featureFile: "cobranch.yaml",
		featureContent: "branches:\n  main:\n    requires:\n      reviews:\n        ai: true\n"})
	_, err := client.Merge(auth.WithToken(t.Context(), s.token(olivia, "repo.read", "repo.merge")), website,
		code.MergeRequest{Branch: "feature", Head: feature, Base: "main", Method: code.MethodMerge,
			By: code.Merger{ID: olivia, Name: "Olivia", Email: "olivia@example.com"}})
	if want := (&code.MergeError{Code: code.MergeRefused}); !sameRefusal(err, want) {
		t.Fatalf("Merge = %v, want %v", err, want)
	}
	if after := query[string](t, s.pool, "SELECT sha FROM refs WHERE repo_id = $1 AND name = 'refs/heads/main'", website); after != before {
		t.Errorf("main moved to %s, want it kept at %s", after, before)
	}
}
