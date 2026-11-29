package mirrorremote

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cobranch.dev/internal/services/mirrors"
)

// commitFiles adds a commit to branch, which it creates on main's head when the repository has none, whose tree is its
// parent's with a file of size random bytes under each of names.
func (s sourceRepo) commitFiles(branch string, size int, names ...string) {
	s.t.Helper()
	parent := s.git("rev-parse", "refs/heads/main")
	if head, err := exec.CommandContext(s.t.Context(), "git", "--git-dir="+s.dir, "rev-parse", "-q", "--verify", "refs/heads/"+branch).Output(); err == nil {
		parent = strings.TrimSpace(string(head))
	}
	tree := s.git("ls-tree", parent)
	for _, name := range names {
		content := make([]byte, size)
		_, _ = rand.Read(content) // crypto/rand never fails
		path := filepath.Join(s.t.TempDir(), "file")
		if err := os.WriteFile(path, content, 0o600); err != nil {
			s.t.Fatal(err)
		}
		tree += "\n100644 blob " + s.git("hash-object", "-w", path) + "\t" + name
	}
	mktree := exec.CommandContext(s.t.Context(), "git", "--git-dir="+s.dir, "mktree")
	mktree.Stdin = strings.NewReader(strings.TrimSpace(tree) + "\n")
	treeSHA, err := mktree.Output()
	if err != nil {
		s.t.Fatalf("git mktree: %v", err)
	}
	s.git("update-ref", "refs/heads/"+branch, s.git("commit-tree", "-m", "add "+strings.Join(names, ", "), "-p", parent, strings.TrimSpace(string(treeSHA))))
}

// countPushes has the bare repository at dir count the pushes it takes, and returns how many it took so far.
func countPushes(t *testing.T, dir string) func() int {
	t.Helper()
	log := filepath.Join(t.TempDir(), "pushes")
	hook := "#!/bin/sh\necho push >> " + shellQuote(log) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "hooks", "post-receive"), []byte(hook), 0o700); err != nil { //nolint:gosec // a hook runs
		t.Fatal(err)
	}
	return func() int {
		out, err := os.ReadFile(log) //nolint:gosec // the test's own file
		if os.IsNotExist(err) {
			return 0
		} else if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(out), "push")
	}
}

// limitCase is a sync to a remote whose host has limits, of a source the case prepares.
type limitCase struct {
	name string
	// prepare adds to the source, and to the remote at dir, what the case syncs.
	prepare   func(source sourceRepo, dir string)
	limits    mirrors.Limits
	wantErr   string
	wantSteps bool
}

// commitParts adds count commits to main, each with a file of its own of size random bytes.
func commitParts(source sourceRepo, count, size int) {
	for i := range count {
		source.commitFiles("main", size, fmt.Sprintf("part-%d.bin", i))
	}
}

func limitCases(t *testing.T) []limitCase {
	return []limitCase{
		{name: "a file within the host's limit", limits: mirrors.Limits{MaxFileBytes: 4 << 10},
			prepare: func(source sourceRepo, _ string) { source.commitFiles("main", 3<<10, "big.bin") }},
		{name: "a file over the host's limit is named, and nothing sent", limits: mirrors.Limits{MaxFileBytes: 2 << 10},
			prepare: func(source sourceRepo, _ string) { source.commitFiles("main", 3<<10, "big.bin") },
			wantErr: "takes no file over 2.0 KiB, and big.bin is 3.0 KiB"},
		{name: "a file over the limit on another branch", limits: mirrors.Limits{MaxFileBytes: 2 << 10},
			prepare: func(source sourceRepo, _ string) {
				source.commitFiles("main", 1<<10, "small.bin")
				source.commitFiles("feature", 3<<10, "big.bin")
			}, wantErr: "big.bin is 3.0 KiB"},
		{name: "a history within one push goes at once", limits: mirrors.Limits{MaxPushBytes: 1 << 20},
			prepare: func(source sourceRepo, _ string) { commitParts(source, 4, 8<<10) }},
		{name: "a history over one push goes in steps", limits: mirrors.Limits{MaxPushBytes: 64 << 10}, wantSteps: true,
			prepare: func(source sourceRepo, _ string) {
				commitParts(source, 8, 8<<10)
				source.commitFiles("feature", 8<<10, "feature.bin")
			}},
		{name: "a tag at a commit the remote holds goes at once, however long its history", limits: mirrors.Limits{MaxPushBytes: 64 << 10},
			prepare: func(source sourceRepo, dir string) {
				commitParts(source, 8, 8<<10)
				runGit(t, dir, "fetch", "-q", "--no-tags", source.dir, "refs/heads/main:refs/heads/main")
				source.git("update-ref", "refs/tags/v1", "refs/heads/main")
			}},
		{name: "steps write over the step ref a failed sync left", limits: mirrors.Limits{MaxPushBytes: 64 << 10}, wantSteps: true,
			prepare: func(source sourceRepo, dir string) {
				runGit(t, dir, "fetch", "-q", "--no-tags", source.dir, "refs/heads/main:"+mirrors.StepRef)
				commitParts(source, 8, 8<<10)
			}},
		{name: "a commit that alone sends more than one push takes", limits: mirrors.Limits{MaxPushBytes: 64 << 10},
			prepare: func(source sourceRepo, _ string) { source.commitFiles("main", 24<<10, "a.bin", "b.bin", "c.bin") },
			wantErr: "takes no push over 64.0 KiB, and commit"},
	}
}

// TestLimits syncs to remotes whose hosts take files and pushes up to a size: a file over it is refused, naming it,
// and a push over it goes in steps.
func TestLimits(t *testing.T) {
	t.Parallel()
	for _, tt := range limitCases(t) {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.run(t)
		})
	}
}

// run syncs the case's source to a remote with its limits, and checks what the remote holds after, and how many
// pushes it took.
func (tt limitCase) run(t *testing.T) {
	t.Helper()
	source, remoteDir := newSource(t), newBare(t)
	tt.prepare(source, remoteDir)
	pushes := countPushes(t, remoteDir)
	target := httpsRemote(t, remoteDir)
	target.Limits = tt.limits
	_, err := sync(t, newRemotes(source, newProxy(t)), source, target)
	if tt.wantErr != "" {
		assertRefusal(t, "the sync", err, tt.wantErr, false)
		if left := refs(t, remoteDir); len(left) != 0 && left[0].Name != mirrors.StepRef {
			t.Errorf("a refused sync left %v on the remote", left)
		}
		return
	}
	if err != nil {
		t.Fatalf("the sync = %v", err)
	}
	if got, want := fmt.Sprint(refs(t, remoteDir)), fmt.Sprint(refs(t, source.dir)); got != want {
		t.Errorf("the remote holds %s, want %s and no step ref", got, want)
	}
	if got := pushes(); (got > 1) != tt.wantSteps {
		t.Errorf("the sync took %d pushes, want steps %v", got, tt.wantSteps)
	}
}
