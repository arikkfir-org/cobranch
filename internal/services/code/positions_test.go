package code_test

import (
	"errors"
	"reflect"
	"testing"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

// hunkOf is a hunk from oldStart and newStart of lines, each " " for a line kept, "-" for one removed and "+" for one
// added, numbered as Git numbers them.
func hunkOf(oldStart, newStart int, lines string) code.Hunk {
	h := code.Hunk{OldStart: oldStart, NewStart: newStart}
	for _, kind := range lines {
		switch kind {
		case ' ':
			h.Lines = append(h.Lines, code.DiffLine{Kind: code.LineContext, Old: oldStart + h.OldLines, New: newStart + h.NewLines})
			h.OldLines++
			h.NewLines++
		case '-':
			h.Lines = append(h.Lines, code.DiffLine{Kind: code.LineRemoved, Old: oldStart + h.OldLines})
			h.OldLines++
		case '+':
			h.Lines = append(h.Lines, code.DiffLine{Kind: code.LineAdded, New: newStart + h.NewLines})
			h.NewLines++
		}
	}
	return h
}

func TestFileDiffRelocate(t *testing.T) {
	// changed adds two lines before line 4, replaces line 20 with one line and removes lines 41 and 42.
	changed := code.FileDiff{Status: code.FileModified, Path: "a.go", Hunks: []code.Hunk{
		hunkOf(1, 1, "   ++   "), hunkOf(17, 19, "   -+   "), hunkOf(38, 40, "   --   ")}}
	// filled is an empty file given two lines: Git names line 0 as where a hunk without old lines starts.
	filled := code.FileDiff{Status: code.FileModified, Path: "a.go", Hunks: []code.Hunk{{OldStart: 0, NewStart: 1, NewLines: 2,
		Lines: []code.DiffLine{{Kind: code.LineAdded, New: 1}, {Kind: code.LineAdded, New: 2}}}}}
	tests := []struct {
		name               string
		file               code.FileDiff
		start, end         int
		wantStart, wantEnd int
		gone               bool
	}{
		{name: "before every hunk, where it was", file: changed, start: 2, end: 3, wantStart: 2, wantEnd: 3},
		{name: "the line lines came in before, below them", file: changed, start: 4, end: 4, wantStart: 6, wantEnd: 6},
		{name: "a hunk's kept line, shifted by the lines added above it", file: changed, start: 5, end: 6, wantStart: 7, wantEnd: 8},
		{name: "between hunks, shifted by those before", file: changed, start: 10, end: 12, wantStart: 12, wantEnd: 14},
		{name: "a line replaced, gone", file: changed, start: 20, end: 20, gone: true},
		{name: "after a line replaced by one, shifted as before it", file: changed, start: 21, end: 21, wantStart: 23, wantEnd: 23},
		{name: "a line removed, gone", file: changed, start: 42, end: 42, gone: true},
		{name: "after lines removed, shifted back", file: changed, start: 43, end: 50, wantStart: 43, wantEnd: 50},
		{name: "lines that lines came in between, gone", file: changed, start: 3, end: 4, gone: true},
		{name: "lines that span a line replaced, gone", file: changed, start: 19, end: 21, gone: true},
		{name: "lines that end on a line removed, gone", file: changed, start: 39, end: 41, gone: true},
		{name: "after lines given to an empty file", file: filled, start: 1, end: 1, wantStart: 3, wantEnd: 3},
		{name: "in a renamed file, as in any other", file: code.FileDiff{Status: code.FileRenamed, Path: "b.go", OldPath: "a.go", Hunks: changed.Hunks},
			start: 10, end: 10, wantStart: 12, wantEnd: 12},
		{name: "in a renamed file that changed nothing, where it was", file: code.FileDiff{Status: code.FileRenamed, Path: "b.go", OldPath: "a.go"},
			start: 10, end: 10, wantStart: 10, wantEnd: 10},
		{name: "in a deleted file, gone", file: code.FileDiff{Status: code.FileDeleted, Path: "a.go", Hunks: []code.Hunk{hunkOf(1, 0, "--")}}, start: 1, end: 1,
			gone: true},
		{name: "in a file the diff couldn't hold, gone", file: code.FileDiff{Status: code.FileModified, Path: "a.go", Truncated: true}, start: 1, end: 1,
			gone: true},
		{name: "in a binary file, gone", file: code.FileDiff{Status: code.FileModified, Path: "a.png", Binary: true}, start: 1, end: 1, gone: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, ok := tt.file.Relocate(tt.start, tt.end)
			if ok == tt.gone || start != tt.wantStart || end != tt.wantEnd {
				t.Errorf("Relocate(%d, %d) = %d, %d, %t, want %d, %d, %t", tt.start, tt.end, start, end, ok, tt.wantStart, tt.wantEnd, !tt.gone)
			}
		})
	}
}

// withPositions gives withDiffs' fixture commit 8, which holds README.md as feature/x's head does, beside a file of
// its own, and binary, a branch at 10 on main's 9, which changes one binary file and deletes another.
func withPositions(f *fixture) *fixture {
	withDiffs(f)
	f.objects.Commit(sha(8), map[string]string{"README.md": "# Hi\n", "notes.txt": "Note\n"})
	f.objects.Commit(sha(9), map[string]string{"logo.png": "one\n", "icon.png": "one\n"}, "trunk")
	f.objects.Commit(sha(10), map[string]string{"logo.png": "two\n"})
	f.objects.Binary = []string{"logo.png", "icon.png"}
	f.store.SetBranch(f.repo, "binary", sha(10))
	f.store.UpdateBranch(f.repo, "binary", func(b *code.Branch) { b.Base = "trunk" })
	return f
}

func TestBranchPositions(t *testing.T) {
	at := func(n int, path string, line int) code.Anchor {
		return code.Anchor{SHA: sha(n), Path: path, StartLine: line, EndLine: line}
	}
	position := func(side code.Side, n int, path string, line int) *code.Position {
		return &code.Position{Side: side, SHA: sha(n), Path: path, StartLine: line, EndLine: line}
	}
	tests := []struct {
		name      string
		branch    string
		anchors   []code.Anchor
		want      []*code.Position
		wantDiffs int
	}{
		{name: "at the head, where it is", branch: "feature/x", anchors: []code.Anchor{at(6, "README.md", 1)},
			want: []*code.Position{position(code.SideHead, 6, "README.md", 1)}},
		{name: "in a file the pushes since left alone, at the head", branch: "feature/x", anchors: []code.Anchor{at(8, "README.md", 1)},
			want: []*code.Position{position(code.SideHead, 6, "README.md", 1)}, wantDiffs: 1},
		{name: "a line the branch removes, at its base", branch: "feature/x", anchors: []code.Anchor{at(5, "a.txt", 2), at(1, "README.md", 1)},
			want: []*code.Position{position(code.SideBase, 5, "a.txt", 2), position(code.SideBase, 5, "README.md", 1)},
			// 5 to the head, held to a.txt, then whole for a rename; 1 to the head; the diff's base; 1 to the base
			wantDiffs: 5},
		{name: "a line rewritten since, on neither side", branch: "feature/x", anchors: []code.Anchor{at(4, "a.txt", 1), at(8, "notes.txt", 1)},
			want: []*code.Position{nil, nil}, wantDiffs: 8},
		{name: "a commit the repository lost", branch: "feature/x", anchors: []code.Anchor{at(7, "README.md", 1)}, want: []*code.Position{nil},
			wantDiffs: 3},
		{name: "several threads of a file cost one diff", branch: "feature/x",
			anchors: []code.Anchor{at(8, "README.md", 1), {SHA: sha(8), Path: "README.md", StartLine: 1, EndLine: 3}, at(8, "README.md", 7)},
			want: []*code.Position{position(code.SideHead, 6, "README.md", 1), {Side: code.SideHead, SHA: sha(6), Path: "README.md", StartLine: 1, EndLine: 3},
				position(code.SideHead, 6, "README.md", 7)}, wantDiffs: 1},
		{name: "a file whose change can't be read, on neither side, though the base holds the line", branch: "binary",
			anchors: []code.Anchor{at(9, "logo.png", 1)}, want: []*code.Position{nil}, wantDiffs: 1},
		{name: "a file the branch deletes whose change can't be read, at its base", branch: "binary",
			anchors: []code.Anchor{at(9, "icon.png", 1)}, want: []*code.Position{position(code.SideBase, 9, "icon.png", 1)}, wantDiffs: 3},
		{name: "the default branch has no diff to be in", branch: "main", anchors: []code.Anchor{at(5, "a.txt", 1)}, want: []*code.Position{nil}},
		{name: "no anchors", branch: "feature/x", want: []*code.Position{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withPositions(newFixture())
			got, err := f.service.BranchPositions(t.Context(), f.max, f.repo, tt.branch, tt.anchors)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("BranchPositions() = %s, want %s", positions(got), positions(tt.want))
			}
			if len(f.objects.Diffs) != tt.wantDiffs {
				t.Errorf("asked Git for %d diffs, want %d: %v", len(f.objects.Diffs), tt.wantDiffs, f.objects.Diffs)
			}
		})
	}
}

// positions writes list for a failure's message.
func positions(list []*code.Position) []any {
	out := make([]any, len(list))
	for i, p := range list {
		if p != nil {
			out[i] = *p
		}
	}
	return out
}

func TestBranchPositionsAreKept(t *testing.T) {
	f := withPositions(newFixture())
	anchors := []code.Anchor{{SHA: sha(8), Path: "README.md", StartLine: 1, EndLine: 1}}
	for range 3 {
		if _, err := f.service.BranchPositions(t.Context(), f.max, f.repo, "feature/x", anchors); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.objects.Diffs) != 1 {
		t.Errorf("asked Git for %d diffs over three reads, want 1", len(f.objects.Diffs))
	}
}

func TestBranchPositionsRefused(t *testing.T) {
	failed := errors.New("the Git server is away")
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		fail    error
		wantErr error
	}{
		{name: "a viewer who doesn't read the repository finds none", viewer: func(f *fixture) code.Viewer { return f.nia }, wantErr: repos.ErrNotFound},
		{name: "a Git server that fails", viewer: func(f *fixture) code.Viewer { return f.max }, fail: failed, wantErr: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withPositions(newFixture())
			f.objects.Fail = tt.fail
			_, err := f.service.BranchPositions(t.Context(), tt.viewer(f), f.repo, "feature/x", []code.Anchor{{SHA: sha(8), Path: "README.md", StartLine: 1, EndLine: 1}})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("BranchPositions() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}
