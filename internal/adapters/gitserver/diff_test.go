package gitserver_test

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
)

// diffed is the browsed repository with the commits the diff's tests read: prepared, on main's merge, adds a file
// with a section heading Git finds; changes, on prepared, changes files every way a diff tells, spaced, on changes,
// indents code.txt further and changes new.txt's lines, one only in its whitespace, and main gains later after
// prepared; limits passes every limit of a diff's hunks, and many the limit of its files; and unrelated shares no
// history with main.
type diffed struct {
	*browsed
	prepared, changes, spaced, later, limits, many, unrelated string
}

func newDiffed(t *testing.T) *diffed {
	t.Helper()
	d := &diffed{browsed: newBrowsed(t)}
	dir := d.dir
	mustGit(t, dir, "checkout", "-q", "--detach", d.merge)
	d.prepared = commit(t, dir, "code.txt", "func main\n"+numbered("  line %d\n", 2, 12))
	write(t, dir, "code.txt", "func main\n"+numbered("  line %d\n", 2, 8)+"  line nine\n"+numbered("  line %d\n", 10, 12))
	write(t, dir, "README.md", "# Website\nNo newline")
	write(t, dir, "logo.png", "\x89PNG\r\n\x1a\n\x00\x02")
	write(t, dir, "new.txt", "One\nTwo\n")
	mustGit(t, dir, "mv", "docs/guide.md", "docs/manual.md")
	mustGit(t, dir, "rm", "-q", "big.txt", "link")
	write(t, dir, "link", "Now a file\n")
	if err := os.Chmod(filepath.Join(dir, "bin/tool"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.changes = commitPaths(t, dir, "Change", "README.md", "logo.png", "new.txt", "link", "code.txt", "bin/tool")
	write(t, dir, "code.txt", "func main\n"+numbered("    line %d\n", 2, 8)+"    line nine\n"+numbered("    line %d\n", 10, 12))
	write(t, dir, "new.txt", "One \nThree\n")
	d.spaced = commitPaths(t, dir, "Space", "code.txt", "new.txt")
	mustGit(t, dir, "checkout", "-q", "--detach", d.prepared)
	d.later = commit(t, dir, "main.txt", "Later\n")
	d.limits = d.commitLimits(t)
	d.many = d.commitMany(t)
	mustGit(t, dir, "checkout", "-q", "--orphan", "unrelated")
	mustGit(t, dir, "read-tree", "--empty")
	write(t, dir, "only.txt", "Alone\n")
	mustGit(t, dir, "add", "only.txt")
	mustGit(t, dir, "commit", "-q", "-m", "Unrelated")
	d.unrelated = strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	mustGit(t, dir, "push", "-q", "-f", "origin", d.later+":refs/heads/main", d.changes+":refs/heads/changes", d.spaced+":refs/heads/spaced",
		d.limits+":refs/heads/limits", d.many+":refs/heads/many", d.unrelated+":refs/heads/unrelated")
	return d
}

// commitLimits commits, on main's merge, a file past MaxFileDiffLines, then four that fill all but 2000 of
// MaxDiffLines and a fifth that passes it, and after them a binary file, an empty file and a file the reading never
// reaches.
func (d *diffed) commitLimits(t *testing.T) string {
	t.Helper()
	mustGit(t, d.dir, "checkout", "-q", "--detach", d.merge)
	write(t, d.dir, "0long.txt", numbered("%d\n", 1, code.MaxFileDiffLines+1))
	for i := 1; i <= 5; i++ {
		write(t, d.dir, fmt.Sprintf("a%d.txt", i), numbered("%d\n", 1, 4500))
	}
	write(t, d.dir, "z.bin", "\x00\x01\x02")
	write(t, d.dir, "zempty.txt", "")
	write(t, d.dir, "zz.txt", "Left out\n")
	return commitPaths(t, d.dir, "Limits", "0long.txt", "a1.txt", "a2.txt", "a3.txt", "a4.txt", "a5.txt", "z.bin", "zempty.txt", "zz.txt")
}

// commitMany commits, on main's merge, one file more than MaxDiffFiles.
func (d *diffed) commitMany(t *testing.T) string {
	t.Helper()
	mustGit(t, d.dir, "checkout", "-q", "--detach", d.merge)
	for i := range code.MaxDiffFiles + 1 {
		write(t, d.dir, fmt.Sprintf("many/f%04d", i), "x\n")
	}
	return commitPaths(t, d.dir, "Many", "many")
}

// commitPaths commits what changed at paths in dir's working tree, with what the index holds already, and returns
// the commit. Adding everything instead would delete main's submodule, which has no directory in the working tree.
func commitPaths(t *testing.T, dir, message string, paths ...string) string {
	t.Helper()
	mustGit(t, dir, append([]string{"add", "--"}, paths...)...)
	mustGit(t, dir, "commit", "-q", "-m", message)
	return strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
}

// numbered is format written for each number from first to last.
func numbered(format string, first, last int) string {
	var b strings.Builder
	for i := first; i <= last; i++ {
		_, _ = fmt.Fprintf(&b, format, i) // a Builder takes everything
	}
	return b.String()
}

// named is the commit a test's name stands for, or the name itself.
func (d *diffed) named(name string) string {
	switch name {
	case "prepared":
		return d.prepared
	case "changes":
		return d.changes
	case "spaced":
		return d.spaced
	case "later":
		return d.later
	case "limits":
		return d.limits
	case "many":
		return d.many
	case "unrelated":
		return d.unrelated
	}
	return d.browsed.named(name)
}

func TestInternalDiff(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	changed := []string{"modified README.md 100644>100644 +1-0 hunks 1", "deleted big.txt 100644> +0-1 truncated hunks 0",
		"modified bin/tool 100755>100644 +0-0 hunks 0", "modified code.txt 100644>100644 +1-1 hunks 1",
		"renamed docs/manual.md 100644>100644 +0-0 from docs/guide.md hunks 0", "type_changed link 120000>100644 +1-1 hunks 2",
		"modified logo.png 100644>100644 +0-0 binary hunks 0", "added new.txt >100644 +2-0 hunks 1"}
	tests := []struct {
		name                         string
		req                          code.DiffRequest
		wantBase, wantBaseTip        string
		want                         []string
		wantFiles, wantLeftOut       int
		wantAdditions, wantDeletions int
		wantErr                      error
	}{
		{name: "a commit, against its parent", req: code.DiffRequest{Base: "prepared", Head: "changes"}, wantBase: "prepared",
			want: changed, wantAdditions: 5, wantDeletions: 3},
		{name: "a branch, from its merge base with its base's tip", req: code.DiffRequest{Base: "main", Head: "changes", FromMergeBase: true},
			wantBase: "prepared", wantBaseTip: "later", want: changed, wantAdditions: 5, wantDeletions: 3},
		{name: "a root commit, against the empty tree", req: code.DiffRequest{Head: "first"},
			want: []string{"added README.md >100644 +1-0 hunks 1", "added big.txt >100644 +1-0 truncated hunks 0", "added bin/tool >100755 +1-0 hunks 1",
				"added docs/*.md >100644 +1-0 hunks 1", "added docs/guide.md >100644 +1-0 hunks 1", "added docs/with space ü.md >100644 +1-0 hunks 1",
				"added link >120000 +1-0 hunks 1", "added logo.png >100644 +0-0 binary hunks 0", "added vendor/lib >160000 +1-0 generated hunks 1"},
			wantAdditions: 8},
		{name: "a branch merged into its base shows nothing", req: code.DiffRequest{Base: "main", Head: "feature", FromMergeBase: true},
			wantBase: "feature", wantBaseTip: "later"},
		{name: "a branch that shares no history, against the empty tree", req: code.DiffRequest{Base: "main", Head: "unrelated", FromMergeBase: true},
			wantBaseTip: "later", want: []string{"added only.txt >100644 +1-0 hunks 1"}, wantAdditions: 1},
		{name: "hunks past the limits", req: code.DiffRequest{Base: "merge", Head: "limits"}, wantBase: "merge",
			want: []string{"added 0long.txt >100644 +5001-0 truncated hunks 0", "added a1.txt >100644 +4500-0 hunks 1", "added a2.txt >100644 +4500-0 hunks 1",
				"added a3.txt >100644 +4500-0 hunks 1", "added a4.txt >100644 +4500-0 hunks 1", "added a5.txt >100644 +4500-0 truncated hunks 0",
				"added z.bin >100644 +0-0 binary hunks 0", "added zempty.txt >100644 +0-0 hunks 0", "added zz.txt >100644 +1-0 truncated hunks 0"},
			wantAdditions: 5001 + 5*4500 + 1},
		{name: "files past the limit", req: code.DiffRequest{Base: "merge", Head: "many"}, wantBase: "merge",
			wantFiles: code.MaxDiffFiles, wantLeftOut: 1, wantAdditions: code.MaxDiffFiles + 1},
		{name: "a base that names nothing", req: code.DiffRequest{Base: "gone", Head: "changes"}, wantErr: code.ErrRefNotFound},
		{name: "a head that names nothing", req: code.DiffRequest{Head: "gone"}, wantErr: code.ErrRefNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.req
			req.Base, req.Head = d.named(req.Base), d.named(req.Head)
			got, err := d.client.Diff(d.ctx(t), website, req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Diff() error = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got.Base != d.named(tt.wantBase) || got.BaseTip != d.named(tt.wantBaseTip) || got.Head != req.Head {
				t.Errorf("Diff() from %q (tip %q) to %q, want from %q (tip %q) to %q", got.Base, got.BaseTip, got.Head, tt.wantBase,
					tt.wantBaseTip, tt.req.Head)
			}
			checkFiles(t, got, tt.want, tt.wantFiles)
			if got.FilesLeftOut != tt.wantLeftOut || got.Additions != tt.wantAdditions || got.Deletions != tt.wantDeletions {
				t.Errorf("Diff() left out %d files, +%d-%d, want %d, +%d-%d", got.FilesLeftOut, got.Additions, got.Deletions,
					tt.wantLeftOut, tt.wantAdditions, tt.wantDeletions)
			}
		})
	}
}

func TestInternalDiffHeldToPaths(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	tests := []struct {
		name          string
		req           code.DiffRequest
		want          []string
		wantAdditions int
	}{
		{name: "files", req: code.DiffRequest{Base: "prepared", Head: "changes", Paths: []string{"README.md", "new.txt"}},
			want: []string{"modified README.md 100644>100644 +1-0 hunks 1", "added new.txt >100644 +2-0 hunks 1"}, wantAdditions: 3},
		{name: "a directory, which holds every file under it", req: code.DiffRequest{Base: "prepared", Head: "changes", Paths: []string{"docs"}},
			want: []string{"renamed docs/manual.md 100644>100644 +0-0 from docs/guide.md hunks 0"}},
		{name: "a path taken as it is, not as a pattern", req: code.DiffRequest{Head: "first", Paths: []string{"docs/*.md"}},
			want: []string{"added docs/*.md >100644 +1-0 hunks 1"}, wantAdditions: 1},
		{name: "a name that paths only begin with", req: code.DiffRequest{Head: "first", Paths: []string{"doc"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.req
			req.Base, req.Head = d.named(req.Base), d.named(req.Head)
			got, err := d.client.Diff(d.ctx(t), website, req)
			if err != nil {
				t.Fatalf("Diff() error = %v", err)
			}
			checkFiles(t, got, tt.want, 0)
			if got.FilesLeftOut != 0 || got.Additions != tt.wantAdditions || got.Deletions != 0 {
				t.Errorf("Diff() left out %d files, +%d-%d, want none, +%d-0", got.FilesLeftOut, got.Additions, got.Deletions, tt.wantAdditions)
			}
		})
	}
}

func TestInternalDiffRefusesPaths(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	many := strings.Repeat("&path=a", code.MaxDiffPaths+1)
	for _, query := range []string{"path=", "path=../a", "path=a//b", "path=/a", many} {
		if status := d.status(t, "/diff?ref=changes&"+query); status != http.StatusBadRequest {
			t.Errorf("diff?%.40s answered %d, want %d", query, status, http.StatusBadRequest)
		}
	}
	if status := d.status(t, "/diff?ref=changes&path=docs&path=README.md"); status != http.StatusOK {
		t.Errorf("diff with paths answered %d, want %d", status, http.StatusOK)
	}
}

// A diff that ignores whitespace leaves out a file whose change is whitespace alone, and a line whose change is: its
// files, its counts and its hunks all follow, and a choice the Git server doesn't know is refused.
func TestInternalDiffIgnoringWhitespace(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	tests := []struct {
		name                         string
		req                          code.DiffRequest
		want                         []string
		wantLeftOut                  int
		wantAdditions, wantDeletions int
	}{
		{name: "whitespace shown", req: code.DiffRequest{Base: "changes", Head: "spaced"},
			want:          []string{"modified code.txt 100644>100644 +11-11 hunks 1", "modified new.txt 100644>100644 +2-2 hunks 1"},
			wantAdditions: 13, wantDeletions: 13},
		{name: "whitespace ignored", req: code.DiffRequest{Base: "changes", Head: "spaced", WhitespaceIgnored: true},
			want: []string{"modified new.txt 100644>100644 +1-1 hunks 1"}, wantAdditions: 1, wantDeletions: 1},
		{name: "whitespace ignored, counted alone", req: code.DiffRequest{Base: "changes", Head: "spaced", WhitespaceIgnored: true, CountsOnly: true},
			wantLeftOut: 1, wantAdditions: 1, wantDeletions: 1},
		{name: "whitespace ignored, a file changed every way", req: code.DiffRequest{Base: "prepared", Head: "changes", WhitespaceIgnored: true},
			want: []string{"modified README.md 100644>100644 +1-0 hunks 1", "deleted big.txt 100644> +0-1 truncated hunks 0",
				"modified bin/tool 100755>100644 +0-0 hunks 0", "modified code.txt 100644>100644 +1-1 hunks 1",
				"renamed docs/manual.md 100644>100644 +0-0 from docs/guide.md hunks 0", "type_changed link 120000>100644 +1-1 hunks 2",
				"modified logo.png 100644>100644 +0-0 binary hunks 0", "added new.txt >100644 +2-0 hunks 1"},
			wantAdditions: 5, wantDeletions: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.req
			req.Base, req.Head = d.named(req.Base), d.named(req.Head)
			got, err := d.client.Diff(d.ctx(t), website, req)
			if err != nil {
				t.Fatalf("Diff() error = %v", err)
			}
			checkFiles(t, got, tt.want, 0)
			if got.FilesLeftOut != tt.wantLeftOut || got.Additions != tt.wantAdditions || got.Deletions != tt.wantDeletions {
				t.Errorf("Diff() left out %d files, +%d-%d, want %d, +%d-%d", got.FilesLeftOut, got.Additions, got.Deletions,
					tt.wantLeftOut, tt.wantAdditions, tt.wantDeletions)
			}
		})
	}
	if status := d.status(t, "/diff?ref=spaced&whitespace=all"); status != http.StatusBadRequest {
		t.Errorf("diff?whitespace=all answered %d, want %d", status, http.StatusBadRequest)
	}
}

func TestInternalDiffCounts(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	tests := []struct {
		name    string
		req     code.DiffRequest
		want    code.Diff
		wantErr error
	}{
		{name: "a branch's, its files left out", req: code.DiffRequest{Base: "main", Head: "changes", FromMergeBase: true},
			want: code.Diff{Base: "prepared", BaseTip: "later", Head: "changes", FilesLeftOut: 8, Additions: 5, Deletions: 3}},
		{name: "past the files' limit", req: code.DiffRequest{Base: "merge", Head: "many"},
			want: code.Diff{Base: "merge", Head: "many", FilesLeftOut: code.MaxDiffFiles + 1, Additions: code.MaxDiffFiles + 1}},
		{name: "held to paths", req: code.DiffRequest{Base: "main", Head: "changes", FromMergeBase: true, Paths: []string{"code.txt", "new.txt"}},
			want: code.Diff{Base: "prepared", BaseTip: "later", Head: "changes", FilesLeftOut: 2, Additions: 3, Deletions: 1}},
		{name: "a head that names nothing", req: code.DiffRequest{Head: "gone"}, wantErr: code.ErrRefNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.req
			req.Base, req.Head, req.CountsOnly = d.named(req.Base), d.named(req.Head), true
			got, err := d.client.Diff(d.ctx(t), website, req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Diff() error = %v, want %v", err, tt.wantErr)
			}
			want := tt.want
			want.Base, want.BaseTip, want.Head = d.named(want.Base), d.named(want.BaseTip), d.named(want.Head)
			if err == nil && (len(got.Files) != 0 || got.Base != want.Base || got.BaseTip != want.BaseTip || got.Head != want.Head ||
				got.FilesLeftOut != want.FilesLeftOut || got.Additions != want.Additions || got.Deletions != want.Deletions) {
				t.Errorf("Diff() = %+v, want %+v", got, want)
			}
		})
	}
}

// checkObjects checks that each of d's files names the objects of its content before and after in full, but the
// side an added or a deleted file lacks.
func checkObjects(t *testing.T, d code.Diff) {
	t.Helper()
	for _, f := range d.Files {
		if (f.Status == code.FileAdded) != (f.OldObject == "") || (f.Status == code.FileDeleted) != (f.Object == "") {
			t.Errorf("Diff() %s %s: objects %q > %q", f.Status, f.Path, f.OldObject, f.Object)
		}
		for _, o := range []string{f.OldObject, f.Object} {
			if o != "" && code.ValidateSHA("object", o) != nil {
				t.Errorf("Diff() %s: object %q isn't a whole object name", f.Path, o)
			}
		}
	}
}

func TestInternalDiffHunks(t *testing.T) {
	t.Parallel()
	d := newDiffed(t)
	got, err := d.client.Diff(d.ctx(t), website, code.DiffRequest{Base: d.prepared, Head: d.changes})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		path string
		want []string
	}{
		{path: "README.md", want: []string{"-1,1 +1,2", " 1,1 # Website", "+0,2 No newline (no newline)"}},
		{path: "code.txt", want: []string{"-6,7 +6,7 func main", " 6,6   line 6", " 7,7   line 7", " 8,8   line 8", "-9,0   line 9",
			"+0,9   line nine", " 10,10   line 10", " 11,11   line 11", " 12,12   line 12"}},
		{path: "link", want: []string{"-1,1 +0,0", "-1,0 docs/guide.md (no newline)", "-0,0 +1,1", "+0,1 Now a file"}},
		{path: "new.txt", want: []string{"-0,0 +1,2", "+0,1 One", "+0,2 Two"}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			i := slices.IndexFunc(got.Files, func(f code.FileDiff) bool { return f.Path == tt.path })
			if i < 0 {
				t.Fatalf("Diff() lists no %s", tt.path)
			}
			var lines []string
			for _, h := range got.Files[i].Hunks {
				lines = append(lines, strings.TrimSpace(fmt.Sprintf("-%d,%d +%d,%d %s", h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Section)))
				for _, l := range h.Lines {
					lines = append(lines, lineSummary(l))
				}
			}
			if !slices.Equal(lines, tt.want) {
				t.Errorf("%s's hunks =\n%s\nwant\n%s", tt.path, strings.Join(lines, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

// checkFiles checks that d lists the files want summarizes, or, without want, wantFiles files, each naming its objects.
func checkFiles(t *testing.T, d code.Diff, want []string, wantFiles int) {
	t.Helper()
	checkObjects(t, d)
	if want == nil && wantFiles > 0 {
		if len(d.Files) != wantFiles {
			t.Errorf("Diff() lists %d files, want %d", len(d.Files), wantFiles)
		}
		return
	}
	var files []string
	for _, f := range d.Files {
		files = append(files, fileSummary(f))
	}
	if !slices.Equal(files, want) {
		t.Errorf("Diff() files =\n%s\nwant\n%s", strings.Join(files, "\n"), strings.Join(want, "\n"))
	}
}

// fileSummary is a file's change in a line a test compares.
func fileSummary(f code.FileDiff) string {
	s := fmt.Sprintf("%s %s %s>%s +%d-%d", f.Status, f.Path, f.OldMode, f.Mode, f.Additions, f.Deletions)
	if f.OldPath != "" {
		s += " from " + f.OldPath
	}
	if f.Binary {
		s += " binary"
	}
	if f.Truncated {
		s += " truncated"
	}
	if f.Generated {
		s += " generated"
	}
	return s + " hunks " + strconv.Itoa(len(f.Hunks))
}

// lineSummary is a hunk's line in a line a test compares: its kind as Git marks it, its numbers and its text.
func lineSummary(l code.DiffLine) string {
	mark := map[code.LineKind]string{code.LineContext: " ", code.LineAdded: "+", code.LineRemoved: "-"}[l.Kind]
	s := fmt.Sprintf("%s%d,%d %s", mark, l.Old, l.New, l.Text)
	if l.NoNewline {
		s += " (no newline)"
	}
	return s
}

// A thread's lines are followed from the commit it names to the branch's head through the diff between the two
// (code.FileDiff's Relocate), however many pushes lie between: past what was added and removed before them, to the
// line that took a rewritten one's place, into a renamed file, and from a commit a forced push left behind.
func TestInternalDiffRelocatesLines(t *testing.T) {
	t.Parallel()
	b := newBrowsed(t)
	dir := b.dir
	mustGit(t, dir, "checkout", "-q", "--detach", b.merge)
	anchored := commit(t, dir, "lines.txt", numbered("line %d\n", 1, 30))
	lost := commit(t, dir, "lines.txt", numbered("line %d\n", 1, 2)+"line three\n"+numbered("line %d\n", 4, 30))
	mustGit(t, dir, "push", "-q", "-f", "origin", lost+":refs/heads/moved")
	mustGit(t, dir, "checkout", "-q", "--detach", anchored)
	pushed := commit(t, dir, "lines.txt", "new 1\nnew 2\n"+numbered("line %d\n", 1, 9)+numbered("line %d\n", 11, 19)+"line twenty\n"+numbered("line %d\n", 21, 30))
	mustGit(t, dir, "mv", "lines.txt", "moved.txt")
	write(t, dir, "moved.txt", "new 1\nnew 2\n"+numbered("line %d\n", 1, 9)+numbered("line %d\n", 11, 19)+"line twenty\n"+numbered("line %d\n", 21, 31))
	renamed := commitPaths(t, dir, "Rename", "moved.txt")
	mustGit(t, dir, "push", "-q", "-f", "origin", renamed+":refs/heads/moved")
	tests := []struct {
		name               string
		from, to           string
		paths              []string
		start, end         int
		wantPath           string
		wantStart, wantEnd int
		rewritten, gone    bool
	}{
		{name: "below lines a push added", from: anchored, to: pushed, start: 5, end: 6, wantPath: "lines.txt", wantStart: 7, wantEnd: 8},
		{name: "a line a push removed", from: anchored, to: pushed, start: 10, end: 10, wantPath: "lines.txt", gone: true},
		{name: "between a push's changes", from: anchored, to: pushed, start: 15, end: 15, wantPath: "lines.txt", wantStart: 16, wantEnd: 16},
		{name: "a line a push rewrote, the line in its place", from: anchored, to: pushed, start: 20, end: 20, wantPath: "lines.txt", wantStart: 21, wantEnd: 21,
			rewritten: true},
		{name: "below every change", from: anchored, to: pushed, start: 30, end: 30, wantPath: "lines.txt", wantStart: 31, wantEnd: 31},
		{name: "two pushes on, in the renamed file", from: anchored, to: renamed, start: 5, end: 5, wantPath: "moved.txt", wantStart: 7, wantEnd: 7},
		{name: "a diff held to the old path sees a deleted file, not a rename", from: anchored, to: renamed, paths: []string{"lines.txt"}, start: 5, end: 5,
			wantPath: "lines.txt", gone: true},
		{name: "from a commit a forced push left behind", from: lost, to: renamed, start: 5, end: 5, wantPath: "moved.txt", wantStart: 7, wantEnd: 7},
		{name: "a line only the commit left behind had, the line in its place", from: lost, to: renamed, start: 3, end: 3, wantPath: "moved.txt", wantStart: 5,
			wantEnd: 5, rewritten: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := b.client.Diff(b.ctx(t), website, code.DiffRequest{Base: tt.from, Head: tt.to, Paths: tt.paths})
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(d.Files, func(f code.FileDiff) bool { return f.Path == "lines.txt" || f.OldPath == "lines.txt" })
			if i < 0 {
				t.Fatalf("Diff() lists no lines.txt: %v", d.Files)
			}
			start, end, rewritten, ok := d.Files[i].Relocate(tt.start, tt.end)
			if d.Files[i].Path != tt.wantPath || ok == tt.gone || start != tt.wantStart || end != tt.wantEnd || rewritten != tt.rewritten {
				t.Errorf("lines %d to %d are at %s %d to %d, %t; want %s %d to %d, %t", tt.start, tt.end, d.Files[i].Path, start, end, ok,
					tt.wantPath, tt.wantStart, tt.wantEnd, !tt.gone)
			}
		})
	}
}

// A diff marks the files Cobranch recognizes as generated: by what .gitattributes says of them, by their paths, and
// by a marker in their first lines, whether the change shows those lines or not, after a file past the most it reads
// of one and before a file the change deletes.
func TestInternalDiffMarksGenerated(t *testing.T) {
	t.Parallel()
	b := newBrowsed(t)
	marker := "// Code generated by gen. DO NOT EDIT.\n"
	mustGit(t, b.dir, "checkout", "-q", "--detach", b.merge)
	write(t, b.dir, "kept.go", marker+numbered("var v%d = 0\n", 1, 20))
	write(t, b.dir, "gone.go", marker+numbered("const gone%d = 0\n", 1, 10)) // unlike the others, so Git doesn't take its deletion for a rename
	attributes := "docs/api.md linguist-generated\n*.tmpl -linguist-generated\nlegacy.go linguist-generated=false\n"
	write(t, b.dir, ".gitattributes", attributes)
	base := commitPaths(t, b.dir, "Base", "kept.go", "gone.go", ".gitattributes")
	write(t, b.dir, ".gitattributes", attributes+"hand.go linguist-generated\n") // the change's own, which marks nothing
	write(t, b.dir, "docs/api.md", "# API\n")
	write(t, b.dir, "header.go.tmpl", marker)
	write(t, b.dir, "legacy.go", marker+"package x\n")
	write(t, b.dir, "big.go", marker+numbered("var w%d = 0\n", 1, 2000))
	write(t, b.dir, "large.go", marker+numbered("var x%d = 0\n", 1, 6000)) // past what the batch reads whole
	write(t, b.dir, "package-lock.json", "{}\n")
	write(t, b.dir, "hand.go", "package x\n")
	write(t, b.dir, "kept.go", marker+numbered("var v%d = 0\n", 1, 19)+"var v20 = 1\n")
	mustGit(t, b.dir, "rm", "-q", "gone.go")
	head := commitPaths(t, b.dir, "Generated", ".gitattributes", "docs/api.md", "header.go.tmpl", "legacy.go", "big.go", "large.go",
		"package-lock.json", "hand.go", "kept.go")
	mustGit(t, b.dir, "push", "-q", "origin", head+":refs/heads/generated")
	got, err := b.client.Diff(b.ctx(t), website, code.DiffRequest{Base: base, Head: head})
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	want := map[string]bool{".gitattributes": false, "docs/api.md": true, "gone.go": true, "hand.go": false, "header.go.tmpl": false,
		"kept.go": true, "big.go": true, "large.go": true, "legacy.go": false, "package-lock.json": true}
	generated := map[string]bool{}
	for _, f := range got.Files {
		generated[f.Path] = f.Generated
	}
	if !maps.Equal(generated, want) {
		t.Errorf("Diff() marks generated %v, want %v", generated, want)
	}
}
