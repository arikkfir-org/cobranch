package code_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// withDiffs gives the fixture's commits 1, 4, 5 and 6 files, and feature/x main as its base.
func withDiffs(f *fixture) *fixture {
	f.objects.Commit(sha(1), map[string]string{"README.md": "# Hello\n"})
	f.objects.Commit(sha(4), map[string]string{"README.md": "# Hello\n", "a.txt": "a\n"})
	f.objects.Commit(sha(5), map[string]string{"README.md": "# Hello\n", "a.txt": "a\nb\n"}, "main")
	f.objects.Commit(sha(6), map[string]string{"README.md": "# Hi\n"})
	f.store.UpdateBranch(f.repo, "feature/x", func(b *code.Branch) { b.Base = "main" })
	return f
}

func TestBranchDiff(t *testing.T) {
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		branch  string
		fail    error
		want    code.DiffRequest
		wantErr error
	}{
		{name: "from its merge base with its base's tip to its head", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "feature/x",
			want: code.DiffRequest{Base: "main", Head: sha(6), FromMergeBase: true}},
		{name: "main merges into nothing", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "main", wantErr: invalid("branch.default")},
		{name: "a branch that doesn't live", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "gone", wantErr: repos.ErrNotFound},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *fixture) code.Viewer { return f.nia }, branch: "feature/x",
			wantErr: repos.ErrNotFound},
		{name: "without a Git server", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "feature/x", fail: code.ErrUnavailable,
			wantErr: code.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withDiffs(newFixture())
			f.objects.Fail = tt.fail
			got, err := f.service.BranchDiff(t.Context(), tt.viewer(f), f.repo, tt.branch, code.DiffFilter{})
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				if len(f.objects.Diffs) > 0 && tt.fail == nil {
					t.Errorf("asked Git for %v, want nothing asked", f.objects.Diffs)
				}
				return
			}
			if len(f.objects.Diffs) != 1 || !reflect.DeepEqual(f.objects.Diffs[0], tt.want) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, tt.want)
			}
			if got.Base != sha(5) || got.BaseTip != sha(5) || got.Head != sha(6) || len(got.Files) != 2 {
				t.Errorf("got %+v, want the change from 5 to 6", got)
			}
		})
	}
}

// A merged branch's change runs from the tip its merge was made onto, as main now holds its head; one pushed again
// since, or whose merge was recorded without that tip, compares with main's tip.
func TestBranchDiffOfAMergedBranch(t *testing.T) {
	tests := []struct {
		name  string
		merge code.Merge
		want  code.DiffRequest
	}{
		{name: "at the head merged, from the tip it was merged onto", merge: code.Merge{Head: sha(6), Base: sha(4)},
			want: code.DiffRequest{Base: sha(4), Head: sha(6), FromMergeBase: true}},
		{name: "pushed again since, from main's tip", merge: code.Merge{Head: sha(5), Base: sha(4)},
			want: code.DiffRequest{Base: "main", Head: sha(6), FromMergeBase: true}},
		{name: "merged without the tip recorded, from main's tip", merge: code.Merge{Head: sha(6)},
			want: code.DiffRequest{Base: "main", Head: sha(6), FromMergeBase: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withDiffs(newFixture())
			f.store.UpdateBranch(f.repo, "feature/x", func(b *code.Branch) { m := tt.merge; b.Merge = &m })
			if _, err := f.service.BranchDiff(t.Context(), f.max, f.repo, "feature/x", code.DiffFilter{}); err != nil {
				t.Fatal(err)
			}
			counts := tt.want
			counts.CountsOnly = true
			if _, err := f.service.BranchDiffCounts(t.Context(), f.max, f.repo, "feature/x"); err != nil {
				t.Fatal(err)
			}
			if want := []code.DiffRequest{tt.want, counts}; !reflect.DeepEqual(f.objects.Diffs, want) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, want)
			}
		})
	}
}

// A diff held to named paths shows only their files, and Git is asked for them; paths the API doesn't take are refused
// before Git is asked anything.
func TestDiffsHeldToPaths(t *testing.T) {
	many := make([]string, code.MaxDiffPaths+1)
	for i := range many {
		many[i] = "f" + strings.Repeat("x", i)
	}
	tests := []struct {
		name      string
		paths     []string
		wantFiles []string
		wantErr   error
	}{
		{name: "none, the whole diff", wantFiles: []string{"README.md", "a.txt"}},
		{name: "a file", paths: []string{"README.md"}, wantFiles: []string{"README.md"}},
		{name: "files", paths: []string{"a.txt", "README.md"}, wantFiles: []string{"README.md", "a.txt"}},
		{name: "a path the diff doesn't change", paths: []string{"docs"}},
		{name: "a path up from the root", paths: []string{"../a.txt"}, wantErr: &orgs.ValidationError{Code: "path.invalid"}},
		{name: "an empty path", paths: []string{""}, wantErr: &orgs.ValidationError{Code: "path.invalid"}},
		{name: "too many", paths: many, wantErr: &orgs.ValidationError{Code: "path.too_many"}},
	}
	diffs := diffKinds(t)
	for _, tt := range tests {
		for kind, diff := range diffs {
			t.Run(kind+": "+tt.name, func(t *testing.T) {
				f := withDiffs(newFixture())
				got, err := diff(f, code.DiffFilter{Paths: tt.paths})
				if !sameError(err, tt.wantErr) {
					t.Fatalf("got error %v, want %v", err, tt.wantErr)
				}
				var wantAsked [][]string
				if err == nil {
					wantAsked = [][]string{tt.paths}
				}
				if asked := askedPaths(f.objects.Diffs); !reflect.DeepEqual(asked, wantAsked) {
					t.Errorf("asked Git for the paths %q, want %q", asked, wantAsked)
				}
				if files := filePaths(got); !slices.Equal(files, tt.wantFiles) {
					t.Errorf("got files %q, want %q", files, tt.wantFiles)
				}
			})
		}
	}
}

// diffKinds reads a diff of each kind, by its name: feature/x's, the commit 6's and an archived branch's from 5 to 6,
// held to what a filter names.
func diffKinds(t *testing.T) map[string]func(f *fixture, filter code.DiffFilter) (code.Diff, error) {
	return map[string]func(f *fixture, filter code.DiffFilter) (code.Diff, error){
		"branch": func(f *fixture, filter code.DiffFilter) (code.Diff, error) {
			return f.service.BranchDiff(t.Context(), f.max, f.repo, "feature/x", filter)
		},
		"commit": func(f *fixture, filter code.DiffFilter) (code.Diff, error) {
			f.objects.Commit(sha(2), map[string]string{"README.md": "# Hello\n", "a.txt": "a\n"}) // 6's parent
			return f.service.CommitDiff(t.Context(), f.max, f.repo, sha(6), filter)
		},
		"archived branch": func(f *fixture, filter code.DiffFilter) (code.Diff, error) {
			branch := code.ArchivedBranch{ID: uuid.New(), Head: sha(6), Base: sha(5)}
			f.store.Archived[f.repo] = append(f.store.Archived[f.repo], branch)
			return f.service.ArchivedBranchDiff(t.Context(), f.max, f.repo, branch.ID, filter)
		},
	}
}

// A diff that ignores whitespace asks Git for one, and leaves out a file whose change is whitespace alone.
func TestDiffsIgnoringWhitespace(t *testing.T) {
	tests := []struct {
		name      string
		ignored   bool
		wantFiles []string
	}{
		{name: "whitespace shown, every changed file", wantFiles: []string{"README.md", "a.txt"}},
		{name: "whitespace ignored, a file changed only in whitespace left out", ignored: true, wantFiles: []string{"a.txt"}},
	}
	for _, tt := range tests {
		for kind, diff := range diffKinds(t) {
			t.Run(kind+": "+tt.name, func(t *testing.T) {
				f := withDiffs(newFixture())
				f.objects.Commit(sha(6), map[string]string{"README.md": "#  Hello\n"})
				got, err := diff(f, code.DiffFilter{WhitespaceIgnored: tt.ignored})
				if err != nil {
					t.Fatal(err)
				}
				if len(f.objects.Diffs) != 1 || f.objects.Diffs[0].WhitespaceIgnored != tt.ignored {
					t.Errorf("asked Git for %+v, want whitespace ignored %v", f.objects.Diffs, tt.ignored)
				}
				if files := filePaths(got); !slices.Equal(files, tt.wantFiles) {
					t.Errorf("got files %q, want %q", files, tt.wantFiles)
				}
			})
		}
	}
}

// askedPaths are the paths each of reqs held its diff to.
func askedPaths(reqs []code.DiffRequest) [][]string {
	var paths [][]string
	for _, req := range reqs {
		paths = append(paths, req.Paths)
	}
	return paths
}

// filePaths are the paths of d's files, in its order.
func filePaths(d code.Diff) []string {
	var paths []string
	for _, f := range d.Files {
		paths = append(paths, f.Path)
	}
	return paths
}

func TestBranchDiffCounts(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		branch  string
		want    code.DiffCounts
		wantErr error
	}{
		{name: "its files and lines, without them", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "feature/x",
			want: code.DiffCounts{Base: sha(5), BaseTip: sha(5), Head: sha(6), Files: 2, Additions: 1, Deletions: 3}},
		{name: "main merges into nothing", viewer: func(f *fixture) code.Viewer { return f.max }, branch: "main",
			wantErr: &orgs.ValidationError{Code: "branch.default"}},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *fixture) code.Viewer { return f.nia }, branch: "feature/x",
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withDiffs(newFixture())
			got, err := f.service.BranchDiffCounts(t.Context(), tt.viewer(f), f.repo, tt.branch)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
			if asked := (code.DiffRequest{Base: "main", Head: sha(6), FromMergeBase: true, CountsOnly: true}); len(f.objects.Diffs) != 1 || !reflect.DeepEqual(f.objects.Diffs[0], asked) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, asked)
			}
		})
	}
}

func TestCommitDiff(t *testing.T) {
	invalid := func(code string) error { return &orgs.ValidationError{Code: code} }
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		sha     string
		want    code.DiffRequest
		wantErr error
	}{
		{name: "against its first parent", viewer: func(f *fixture) code.Viewer { return f.max }, sha: sha(5),
			want: code.DiffRequest{Base: sha(4), Head: sha(5)}},
		{name: "a root commit, against the empty tree", viewer: func(f *fixture) code.Viewer { return f.max }, sha: sha(1),
			want: code.DiffRequest{Head: sha(1)}},
		{name: "a commit the repository doesn't hold", viewer: func(f *fixture) code.Viewer { return f.max }, sha: sha(99), wantErr: repos.ErrNotFound},
		{name: "an abbreviated name", viewer: func(f *fixture) code.Viewer { return f.max }, sha: "abc", wantErr: invalid("sha.invalid")},
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *fixture) code.Viewer { return f.nia }, sha: sha(5),
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withDiffs(newFixture())
			_, err := f.service.CommitDiff(t.Context(), tt.viewer(f), f.repo, tt.sha, code.DiffFilter{})
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			var want []code.DiffRequest
			if err == nil {
				want = []code.DiffRequest{tt.want}
			}
			if !reflect.DeepEqual(f.objects.Diffs, want) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, want)
			}
		})
	}
}

func TestCommitDiffChanges(t *testing.T) {
	f := withDiffs(newFixture())
	got, err := f.service.CommitDiff(t.Context(), f.max, f.repo, sha(5), code.DiffFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "a.txt" || got.Additions != 2 || got.Deletions != 1 {
		t.Errorf("got %+v, want a.txt's change", got)
	}
}
