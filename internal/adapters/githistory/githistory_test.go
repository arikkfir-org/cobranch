package githistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
)

// repository is a repository the git CLI wrote, which every snapshot's workspace is, and the objects the tests expect
// of it, by name.
type repository struct {
	t    *testing.T
	dir  string
	err  error
	shas map[string]string
	when int
}

func (r *repository) Open(context.Context, uuid.UUID, git.Snapshot) (string, func(), error) {
	return r.dir, func() {}, r.err
}

// git runs the git CLI in the repository, as a committer of its own at a time later than the last, and returns what
// it printed.
func (r *repository) git(args ...string) string {
	r.t.Helper()
	return r.gitIn("", args...)
}

// gitIn runs the git CLI as git does, with stdin as its input.
func (r *repository) gitIn(stdin string, args ...string) string {
	r.t.Helper()
	r.when++
	date := fmt.Sprintf("2026-01-01T00:00:%02dZ", r.when)
	cmd := exec.CommandContext(r.t.Context(), "git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Olivia", "GIT_AUTHOR_EMAIL=olivia@example.com",
		"GIT_COMMITTER_NAME=Olivia", "GIT_COMMITTER_EMAIL=olivia@example.com", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// write writes content at path in the repository's work tree and stages it.
func (r *repository) write(path, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", path)
}

// commit commits what is staged as name, with name as its message.
func (r *repository) commit(name string) {
	r.t.Helper()
	r.git("commit", "-q", "-m", name)
	r.shas[name] = r.git("rev-parse", "HEAD")
}

// newRepository writes a history with a root commit on main (two paths of one content, a key, and a submodule), a
// commit on side that changes a file, one on main that deletes the key and adds a file, the merge of side into main
// that brings nothing new, a lightweight tag v0 and an annotated tag v1.
func newRepository(t *testing.T) *repository {
	t.Helper()
	r := &repository{t: t, dir: t.TempDir(), shas: map[string]string{}}
	r.git("init", "-q", "--initial-branch=main")
	r.write("a.txt", "alpha\n")
	r.write("dup/a.txt", "alpha\n")
	r.write("key.txt", "the key\n")
	r.git("update-index", "--add", "--cacheinfo", "160000,1234567890123456789012345678901234567890,vendor/lib")
	r.commit("first")
	r.git("checkout", "-q", "-b", "side")
	r.write("a.txt", "alpha two\n")
	r.commit("second")
	r.git("checkout", "-q", "main")
	r.git("rm", "-q", "key.txt")
	r.write("c.txt", "gamma\n")
	r.commit("third")
	r.git("merge", "-q", "--no-ff", "-m", "merge", "side")
	r.shas["merge"] = r.git("rev-parse", "HEAD")
	r.git("tag", "v0", r.shas["first"])
	r.git("tag", "-a", "-m", "release one", "v1")
	for _, name := range []string{"a.txt", "a2.txt", "key.txt", "c.txt", "v1"} {
		spec := map[string]string{"a.txt": "first:a.txt", "a2.txt": "second:a.txt", "key.txt": "first:key.txt", "c.txt": "third:c.txt", "v1": "refs/tags/v1"}[name]
		commit, path, _ := strings.Cut(spec, ":")
		if path != "" {
			spec = r.shas[commit] + ":" + path
		}
		r.shas[name] = r.git("rev-parse", spec)
	}
	return r
}

// file is the file the tests expect for a blob of the repository.
func (r *repository) file(blob, commit, path, content string, maxFileSize int64) publication.Object {
	o := publication.Object{Kind: publication.ObjectFile, SHA: r.shas[blob], Commit: r.shas[commit], Path: path, Size: int64(len(content))}
	if o.Size <= maxFileSize {
		o.Content = []byte(content)
	}
	return o
}

// want is everything the tests expect Walk to visit, in order, with no content of a file larger than maxFileSize.
func (r *repository) want(maxFileSize int64) []publication.Object {
	out := []publication.Object{
		r.file("a.txt", "first", "a.txt", "alpha\n", maxFileSize),
		r.file("key.txt", "first", "key.txt", "the key\n", maxFileSize),
		r.file("a2.txt", "second", "a.txt", "alpha two\n", maxFileSize),
		r.file("c.txt", "third", "c.txt", "gamma\n", maxFileSize),
	}
	for _, name := range []string{"merge", "third", "second", "first"} {
		out = append(out, publication.Object{Kind: publication.ObjectCommit, SHA: r.shas[name], Commit: r.shas[name], Size: int64(len(name) + 1),
			Content: []byte(name + "\n")})
	}
	tag := r.git("cat-file", "tag", r.shas["v1"]) + "\n"
	return append(out, publication.Object{Kind: publication.ObjectTag, SHA: r.shas["v1"], Path: "refs/tags/v1", Size: int64(len(tag)), Content: []byte(tag)})
}

func TestWalk(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	for _, tc := range []struct {
		name        string
		maxFileSize int64
	}{
		{name: "every file's content", maxFileSize: publication.MaxFileSize},
		{name: "no content of a file over the limit", maxFileSize: 6},
		{name: "no content of any file", maxFileSize: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []publication.Object
			err := New("", r).Walk(t.Context(), uuid.New(), git.Snapshot{}, tc.maxFileSize, func(o publication.Object) error {
				got = append(got, o)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			want := r.want(tc.maxFileSize)
			if len(got) != len(want) {
				t.Fatalf("visited %d objects, want %d: %+v", len(got), len(want), got)
			}
			for i := range want {
				if got[i].Kind != want[i].Kind || got[i].SHA != want[i].SHA || got[i].Commit != want[i].Commit || got[i].Path != want[i].Path ||
					got[i].Size != want[i].Size || string(got[i].Content) != string(want[i].Content) || (got[i].Content == nil) != (want[i].Content == nil) {
					t.Errorf("object %d = %+v, want %+v", i, got[i], want[i])
				}
			}
		})
	}
}

// TestWalkReadsWhatTagsName visits what tags reach that no commit brings in: a blob a lightweight tag names, the files
// of a tree an annotated tag names, but the one a commit brought in, and an annotated tag that names another, after
// what the repository's commits bring in.
func TestWalkReadsWhatTagsName(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.shas["leak"] = r.gitIn("leaked key\n", "hash-object", "-w", "--stdin")
	r.git("tag", "leak", r.shas["leak"])
	r.shas["app.yml"] = r.gitIn("token: x\n", "hash-object", "-w", "--stdin")
	r.shas["conf"] = r.gitIn("100644 blob "+r.shas["app.yml"]+"\tapp.yml\n", "mktree")
	tree := r.gitIn("040000 tree "+r.shas["conf"]+"\tconf\n100644 blob "+r.shas["a.txt"]+"\ta.txt\n", "mktree")
	r.git("tag", "-a", "-m", "a tree", "tree", tree)
	r.git("tag", "-a", "-m", "names v1", "outer", "v1")
	r.shas["outer"], r.shas["tree"] = r.git("rev-parse", "refs/tags/outer"), r.git("rev-parse", "refs/tags/tree")
	tagObject := func(name, ref string) publication.Object {
		text := r.git("cat-file", "tag", r.shas[name]) + "\n"
		return publication.Object{Kind: publication.ObjectTag, SHA: r.shas[name], Path: ref, Size: int64(len(text)), Content: []byte(text)}
	}
	want := r.want(publication.MaxFileSize)
	want = append(want[:len(want)-1],
		publication.Object{Kind: publication.ObjectFile, SHA: r.shas["leak"], Path: "refs/tags/leak", Size: 11, Content: []byte("leaked key\n")},
		tagObject("outer", "refs/tags/outer"),
		tagObject("v1", "refs/tags/outer"),
		tagObject("tree", "refs/tags/tree"),
		publication.Object{Kind: publication.ObjectFile, SHA: r.shas["app.yml"], Path: "refs/tags/tree:conf/app.yml", Size: 9, Content: []byte("token: x\n")},
		want[len(want)-1])
	var got []publication.Object
	if err := New("", r).Walk(t.Context(), uuid.New(), git.Snapshot{}, publication.MaxFileSize, func(o publication.Object) error {
		got = append(got, o)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("visited %d objects, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || got[i].SHA != want[i].SHA || got[i].Commit != want[i].Commit || got[i].Path != want[i].Path ||
			got[i].Size != want[i].Size || string(got[i].Content) != string(want[i].Content) {
			t.Errorf("object %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWalkStops(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	errStop := errors.New("stop")
	errOpen := errors.New("no workspace")
	for _, tc := range []struct {
		name    string
		stopAt  publication.ObjectKind
		openErr error
		wantErr error
	}{
		{name: "a file's visit fails", stopAt: publication.ObjectFile, wantErr: errStop},
		{name: "a commit's visit fails", stopAt: publication.ObjectCommit, wantErr: errStop},
		{name: "a tag's visit fails", stopAt: publication.ObjectTag, wantErr: errStop},
		{name: "the workspace fails", openErr: errOpen, wantErr: errOpen},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspaces := &repository{t: t, dir: r.dir, err: tc.openErr}
			var visited []publication.ObjectKind
			err := New("", workspaces).Walk(t.Context(), uuid.New(), git.Snapshot{}, publication.MaxFileSize, func(o publication.Object) error {
				visited = append(visited, o.Kind)
				if o.Kind == tc.stopAt {
					return errStop
				}
				return nil
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Walk = %v, want %v", err, tc.wantErr)
			}
			if tc.stopAt != "" && visited[len(visited)-1] != tc.stopAt {
				t.Errorf("visited %v after the failed visit", visited)
			}
		})
	}
}

// TestWalkTooLarge stops at a commit, a tag or a record of git's larger than the history reads: the repository's
// records are under 100 bytes, its commits between 150 and 300, and the tag big that one case adds over 1,000.
func TestWalkTooLarge(t *testing.T) {
	t.Parallel()
	r, tagged := newRepository(t), newRepository(t)
	tagged.git("tag", "-a", "-m", strings.Repeat("a long message ", 70), "big")
	for _, tc := range []struct {
		name           string
		repository     *repository
		maxMessageSize int64
		wantObject     string
	}{
		{name: "a record of git's", repository: r, maxMessageSize: 4, wantObject: "a record of git diff-tree"},
		{name: "a commit", repository: r, maxMessageSize: 150, wantObject: "commit "},
		{name: "a tag", repository: tagged, maxMessageSize: 600, wantObject: "tag refs/tags/big"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New("", tc.repository)
			h.maxMessageSize = tc.maxMessageSize
			var visited []publication.ObjectKind
			err := h.Walk(t.Context(), uuid.New(), git.Snapshot{}, publication.MaxFileSize, func(o publication.Object) error {
				visited = append(visited, o.Kind)
				return nil
			})
			var tooLarge *publication.TooLargeError
			if !errors.As(err, &tooLarge) || !strings.HasPrefix(tooLarge.Object, tc.wantObject) || tooLarge.Size <= tc.maxMessageSize {
				t.Fatalf("Walk = %v after %v, want %s too large", err, visited, tc.wantObject)
			}
		})
	}
}

func TestWalkFailsWithoutGit(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	err := New(filepath.Join(t.TempDir(), "no-git"), r).Walk(t.Context(), uuid.New(), git.Snapshot{}, publication.MaxFileSize, func(publication.Object) error {
		return nil
	})
	if err == nil {
		t.Fatal("Walk with no git CLI succeeded")
	}
}

// added is newRepository's history with, on top of main, two commits no ref names, which change a.txt, add b.txt with
// a content main holds already and add d.txt; an annotated tag of the second, and an annotated tag of a tree that holds
// a file no commit brings in beside one main holds.
func added(t *testing.T) *repository {
	t.Helper()
	r := newRepository(t)
	r.git("checkout", "-q", "--detach", "main")
	r.write("a.txt", "alpha four\n")
	r.write("b.txt", "alpha\n")
	r.commit("fourth")
	r.write("d.txt", "delta\n")
	r.commit("fifth")
	r.git("tag", "-a", "-m", "release two", "v2")
	r.shas["v2"] = r.git("rev-parse", "refs/tags/v2")
	r.shas["leak"] = r.gitIn("leaked key\n", "hash-object", "-w", "--stdin")
	tree := r.gitIn("100644 blob "+r.shas["leak"]+"\tleak.txt\n100644 blob "+r.shas["a.txt"]+"\ta.txt\n", "mktree")
	r.git("tag", "-a", "-m", "a tree", "tree", tree)
	r.shas["tree"] = r.git("rev-parse", "refs/tags/tree")
	r.git("update-ref", "-d", "refs/tags/v2")
	r.git("update-ref", "-d", "refs/tags/tree")
	r.git("checkout", "-q", "main")
	for name, spec := range map[string]string{"a4.txt": r.shas["fourth"] + ":a.txt", "d.txt": r.shas["fifth"] + ":d.txt"} {
		r.shas[name] = r.git("rev-parse", spec)
	}
	return r
}

// TestWalkAdded visits what updates bring that the repository's refs don't reach yet, as added writes them. It reads
// the repository through GIT_DIR in the environment alone, as a push's hook reads its quarantine.
func TestWalkAdded(t *testing.T) {
	t.Parallel()
	r := added(t)
	tagObject := func(name, ref string) publication.Object {
		text := r.git("cat-file", "tag", r.shas[name]) + "\n"
		return publication.Object{Kind: publication.ObjectTag, SHA: r.shas[name], Path: ref, Size: int64(len(text)), Content: []byte(text)}
	}
	commitObject := func(name string) publication.Object {
		return publication.Object{Kind: publication.ObjectCommit, SHA: r.shas[name], Commit: r.shas[name], Size: int64(len(name) + 1), Content: []byte(name + "\n")}
	}
	updates := []git.RefUpdate{
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: r.shas["fifth"]},
		{Name: "refs/tags/v2", Old: git.ZeroSHA, New: r.shas["v2"]},
		{Name: "refs/tags/tree", Old: git.ZeroSHA, New: r.shas["tree"]},
		{Name: "refs/heads/side", Old: r.shas["second"], New: git.ZeroSHA},
	}
	for _, tc := range []struct {
		name    string
		updates []git.RefUpdate
		want    []publication.Object
	}{
		{name: "new commits and tags", updates: updates, want: []publication.Object{
			r.file("a4.txt", "fourth", "a.txt", "alpha four\n", publication.MaxFileSize),
			r.file("d.txt", "fifth", "d.txt", "delta\n", publication.MaxFileSize),
			{Kind: publication.ObjectFile, SHA: r.shas["leak"], Path: "leak.txt", Size: 11, Content: []byte("leaked key\n")},
			commitObject("fifth"),
			commitObject("fourth"),
			tagObject("v2", "refs/tags/v2"),
			tagObject("tree", "refs/tags/tree"),
		}},
		{name: "a branch moved to a commit main holds", updates: []git.RefUpdate{{Name: "refs/heads/side", Old: r.shas["second"], New: r.shas["third"]}}},
		{name: "deletions alone", updates: updates[3:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got []publication.Object
			err := New("", nil).WalkAdded(t.Context(), t.TempDir(), []string{"GIT_DIR=" + filepath.Join(r.dir, ".git")}, tc.updates, publication.MaxFileSize,
				func(o publication.Object) error {
					got = append(got, o)
					return nil
				})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("visited %d objects, want %d: %+v", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i].Kind != tc.want[i].Kind || got[i].SHA != tc.want[i].SHA || got[i].Commit != tc.want[i].Commit || got[i].Path != tc.want[i].Path ||
					got[i].Size != tc.want[i].Size || string(got[i].Content) != string(tc.want[i].Content) {
					t.Errorf("object %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestWalkAddedStops stops at the first visit that fails, at a commit larger than the history reads, and when git
// can't read the repository.
func TestWalkAddedStops(t *testing.T) {
	t.Parallel()
	r := newRepository(t)
	r.git("checkout", "-q", "--detach", "main")
	r.write("e.txt", "epsilon\n")
	r.commit("sixth")
	r.git("checkout", "-q", "main")
	updates := []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: r.shas["sixth"]}}
	errStop := errors.New("stop")
	for _, tc := range []struct {
		name           string
		dir            string
		maxMessageSize int64
		stop           bool
		wantErr        func(error) bool
	}{
		{name: "a visit fails", dir: r.dir, maxMessageSize: publication.MaxMessageSize, stop: true, wantErr: func(err error) bool { return errors.Is(err, errStop) }},
		{name: "a commit too large", dir: r.dir, maxMessageSize: 150, wantErr: func(err error) bool {
			var tooLarge *publication.TooLargeError
			return errors.As(err, &tooLarge) && tooLarge.Object == "commit "+r.shas["sixth"]
		}},
		{name: "no repository", dir: t.TempDir(), maxMessageSize: publication.MaxMessageSize, wantErr: func(err error) bool { return err != nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := New("", nil)
			h.maxMessageSize = tc.maxMessageSize
			err := h.WalkAdded(t.Context(), tc.dir, []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(tc.dir)}, updates, publication.MaxFileSize,
				func(publication.Object) error {
					if tc.stop {
						return errStop
					}
					return nil
				})
			if !tc.wantErr(err) {
				t.Fatalf("WalkAdded = %v", err)
			}
		})
	}
}
