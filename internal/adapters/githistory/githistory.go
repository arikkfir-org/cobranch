// Package githistory reads everything a repository's refs reach, its files, commit messages and annotated tags, from
// the throwaway repositories gitserver.Workspaces builds, with the git CLI: publication.History, which the publication
// check scans (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx).
package githistory

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
)

// Workspaces builds the throwaway repository a walk reads: gitserver.Workspaces.
type Workspaces interface {
	Open(ctx context.Context, repoID uuid.UUID, snapshot git.Snapshot) (string, func(), error)
}

// History reads repositories' histories with the git CLI at git, from the repositories workspaces builds, reading no
// commit, tag or record of git's larger than maxMessageSize.
type History struct {
	git            string
	workspaces     Workspaces
	maxMessageSize int64
}

// New returns the history of the repositories workspaces builds, read with the git CLI at bin: empty finds git on the
// PATH.
func New(bin string, workspaces Workspaces) *History {
	if bin == "" {
		bin = "git"
	}
	return &History{git: bin, workspaces: workspaces, maxMessageSize: publication.MaxMessageSize}
}

var _ publication.History = (*History)(nil)

// submoduleMode is the mode of a tree entry that pins a commit of another repository, which holds no file to read.
const submoduleMode = "160000"

// Walk calls visit with every file version, commit message and annotated tag that the snapshot's refs reach: each
// file's blob once, with the oldest commit that brought it in and its path there, in the order the commits were made,
// without the content of one larger than maxFileSize; then each commit's message; then each annotated tag, by its ref,
// and the files of a tree or blob a ref names, which no commit brings in. A commit or tag larger than the history's
// limit stops it with a *publication.TooLargeError, as a record of git's does: it reads nothing it holds whole that is
// larger.
func (h *History) Walk(ctx context.Context, repoID uuid.UUID, snapshot git.Snapshot, maxFileSize int64, visit func(publication.Object) error) error {
	dir, remove, err := h.workspaces.Open(ctx, repoID, snapshot)
	if err != nil {
		return fmt.Errorf("building the repository: %w", err)
	}
	defer remove()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := repo{dir: dir}
	objects, err := h.objects(ctx, r)
	if err != nil {
		return err
	}
	defer objects.close()
	seen := map[string]struct{}{}
	if err := h.files(ctx, r, []string{"--all"}, nil, objects, seen, maxFileSize, visit); err != nil {
		return err
	}
	if err := h.commits(ctx, r, []string{"--all"}, objects, visit); err != nil {
		return err
	}
	return h.refs(ctx, r, objects, seen, maxFileSize, visit)
}

// WalkAdded calls visit with what updates bring to the repository at dir that its refs don't reach yet, read with env
// added to git's environment, such as where a push keeps its objects until its hook accepts them: each new file
// version once, with the oldest new commit that brought it in and its path there, or, for one no new commit brings in,
// such as a file of a tree a tag names, with the path git found it at; then each new commit's message; then each
// annotated tag an update names, by its ref, and each tag one names in turn. It reads as Walk does, and stops as Walk
// does.
func (h *History) WalkAdded(ctx context.Context, dir string, env []string, updates []git.RefUpdate, maxFileSize int64,
	visit func(publication.Object) error,
) error {
	var revs []string
	for _, u := range updates {
		if u.New != git.ZeroSHA {
			revs = append(revs, u.New)
		}
	}
	if len(revs) == 0 {
		return nil
	}
	revs = append(revs, "--not", "--all")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := repo{dir: dir, env: env}
	added, order, err := h.addedBlobs(ctx, r, revs)
	if err != nil {
		return err
	}
	objects, err := h.objects(ctx, r)
	if err != nil {
		return err
	}
	defer objects.close()
	seen := map[string]struct{}{}
	if err := h.files(ctx, r, revs, added, objects, seen, maxFileSize, visit); err != nil {
		return err
	}
	for _, blob := range order {
		if !has(seen, blob) {
			seen[blob] = struct{}{}
			if err := h.file(ctx, objects, publication.Object{Kind: publication.ObjectFile, SHA: blob, Path: added[blob]}, maxFileSize, visit); err != nil {
				return err
			}
		}
	}
	if err := h.commits(ctx, r, revs, objects, visit); err != nil {
		return err
	}
	return h.tags(objects, updates, visit)
}

// addedBlobs lists the blobs that what revs names reaches, by the path rev-list found each at, and in the order it
// found them: for revs that name new tips and then --not --all, every blob they bring, and perhaps some the
// repository's refs reach too, which rev-list doesn't look for far.
func (h *History) addedBlobs(ctx context.Context, r repo, revs []string) (map[string]string, []string, error) {
	listed, err := h.command(ctx, r, append([]string{"rev-list", "--objects", "--filter=object:type=blob", "--filter-provided-objects"}, revs...)...).Output()
	if err != nil {
		return nil, nil, fmt.Errorf("listing the blobs the refs' updates bring: %w%s", err, stderrOf(err))
	}
	added := map[string]string{}
	var order []string
	for line := range strings.Lines(string(listed)) {
		sha, path, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if _, found := added[sha]; !found && sha != "" {
			added[sha], order = path, append(order, sha)
		}
	}
	return added, order, nil
}

// tags visits each annotated tag an update names, by its ref, and each tag one names in turn.
func (h *History) tags(objects *objects, updates []git.RefUpdate, visit func(publication.Object) error) error {
	for _, u := range updates {
		if u.New == git.ZeroSHA {
			continue
		}
		sha := u.New
		kind, _, err := objects.info(sha)
		for err == nil && kind == "tag" {
			sha, kind, err = h.tag(objects, sha, u.Name, visit)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// stderrOf is what a git command that failed printed on its standard error, after a colon, or "".
func stderrOf(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(exit.Stderr))
	}
	return ""
}

// repo is a repository a walk reads: its directory, and what git's environment adds to read it.
type repo struct {
	dir string
	env []string
}

// command is the git CLI's command for args in the repository r, isolated from the pod's own configuration.
func (h *History) command(ctx context.Context, r repo, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, h.git, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...) //nolint:gosec // the arguments are the walk's own
	cmd.Dir = r.dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + r.dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C"}, r.env...)
	return cmd
}

// stream runs the git command for args, feeding it stdin, and calls each with every NUL-terminated record it prints,
// failing with what it said when it fails.
func (h *History) stream(ctx context.Context, r repo, stdin io.Reader, each func(record []byte) error, args ...string) error {
	cmd := h.command(ctx, r, args...)
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("piping git %s: %w", args[0], err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting git %s: %w", args[0], err)
	}
	reader := bufio.NewReaderSize(out, 64<<10)
	var eachErr error
	for eachErr == nil {
		record, err := h.record(reader, args[0])
		if len(record) > 0 {
			eachErr = each(bytes.TrimSuffix(record, []byte{0}))
		}
		if err != nil {
			if eachErr == nil && !errors.Is(err, io.EOF) {
				eachErr = err
			}
			break
		}
	}
	if eachErr != nil {
		_ = cmd.Process.Kill() // what it prints next is of no use
		_ = cmd.Wait()         // it was killed; its exit says nothing more
		return eachErr
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// record reads the next NUL-terminated record command prints, its NUL included, failing once it is larger than the
// history's limit rather than hold more of it.
func (h *History) record(reader *bufio.Reader, command string) ([]byte, error) {
	var out []byte
	for {
		chunk, err := reader.ReadSlice(0)
		if int64(len(out)+len(chunk)) > h.maxMessageSize+1 {
			return nil, &publication.TooLargeError{Object: "a record of git " + command, Size: int64(len(out) + len(chunk))}
		}
		out = append(out, chunk...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return out, err //nolint:wrapcheck // io.EOF, which stream looks for, or a pipe's error it wraps
		}
	}
}

// files visits each blob that a commit revs name brings in, the oldest commit first, and of those only the ones added
// holds unless it is nil: diff-tree prints, for each commit, oldest first, the commit and then each file it changed
// against each parent (or every file of a root commit), as ":<old mode> <new mode> <old blob> <new blob> <status>" and
// the path. It adds each blob it visits to seen.
func (h *History) files(ctx context.Context, r repo, revs []string, added map[string]string, objects *objects, seen map[string]struct{},
	maxFileSize int64, visit func(publication.Object) error,
) error {
	commits, err := h.command(ctx, r, append([]string{"rev-list", "--reverse"}, revs...)...).Output()
	if err != nil {
		return fmt.Errorf("listing the repository's commits: %w", err)
	}
	var commit, pending string
	return h.stream(ctx, r, bytes.NewReader(commits), func(record []byte) error {
		switch {
		case pending != "":
			blob, path := pending, string(record)
			pending = ""
			return h.file(ctx, objects, publication.Object{Kind: publication.ObjectFile, SHA: blob, Commit: commit, Path: path}, maxFileSize, visit)
		case bytes.HasPrefix(record, []byte{':'}):
			fields := strings.Fields(string(record[1:]))
			if len(fields) != 5 {
				return fmt.Errorf("reading diff-tree's line %q", record)
			}
			if blob := fields[3]; fields[1] != submoduleMode && blob != git.ZeroSHA && !has(seen, blob) && (added == nil || isAdded(added, blob)) {
				seen[blob], pending = struct{}{}, blob
			} else {
				pending = "-"
			}
		default:
			commit = string(record)
		}
		return nil
	}, "diff-tree", "--stdin", "-r", "--root", "-m", "--raw", "--no-renames", "--no-abbrev", "-z")
}

// has reports whether seen holds sha.
func has(seen map[string]struct{}, sha string) bool {
	_, found := seen[sha]
	return found
}

// isAdded reports whether added holds sha.
func isAdded(added map[string]string, sha string) bool {
	_, found := added[sha]
	return found
}

// file reads the content of o's blob, unless it is larger than maxFileSize, and visits it. A file whose record files
// skips ("-": one already seen, a submodule, a deletion) is not one.
func (h *History) file(ctx context.Context, objects *objects, o publication.Object, maxFileSize int64, visit func(publication.Object) error) error {
	if o.SHA == "-" {
		return nil
	}
	_, size, err := objects.info(o.SHA)
	if err != nil {
		return err
	}
	o.Size = size
	if size <= maxFileSize {
		if o.Content, err = objects.content(o.SHA); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("reading the repository's files: %w", err)
	}
	return visit(o)
}

// commits visits each commit revs name, newest first, with its message: the commit object after its headers.
func (h *History) commits(ctx context.Context, r repo, revs []string, objects *objects, visit func(publication.Object) error) error {
	listed, err := h.command(ctx, r, append([]string{"rev-list"}, revs...)...).Output()
	if err != nil {
		return fmt.Errorf("listing the repository's commits: %w", err)
	}
	for sha := range strings.Lines(string(listed)) {
		sha = strings.TrimSpace(sha)
		content, err := h.bounded(objects, sha, "commit "+sha)
		if err != nil {
			return err
		}
		_, message, _ := bytes.Cut(content, []byte("\n\n"))
		if err := visit(publication.Object{Kind: publication.ObjectCommit, SHA: sha, Commit: sha, Size: int64(len(message)), Content: message}); err != nil {
			return err
		}
	}
	return nil
}

// bounded is the content of the object sha, which a person knows as named, unless it is larger than the history's
// limit.
func (h *History) bounded(objects *objects, sha, named string) ([]byte, error) {
	_, size, err := objects.info(sha)
	if err != nil {
		return nil, err
	}
	if size > h.maxMessageSize {
		return nil, &publication.TooLargeError{Object: named, Size: size}
	}
	return objects.content(sha)
}

// refs visits what each ref reaches besides commits, which commits and files visit: each annotated tag it names, by
// the ref, and each tag that one names in turn; then, when what it comes to is a tree or a blob, the files a commit
// brings in nowhere, by the name git gives them, "<ref>:<path>" in a tree, or the ref for a blob, without the content of
// one larger than maxFileSize.
func (h *History) refs(ctx context.Context, r repo, objects *objects, seen map[string]struct{}, maxFileSize int64,
	visit func(publication.Object) error,
) error {
	listed, err := h.command(ctx, r, "for-each-ref", "--format=%(objectname) %(objecttype) %(refname)").Output()
	if err != nil {
		return fmt.Errorf("listing the repository's refs: %w", err)
	}
	for line := range strings.Lines(string(listed)) {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 3)
		if len(fields) != 3 {
			return fmt.Errorf("reading for-each-ref's line %q", line)
		}
		sha, kind, ref := fields[0], fields[1], fields[2]
		for kind == "tag" {
			if sha, kind, err = h.tag(objects, sha, ref, visit); err != nil {
				return err
			}
		}
		switch {
		case kind == "tree":
			err = h.tree(ctx, r, objects, seen, sha, ref, maxFileSize, visit)
		case kind == "blob" && !has(seen, sha):
			seen[sha] = struct{}{}
			err = h.file(ctx, objects, publication.Object{Kind: publication.ObjectFile, SHA: sha, Path: ref}, maxFileSize, visit)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// tag visits the annotated tag sha, by ref, with its text, its tagger and its message, and answers the object it names
// and that object's type.
func (h *History) tag(objects *objects, sha, ref string, visit func(publication.Object) error) (string, string, error) {
	content, err := h.bounded(objects, sha, "tag "+ref)
	if err != nil {
		return "", "", err
	}
	if err := visit(publication.Object{Kind: publication.ObjectTag, SHA: sha, Path: ref, Size: int64(len(content)), Content: content}); err != nil {
		return "", "", err
	}
	header, _, _ := bytes.Cut(content, []byte("\n\n"))
	var target, kind string
	for line := range strings.Lines(string(header)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "object":
			target = value
		case "type":
			kind = value
		}
	}
	if target == "" || kind == "" {
		return "", "", fmt.Errorf("reading the object tag %s names", ref)
	}
	return target, kind, nil
}

// tree visits each file of the tree sha, which ref names, that no commit brought in: ls-tree prints each of its files,
// in its subtrees too, as "<mode> <type> <blob>" and a tab before the path.
func (h *History) tree(ctx context.Context, r repo, objects *objects, seen map[string]struct{}, sha, ref string, maxFileSize int64,
	visit func(publication.Object) error,
) error {
	return h.stream(ctx, r, nil, func(record []byte) error {
		entry, path, found := bytes.Cut(record, []byte{'\t'})
		fields := strings.Fields(string(entry))
		if !found || len(fields) != 3 {
			return fmt.Errorf("reading ls-tree's line %q", record)
		}
		if blob := fields[2]; fields[1] == "blob" && !has(seen, blob) {
			seen[blob] = struct{}{}
			return h.file(ctx, objects, publication.Object{Kind: publication.ObjectFile, SHA: blob, Path: ref + ":" + string(path)}, maxFileSize, visit)
		}
		return nil
	}, "ls-tree", "-r", "-z", "--full-tree", sha)
}

// objects reads objects one at a time from one git cat-file --batch-command, which answers each command as it comes.
type objects struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *bytes.Buffer
}

// objects starts the reader of the repository r's objects.
func (h *History) objects(ctx context.Context, r repo) (*objects, error) {
	cmd := h.command(ctx, r, "cat-file", "--batch-command")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("piping git cat-file: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("piping git cat-file: %w", err)
	}
	o := &objects{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 64<<10), stderr: &bytes.Buffer{}}
	cmd.Stderr = o.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting git cat-file: %w", err)
	}
	return o, nil
}

// close ends the reader.
func (o *objects) close() {
	_ = o.in.Close() // cat-file exits once its input ends
	_ = o.cmd.Wait() // the walk has what it read; an exit after that says nothing more
}

// header asks for command on sha and reads what cat-file answers first: the object's SHA, type and size.
func (o *objects) header(command, sha string) (string, int64, error) {
	if _, err := fmt.Fprintf(o.in, "%s %s\n", command, sha); err != nil {
		return "", 0, fmt.Errorf("asking git cat-file for %s: %w: %s", sha, err, strings.TrimSpace(o.stderr.String()))
	}
	line, err := o.out.ReadString('\n')
	if err != nil {
		return "", 0, fmt.Errorf("reading git cat-file's answer for %s: %w: %s", sha, err, strings.TrimSpace(o.stderr.String()))
	}
	fields := strings.Fields(line)
	if len(fields) != 3 || fields[0] != sha {
		return "", 0, fmt.Errorf("git cat-file answered %q for %s", strings.TrimSpace(line), sha)
	}
	size, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("reading the size of %s: %w", sha, err)
	}
	return fields[1], size, nil
}

// info is the type and size of the object sha.
func (o *objects) info(sha string) (string, int64, error) {
	return o.header("info", sha)
}

// content is the bytes of the object sha.
func (o *objects) content(sha string) ([]byte, error) {
	_, size, err := o.header("contents", sha)
	if err != nil {
		return nil, err
	}
	content := make([]byte, size+1)
	if _, err := io.ReadFull(o.out, content); err != nil {
		return nil, fmt.Errorf("reading %s: %w", sha, err)
	}
	if content[size] != '\n' {
		return nil, errors.New("git cat-file's answer for " + sha + " doesn't end where its size says")
	}
	return content[:size], nil
}
