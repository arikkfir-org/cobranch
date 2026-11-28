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
	r.when++
	date := fmt.Sprintf("2026-01-01T00:00:%02dZ", r.when)
	cmd := exec.CommandContext(r.t.Context(), "git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Olivia", "GIT_AUTHOR_EMAIL=olivia@example.com",
		"GIT_COMMITTER_NAME=Olivia", "GIT_COMMITTER_EMAIL=olivia@example.com", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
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
