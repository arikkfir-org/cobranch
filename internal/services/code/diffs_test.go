package code_test

import (
	"slices"
	"testing"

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
			got, err := f.service.BranchDiff(t.Context(), tt.viewer(f), f.repo, tt.branch)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				if len(f.objects.Diffs) > 0 && tt.fail == nil {
					t.Errorf("asked Git for %v, want nothing asked", f.objects.Diffs)
				}
				return
			}
			if len(f.objects.Diffs) != 1 || f.objects.Diffs[0] != tt.want {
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
			if _, err := f.service.BranchDiff(t.Context(), f.max, f.repo, "feature/x"); err != nil {
				t.Fatal(err)
			}
			counts := tt.want
			counts.CountsOnly = true
			if _, err := f.service.BranchDiffCounts(t.Context(), f.max, f.repo, "feature/x"); err != nil {
				t.Fatal(err)
			}
			if want := []code.DiffRequest{tt.want, counts}; !slices.Equal(f.objects.Diffs, want) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, want)
			}
		})
	}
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
			if asked := (code.DiffRequest{Base: "main", Head: sha(6), FromMergeBase: true, CountsOnly: true}); len(f.objects.Diffs) != 1 || f.objects.Diffs[0] != asked {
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
			_, err := f.service.CommitDiff(t.Context(), tt.viewer(f), f.repo, tt.sha)
			if !sameError(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			var want []code.DiffRequest
			if err == nil {
				want = []code.DiffRequest{tt.want}
			}
			if len(f.objects.Diffs) != len(want) || (len(want) == 1 && f.objects.Diffs[0] != want[0]) {
				t.Errorf("asked Git for %v, want %v", f.objects.Diffs, want)
			}
		})
	}
}

func TestCommitDiffChanges(t *testing.T) {
	f := withDiffs(newFixture())
	got, err := f.service.CommitDiff(t.Context(), f.max, f.repo, sha(5))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files[0].Path != "a.txt" || got.Additions != 2 || got.Deletions != 1 {
		t.Errorf("got %+v, want a.txt's change", got)
	}
}
